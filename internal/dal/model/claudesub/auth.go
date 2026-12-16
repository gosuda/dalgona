package claudesub

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	defaultBinary       = "claude"
	shortCommandTimeout = 10 * time.Second
	loginIdleTimeout    = 10 * time.Minute
	killGraceTimeout    = 5 * time.Second
)

var (
	terminalEscapePattern = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b\[[0-?]*[ -/]*[@-~]`)
	manualURLPattern      = regexp.MustCompile(`If the browser didn't open, visit:\s*(https://\S+)\r?\n`)
	loginSuccessPattern   = regexp.MustCompile(`(?m)^(?:Paste code here if prompted > )?Login successful\.\r?$`)
)

var allowedSignInHosts = map[string]bool{
	"claude.ai":             true,
	"claude.com":            true,
	"platform.claude.com":   true,
	"console.anthropic.com": true,
}

var strippedEnvVars = map[string]bool{
	"CLAUDECODE":                      true,
	"CLAUDE_CONFIG_DIR":               true,
	"CLAUDE_SECURESTORAGE_CONFIG_DIR": true,
	"BROWSER":                         true,
}

var strippedEnvPrefixes = []string{
	"ANTHROPIC_",
	"CLAUDE_CODE_",
	"OTEL_",
}

type AuthState string

const (
	AuthSignedIn   AuthState = "signed_in"
	AuthSignedOut  AuthState = "signed_out"
	AuthRejected   AuthState = "rejected"
	AuthUnreadable AuthState = "unreadable"
)

type AuthStatus struct {
	State            AuthState
	Reason           string
	Email            string
	OrgID            string
	OrgName          string
	SubscriptionType string
}

type LoginMethod string

const (
	LoginMethodBrowser  LoginMethod = "browser"
	LoginMethodCopyCode LoginMethod = "copy-code"
)

type LoginOptions struct {
	Binary    string
	ConfigDir string
	Method    LoginMethod
	ParentEnv []string
	OnURL     func(string)
	OnManual  func(string)
	CodeInput <-chan string
}

func EnsureConfigDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("claudesub: config dir is empty")
	}
	if err := rejectSymlinkComponents(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("claudesub: create config dir: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("claudesub: stat config dir: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("claudesub: config dir must be a real directory")
	}
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // G302: isolated CLAUDE_CONFIG_DIR requires 0700 directory permissions
		return fmt.Errorf("claudesub: chmod config dir: %w", err)
	}
	return nil
}

func NewSlotID() string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	return "slot-" + hex.EncodeToString(raw[:])
}

func SlotConfigDir(baseDir, identityKey string) string {
	if strings.TrimSpace(baseDir) == "" {
		return ""
	}
	if strings.TrimSpace(identityKey) == "" {
		return baseDir
	}
	sum := sha256.Sum256([]byte(identityKey))
	return filepath.Join(baseDir, slotsDirName, hex.EncodeToString(sum[:8]))
}

func ResolveSlotConfigDir(baseDir, identityKey string) string {
	if strings.TrimSpace(baseDir) == "" {
		return ""
	}
	slotDir := SlotConfigDir(baseDir, identityKey)
	if slotDir != "" && slotDir != baseDir {
		if info, err := os.Lstat(slotDir); err == nil && info.IsDir() {
			return slotDir
		}
	}
	return baseDir
}

func PrepareSlotStageDir(baseDir string) (string, error) {
	if err := EnsureConfigDir(baseDir); err != nil {
		return "", err
	}
	stageRoot := filepath.Join(baseDir, pendingDirName)
	if err := EnsureConfigDir(stageRoot); err != nil {
		return "", err
	}
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("claudesub: generate staging dir: %w", err)
	}
	stageDir := filepath.Join(stageRoot, hex.EncodeToString(raw[:]))
	if err := EnsureConfigDir(stageDir); err != nil {
		return "", err
	}
	return stageDir, nil
}

func PromoteSlotDir(stageDir, targetDir string) error {
	if strings.TrimSpace(stageDir) == "" || strings.TrimSpace(targetDir) == "" {
		return errors.New("claudesub: slot dir is empty")
	}
	if err := EnsureConfigDir(filepath.Dir(targetDir)); err != nil {
		return err
	}
	if err := rejectSymlinkComponents(targetDir); err != nil {
		return err
	}
	if err := os.RemoveAll(targetDir); err != nil {
		return fmt.Errorf("claudesub: replace slot dir: %w", err)
	}
	if err := os.Rename(stageDir, targetDir); err != nil {
		return fmt.Errorf("claudesub: promote slot dir: %w", err)
	}
	return EnsureConfigDir(targetDir)
}

func RemoveSlotConfigDir(ctx context.Context, binary, baseDir, identityKey string, parentEnv []string) {
	slotDir := SlotConfigDir(baseDir, identityKey)
	if slotDir == "" || slotDir == baseDir {
		return
	}
	if info, err := os.Lstat(slotDir); err != nil || !info.IsDir() {
		return
	}
	_ = Logout(ctx, binary, slotDir, parentEnv)
	_ = os.RemoveAll(slotDir)
}

const (
	slotsDirName   = "slots"
	pendingDirName = "pending"
)

func rejectSymlinkComponents(dir string) error {
	clean := filepath.Clean(dir)
	cur := filepath.Dir(configRoot(clean))
	rel, err := filepath.Rel(cur, clean)
	if err != nil {
		return fmt.Errorf("claudesub: config dir: %w", err)
	}
	for name := range strings.SplitSeq(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, name)
		info, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("claudesub: stat config dir: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("claudesub: config dir must not traverse a symlink")
		}
	}
	return nil
}

func configRoot(dir string) string {
	parent := filepath.Dir(dir)
	if isLayoutDirName(filepath.Base(parent)) {
		return filepath.Dir(parent)
	}
	if isLayoutDirName(filepath.Base(dir)) {
		return parent
	}
	return dir
}

func isLayoutDirName(name string) bool {
	return name == slotsDirName || name == pendingDirName
}

func BuildEnv(parent []string, configDir string, extra map[string]string) []string {
	if parent == nil {
		parent = os.Environ()
	}
	out := make([]string, 0, len(parent)+len(extra)+4)
	for _, entry := range parent {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || shouldStripEnv(key) || hasExtraKey(extra, key) {
			continue
		}
		out = append(out, entry)
	}
	out = append(out,
		"CLAUDE_CONFIG_DIR="+configDir,
		"NO_COLOR=1",
		"ENABLE_CLAUDEAI_MCP_SERVERS=false",
		"CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH=16384",
	)
	for key, value := range extra {
		out = append(out, key+"="+value)
	}
	return out
}

func hasExtraKey(extra map[string]string, key string) bool {
	if len(extra) == 0 {
		return false
	}
	_, ok := extra[key]
	return ok
}

func shouldStripEnv(key string) bool {
	upper := strings.ToUpper(key)
	if strippedEnvVars[upper] {
		return true
	}
	for _, prefix := range strippedEnvPrefixes {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

func ParseAuthStatus(stdout []byte, exitCode int) AuthStatus {
	var raw struct {
		LoggedIn         *bool  `json:"loggedIn"`
		AuthMethod       string `json:"authMethod"`
		APIProvider      string `json:"apiProvider"`
		Email            string `json:"email"`
		OrgID            string `json:"orgId"`
		OrgName          string `json:"orgName"`
		SubscriptionType string `json:"subscriptionType"`
	}
	if err := json.Unmarshal(stdout, &raw); err != nil || raw.LoggedIn == nil {
		return AuthStatus{State: AuthUnreadable}
	}
	if !*raw.LoggedIn {
		if exitCode == 0 {
			return AuthStatus{State: AuthUnreadable}
		}
		return AuthStatus{State: AuthSignedOut}
	}
	if exitCode != 0 {
		return AuthStatus{State: AuthUnreadable}
	}
	if raw.AuthMethod != "claude.ai" {
		return AuthStatus{State: AuthRejected, Reason: "auth_method"}
	}
	if raw.APIProvider != "firstParty" {
		return AuthStatus{State: AuthRejected, Reason: "api_provider"}
	}
	return AuthStatus{
		State:            AuthSignedIn,
		Email:            raw.Email,
		OrgID:            raw.OrgID,
		OrgName:          raw.OrgName,
		SubscriptionType: raw.SubscriptionType,
	}
}

func NormalizePastedCode(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n") {
		return "", errors.New("claudesub: pasted code is empty or multiline")
	}
	query, hasQuery := extractQueryParams(trimmed)
	if !hasQuery {
		return trimmed, nil
	}
	code := query.Get("code")
	if code == "" {
		return "", errors.New("claudesub: pasted callback lacks code parameter")
	}
	if state := query.Get("state"); state != "" {
		return code + "#" + state, nil
	}
	return code, nil
}

func extractQueryParams(trimmed string) (url.Values, bool) {
	if parsed, err := url.Parse(trimmed); err == nil && (parsed.Scheme != "" || parsed.RawQuery != "") {
		return parsed.Query(), true
	}
	if !strings.Contains(trimmed, "#") && strings.Contains(trimmed, "code=") {
		if parsed, err := url.ParseQuery(trimmed); err == nil {
			return parsed, true
		}
	}
	return nil, false
}

func ReadAuthStatus(ctx context.Context, binary, configDir string, parentEnv []string) (AuthStatus, error) {
	if err := EnsureConfigDir(configDir); err != nil {
		return AuthStatus{}, err
	}
	runCtx, cancel := context.WithTimeout(ctx, shortCommandTimeout)
	defer cancel()
	bin := cmp.Or(binary, defaultBinary)
	cmd := exec.CommandContext(runCtx, bin, "auth", "status", "--json")
	cmd.Dir = configDir
	cmd.Env = BuildEnv(parentEnv, configDir, nil)
	stdout, err := cmd.Output()
	exitCode := exitStatusOf(cmd, err)
	if err != nil && len(stdout) == 0 && exitCode < 0 {
		return AuthStatus{State: AuthUnreadable}, fmt.Errorf("claudesub: auth status: %w", err)
	}
	return ParseAuthStatus(stdout, exitCode), nil
}

func Logout(ctx context.Context, binary, configDir string, parentEnv []string) error {
	if err := EnsureConfigDir(configDir); err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, shortCommandTimeout)
	defer cancel()
	bin := cmp.Or(binary, defaultBinary)
	cmd := exec.CommandContext(runCtx, bin, "auth", "logout")
	cmd.Dir = configDir
	cmd.Env = BuildEnv(parentEnv, configDir, nil)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("claudesub: auth logout: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

func Login(ctx context.Context, opts LoginOptions) (AuthStatus, error) {
	if err := EnsureConfigDir(opts.ConfigDir); err != nil {
		return AuthStatus{}, err
	}
	if err := runLoginCLI(ctx, opts); err != nil {
		return AuthStatus{}, err
	}
	status, err := ReadAuthStatus(ctx, opts.Binary, opts.ConfigDir, opts.ParentEnv)
	if err != nil {
		return AuthStatus{}, err
	}
	if status.State != AuthSignedIn {
		return status, loginStatusError(status)
	}
	return status, nil
}

func loginStatusError(status AuthStatus) error {
	if status.State == AuthRejected {
		return fmt.Errorf("claudesub: login rejected (%s); sign in with a claude.ai Pro/Max subscription", status.Reason)
	}
	return fmt.Errorf("claudesub: login finished with state %s", status.State)
}

func runLoginCLI(ctx context.Context, opts LoginOptions) error {
	capture, err := newBrowserCapture(opts.Method, opts.OnURL)
	if err != nil {
		return err
	}
	defer capture.close()

	bin := cmp.Or(opts.Binary, defaultBinary)
	cmd := exec.Command(bin, "auth", "login", "--claudeai")
	cmd.Dir = opts.ConfigDir
	cmd.Env = BuildEnv(opts.ParentEnv, opts.ConfigDir, map[string]string{"BROWSER": capture.helper})

	pipes, err := openPipes(cmd)
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("claudesub: start login: %w", err)
	}

	return waitLoginProcess(ctx, cmd, pipes, capture, opts)
}

type loginPipes struct {
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr *diagnosticPrefix
}

func openPipes(cmd *exec.Cmd) (loginPipes, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return loginPipes{}, fmt.Errorf("claudesub: login stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return loginPipes{}, fmt.Errorf("claudesub: login stdout: %w", err)
	}
	stderr := new(diagnosticPrefix)
	cmd.Stderr = stderr
	cmd.WaitDelay = killGraceTimeout
	return loginPipes{stdin: stdin, stdout: stdout, stderr: stderr}, nil
}

func waitLoginProcess(ctx context.Context, cmd *exec.Cmd, pipes loginPipes, capture *browserCapture, opts LoginOptions) error {
	done := make(chan struct{})
	defer close(done)

	go feedLoginCodes(ctx, done, pipes.stdin, opts.CodeInput)
	outCh := readLoginStdout(pipes.stdout, capture, opts.OnManual)

	type loginWait struct {
		stdout string
		err    error
	}
	waitCh := make(chan loginWait, 1)
	go func() {
		stdout := <-outCh
		waitCh <- loginWait{stdout: stdout, err: cmd.Wait()}
	}()

	timer := time.NewTimer(loginIdleTimeout)
	defer timer.Stop()

	select {
	case res := <-waitCh:
		capture.flush()
		return finishLoginWait(res.err, res.stdout, pipes.stderr.text.String())
	case <-ctx.Done():
		stopProcess(cmd)
		<-waitCh
		return ctx.Err()
	case <-timer.C:
		stopProcess(cmd)
		<-waitCh
		return errors.New("claudesub: claude auth login timed out")
	}
}

func feedLoginCodes(ctx context.Context, done <-chan struct{}, stdin io.WriteCloser, codes <-chan string) {
	defer func() { _ = stdin.Close() }()
	if codes == nil {
		<-done
		return
	}
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case raw, ok := <-codes:
			if !ok || !writeNormalizedCode(stdin, raw) {
				return
			}
		}
	}
}

func writeNormalizedCode(stdin io.Writer, raw string) bool {
	line, err := NormalizePastedCode(raw)
	if err != nil {
		return true
	}
	_, writeErr := io.WriteString(stdin, line+"\n")
	return writeErr == nil
}

func readLoginStdout(r io.Reader, capture *browserCapture, onManual func(string)) <-chan string {
	ch := make(chan string, 1)
	go func() {
		var buf strings.Builder
		reader := bufio.NewReader(r)
		manualSent := false
		tmp := make([]byte, 4096)
		for {
			n, err := reader.Read(tmp)
			if n > 0 {
				buf.Write(tmp[:n])
				capture.flush()
				manualSent = maybeEmitManualURL(buf.String(), manualSent, onManual)
			}
			if err != nil {
				ch <- buf.String()
				return
			}
		}
	}()
	return ch
}

func maybeEmitManualURL(output string, alreadySent bool, onManual func(string)) bool {
	if alreadySent || onManual == nil {
		return alreadySent
	}
	urlStr, ok := extractManualURL(output)
	if !ok {
		return false
	}
	onManual(urlStr)
	return true
}

type diagnosticPrefix struct {
	text strings.Builder
}

func (d *diagnosticPrefix) Write(p []byte) (int, error) {
	n := min(len(p), (1<<20)-d.text.Len())
	_, _ = d.text.Write(p[:n])
	return len(p), nil
}

func successfulCLIExit(waitErr error) bool {
	return waitErr == nil || errors.Is(waitErr, exec.ErrWaitDelay)
}

func finishLoginWait(waitErr error, stdout, stderr string) error {
	visible := terminalEscapePattern.ReplaceAllString(stdout, "")
	if successfulCLIExit(waitErr) && loginSuccessPattern.MatchString(visible) {
		return nil
	}
	if msg := classifyLoginFailure(stderr); msg != "" {
		return errors.New(msg)
	}
	if waitErr != nil {
		return fmt.Errorf("claudesub: claude auth login failed: %w", waitErr)
	}
	return errors.New("claudesub: claude auth login exited without confirming success")
}

func classifyLoginFailure(stderr string) string {
	switch {
	case strings.Contains(stderr, "cli_auth_login_org_not_allowed"):
		return "claudesub: login failed: organization does not allow Claude CLI sign-in"
	case strings.Contains(stderr, "cli_auth_login_provider_not_allowed"):
		return "claudesub: login failed: provider not allowed"
	case strings.Contains(stderr, "No authorization code received"):
		return "claudesub: login failed: no authorization code received"
	case strings.Contains(stderr, "OAuth login failed"):
		return "claudesub: login failed: OAuth login failed"
	default:
		return ""
	}
}

func extractManualURL(raw string) (string, bool) {
	visible := terminalEscapePattern.ReplaceAllString(raw, "")
	matches := manualURLPattern.FindStringSubmatch(visible)
	if len(matches) < 2 {
		return "", false
	}
	return matches[1], isAllowedSignInURL(matches[1])
}

func isAllowedSignInURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return parsed.Scheme == "https" && parsed.User == nil && parsed.Port() == "" && allowedSignInHosts[parsed.Hostname()]
}

type browserCapture struct {
	dir      string
	sink     string
	helper   string
	onURL    func(string)
	mu       sync.Mutex
	consumed int
	ticker   *time.Ticker
	stop     chan struct{}
}

func newBrowserCapture(method LoginMethod, onURL func(string)) (*browserCapture, error) {
	dir, err := os.MkdirTemp("", "dalgona-claude-browser-*")
	if err != nil {
		return nil, fmt.Errorf("claudesub: browser capture dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // G302: browser helper temp dir requires 0700 directory permissions
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("claudesub: chmod browser dir: %w", err)
	}
	sink := filepath.Join(dir, "urls")
	helper := filepath.Join(dir, "browser")
	if err := writeBrowserHelper(helper, method, sink); err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	c := &browserCapture{dir: dir, sink: sink, helper: helper, onURL: onURL, stop: make(chan struct{})}
	c.startPoll(method)
	return c, nil
}

func writeBrowserHelper(helper string, method LoginMethod, sink string) error {
	script := "#!/bin/sh\nexit 0\n"
	if method == LoginMethodBrowser {
		quoted := "'" + strings.ReplaceAll(sink, "'", "'\\''") + "'"
		script = fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$1\" >> %s\n", quoted)
	}
	if err := os.WriteFile(helper, []byte(script), 0o700); err != nil { //nolint:gosec // G306: executable helper script requires owner exec bit
		return fmt.Errorf("claudesub: write browser helper: %w", err)
	}
	return nil
}

func (c *browserCapture) startPoll(method LoginMethod) {
	if method != LoginMethodBrowser || c.onURL == nil {
		return
	}
	c.ticker = time.NewTicker(50 * time.Millisecond)
	go func() {
		for {
			select {
			case <-c.stop:
				return
			case <-c.ticker.C:
				c.flush()
			}
		}
	}()
}

func (c *browserCapture) flush() {
	if c.onURL == nil {
		return
	}
	data, err := os.ReadFile(c.sink)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.consumed < len(data) {
		line, _, ok := bytes.Cut(data[c.consumed:], []byte{'\n'})
		if !ok {
			return
		}
		c.consumed += len(line) + 1
		if trimmed := bytes.TrimSpace(line); len(trimmed) != 0 {
			c.onURL(string(trimmed))
		}
	}
}

func (c *browserCapture) close() {
	if c.ticker != nil {
		c.ticker.Stop()
	}
	close(c.stop)
	disposed := c.dir + "-disposed"
	if os.Rename(c.dir, disposed) == nil {
		_ = os.RemoveAll(disposed)
		return
	}
	_ = os.RemoveAll(c.dir)
}

func exitStatusOf(cmd *exec.Cmd, err error) int {
	if err == nil {
		return 0
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitErr.ExitCode()
	}
	if cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode()
	}
	return -1
}

func stopProcess(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = cmd.Process.Signal(os.Interrupt)
	time.AfterFunc(killGraceTimeout, func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})
}
