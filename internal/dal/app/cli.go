package app

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log" //nolint:depguard // slog.SetDefault changes the standard logger's writer and flags without restoring them
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/model/claudesub"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

type CLIEnv struct {
	Product        config.Product
	Home           string
	Dial           func(context.Context) (io.ReadWriteCloser, error)
	Remote         string
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	OnStatus       func(Status)
	OnChildSpawned func(childID, cwd string)
	TUI            TUIBackend
	ProviderLookup func(id string) (oauth.Provider, bool)
}

func (env CLIEnv) providerLookup() func(string) (oauth.Provider, bool) {
	if env.ProviderLookup != nil {
		return env.ProviderLookup
	}
	return oauth.ProviderByID
}

type Status struct {
	Endpoint string
	Remote   string
	State    string
	Seq      uint64
	ThreadID string
}

type TUIOptions struct {
	OnStatus       func(Status)
	OnChildSpawned func(childID, cwd string)
	Stdin          io.Reader
	Stdout         io.Writer
	ThreadID       string
	Latest         bool
	Model          string
	Preset         string
	Gate           string
	Worktree       bool
	Approval       string
	Sandbox        string
	Cwd            string
	ExplicitCwd    bool
}

type TUIBackend func(ctx context.Context, opts TUIOptions) error

type cliFlags struct {
	prompt   string
	headless bool
	json     bool
	resume   string
	latest   bool
	model    string
	preset   string
	gate     string
	worktree bool
	approval string
	sandbox  string
	dir      string
}

var errUsage = errors.New("usage")

const loginCancelTimeout = 5 * time.Second

func RunCLI(ctx context.Context, env CLIEnv, args []string) int {
	if code, handled := env.runSubcommand(ctx, args); handled {
		return code
	}
	f, err := env.parse(args)
	if err != nil {
		return env.exit(err)
	}
	if f.dir != "" {
		if err := os.Chdir(f.dir); err != nil {
			return env.exit(fmt.Errorf("-C %s: %w", f.dir, err))
		}
	}
	if f.headless {
		return env.headless(ctx, f)
	}
	return env.exit(env.interactive(ctx, f))
}

func (env CLIEnv) runSubcommand(ctx context.Context, args []string) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case "login":
		return env.exit(env.login(ctx, args[1:])), true
	case "logout":
		return env.exit(env.logout(ctx, args[1:])), true
	case "models":
		return env.exit(env.models(ctx)), true
	case "export":
		return env.exit(env.export(ctx, args[1:])), true
	default:
		return 0, false
	}
}

func (env CLIEnv) exit(err error) int {
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage):
		return 2
	}
	fmt.Fprintf(env.Stderr, "%s: %v\n", env.Product, err)
	return 1
}

func (env CLIEnv) parse(args []string) (cliFlags, error) {
	var f cliFlags
	fs := flag.NewFlagSet(string(env.Product), flag.ContinueOnError)
	fs.Func("p", "run one turn with `prompt` and exit", func(v string) error {
		f.prompt, f.headless = v, true
		return nil
	})
	fs.BoolVar(&f.json, "json", false, "with -p, print one JSON line for each item and one result line")
	fs.StringVar(&f.resume, "resume", "", "resume thread `id`")
	fs.BoolVar(&f.latest, "c", false, "continue the latest thread")
	fs.StringVar(&f.model, "m", "", "model `id` for a new thread")
	fs.StringVar(&f.preset, "preset", "", "preset `name` for a new thread")
	fs.StringVar(&f.gate, "gate", "", "post-turn verification `command`")
	fs.BoolVar(&f.worktree, "worktree", false, "run in an isolated git worktree")
	fs.StringVar(&f.approval, "approval", "", "approval mode: auto, ask, or yolo")
	fs.StringVar(&f.sandbox, "sandbox", "", "sandbox mode: read-only, workspace-write, or off")
	fs.StringVar(&f.dir, "C", "", "run in `dir`")
	if err := env.parseFlags(fs, args); err != nil {
		return f, err
	}
	if fs.NArg() > 0 {
		return f, env.flagProblem(fs.Name(), fmt.Sprintf("unexpected argument %q", fs.Arg(0)))
	}
	if problem := f.problem(); problem != "" {
		return f, env.flagProblem(fs.Name(), problem)
	}
	return f, nil
}

func (env CLIEnv) parseFlags(fs *flag.FlagSet, args []string) error {
	fs.SetOutput(io.Discard)
	err := fs.Parse(args)
	if err == nil {
		return nil
	}
	if errors.Is(err, flag.ErrHelp) {
		fs.SetOutput(env.Stderr)
		fs.Usage()
		return err
	}
	problem := err.Error()
	if name, ok := strings.CutPrefix(problem, "flag provided but not defined: "); ok {
		problem = fmt.Sprintf("unknown flag %q", name)
	}
	if problem == "flag needs an argument: -p" {
		problem = "-p needs a prompt"
	}
	return env.flagProblem(fs.Name(), problem)
}

func (env CLIEnv) flagProblem(command, problem string) error {
	fmt.Fprintf(env.Stderr, "%s: %s; run %s -h\n", command, strings.Join(strings.Fields(problem), " "), command)
	return errUsage
}

func (f cliFlags) problem() string {
	checks := []struct {
		bad     func() bool
		message string
	}{
		{func() bool { return !slices.Contains([]string{"", "auto", "ask", "yolo"}, f.approval) }, "--approval must be auto, ask, or yolo"},
		{func() bool { return !slices.Contains([]string{"", "read-only", "workspace-write", "off"}, f.sandbox) }, "--sandbox must be read-only, workspace-write, or off"},
		{func() bool { return f.resume != "" && f.latest }, "--resume and -c exclude each other"},
	}
	for _, check := range checks {
		if check.bad() {
			return check.message
		}
	}
	return ""
}

func (f cliFlags) emptyPrompt() bool {
	return f.headless && f.prompt == "" && f.resume == "" && !f.latest
}

const (
	pipedInputLimit = 1 << 20
	noPromptMessage = "-p needs a prompt or piped input unless --resume or -c selects a thread"
)

func (env CLIEnv) withPipedInput(f cliFlags) (cliFlags, error) {
	input, err := env.pipedInput()
	if err != nil {
		return f, err
	}
	f.prompt = joinPrompt(input, f.prompt)
	if f.emptyPrompt() {
		fmt.Fprintf(env.Stderr, "%s: %s\n", env.Product, noPromptMessage)
		return f, errUsage
	}
	return f, nil
}

func (env CLIEnv) pipedInput() (string, error) {
	if env.Stdin == nil || isTerminal(env.Stdin) {
		return "", nil
	}
	data, err := io.ReadAll(io.LimitReader(env.Stdin, pipedInputLimit+1))
	if err != nil {
		return "", fmt.Errorf("read piped input: %w", err)
	}
	if len(data) > pipedInputLimit {
		return "", fmt.Errorf("piped input is larger than %d bytes; write it to a file and ask the agent to read it", pipedInputLimit)
	}
	if err := (textinput.Field{Name: "stdin"}).CheckBytes(data); err != nil {
		return "", fmt.Errorf("%w; pipe UTF-8 text without NUL", err)
	}
	return strings.TrimRight(string(data), "\r\n"), nil
}

func isTerminal(in io.Reader) bool {
	file, ok := in.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func joinPrompt(input, prompt string) string {
	switch {
	case input == "":
		return prompt
	case prompt == "":
		return input
	}
	return input + "\n\n" + prompt
}

func approvalPolicy(mode string) string {
	switch mode {
	case "yolo":
		return "never"
	case "ask":
		return "untrusted"
	case "auto":
		return "on-request"
	}
	return ""
}

func sandboxName(mode string) string {
	if mode == "off" {
		return "danger-full-access"
	}
	return mode
}

type loginRequest struct {
	provider  string
	apiKey    string
	hasAPIKey bool
	device    bool
	add       bool
}

func (env CLIEnv) login(ctx context.Context, args []string) error {
	request, err := env.parseLogin(args)
	if err != nil {
		return err
	}
	if err := request.check(); err != nil {
		return err
	}
	if env.Remote != "" {
		return env.remoteLogin(ctx, request)
	}
	return env.localLogin(ctx, request)
}

func (env CLIEnv) parseLogin(args []string) (loginRequest, error) {
	var request loginRequest
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		request.provider, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet(string(env.Product)+" login", flag.ContinueOnError)
	fs.Func("api-key", "store `key` for an API-key provider (use - to read from stdin or prompt)", func(v string) error {
		request.apiKey = v
		request.hasAPIKey = true
		return nil
	})
	fs.BoolVar(&request.device, "device-auth", false, "sign in to chatgpt with a device code on a host without a browser")
	fs.BoolVar(&request.add, "add", false, "add a credential slot instead of replacing existing slots")
	if err := env.parseFlags(fs, args); err != nil {
		return request, err
	}
	return env.finalizeLoginParse(request, fs)
}

func (env CLIEnv) finalizeLoginParse(request loginRequest, fs *flag.FlagSet) (loginRequest, error) {
	if request.provider == "" && fs.NArg() == 1 {
		request.provider = fs.Arg(0)
	} else if fs.NArg() > 0 {
		return env.loginUsage(request)
	}
	if (request.hasAPIKey || request.device || request.add) && request.provider == "" {
		return env.loginUsage(request)
	}
	return request, nil
}

func (env CLIEnv) loginUsage(request loginRequest) (loginRequest, error) {
	fmt.Fprintf(env.Stderr, "usage: %s login [provider] [--api-key key] [--device-auth] [--add]\n", env.Product)
	return request, errUsage
}

func (r loginRequest) check() error {
	if r.hasAPIKey {
		if r.apiKey == "" {
			return fmt.Errorf("login %s: --api-key must not be empty", r.provider)
		}
		if !slices.Contains(slices.Concat(auth.APIKeyProviders(), auth.RunnerServices()), r.provider) {
			return fmt.Errorf("login %s: --api-key works only for %s", r.provider, strings.Join(slices.Concat(auth.APIKeyProviders(), auth.RunnerServices()), ", "))
		}
	}
	if r.device {
		if r.provider != "chatgpt" {
			return fmt.Errorf("login %s: --device-auth works only for chatgpt", r.provider)
		}
		if r.hasAPIKey {
			return fmt.Errorf("login %s: --api-key and --device-auth exclude each other", r.provider)
		}
	}
	return nil
}

func (env CLIEnv) localLogin(ctx context.Context, request loginRequest) error {
	store, err := auth.Load(env.Home)
	if err != nil {
		return err
	}
	if request.provider == "" {
		signedIn := map[string]bool{}
		for _, entry := range store.Entries() {
			signedIn[entry.ID] = true
		}
		env.listProviders(signedIn)
		return nil
	}
	if err = env.signIn(ctx, store, request); err != nil {
		return err
	}
	env.warnEnvShadowing(store, canonicalLoginProvider(request.provider))
	_, err = fmt.Fprintf(env.Stdout, "logged in to %s\n", request.provider)
	return err
}

func (env CLIEnv) signIn(ctx context.Context, store *auth.Store, request loginRequest) error {
	if request.hasAPIKey {
		key, err := env.resolveAPIKey(request)
		if err != nil {
			return err
		}
		return saveStoreAPIKey(ctx, store, request.provider, key, request.add)
	}
	if request.reachesNetwork() {
		if _, err := loadConfig(Options{Product: env.Product}); err != nil {
			return err
		}
	}
	if request.device {
		return loginDeviceWithMode(ctx, store, request.provider, env, request.add)
	}
	return loginWithMode(ctx, store, request.provider, env, request.add)
}

func (r loginRequest) reachesNetwork() bool {
	return r.device || r.provider == "claudesub" || slices.Contains(auth.OAuthProviders(), r.provider)
}

func canonicalLoginProvider(provider string) string {
	if provider == "claudesub" {
		return "anthropic"
	}
	return provider
}

func (env CLIEnv) warnEnvShadowing(store *auth.Store, provider string) {
	active := shadowingEnvVars(provider)
	if len(active) == 0 && (store == nil || len(store.EnvCredentials(provider, "")) == 0) {
		return
	}
	label := "environment variable"
	if len(active) > 0 {
		label = strings.Join(active, ", ")
	}
	out := cmp.Or(env.Stderr, env.Stdout)
	if out != nil {
		_, _ = fmt.Fprintf(out, "warning: %s is set in the environment and shadows the saved %s credential slot\n", label, provider)
	}
}

func shadowingEnvVars(provider string) []string {
	var active []string
	for _, name := range auth.ProviderEnvNames(provider) {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			active = append(active, name)
		}
	}
	return active
}

func (env CLIEnv) listProviders(signedIn map[string]bool) {
	for _, id := range auth.Providers() {
		mark := ""
		if signedIn[id] {
			mark = " (logged in)"
		}
		fmt.Fprintf(env.Stdout, "%s%s\n", id, mark)
	}
}

type remoteLoginPlan struct {
	provider string
	flow     string
	mode     string
	apiKey   string
}

func (env CLIEnv) remoteLogin(ctx context.Context, request loginRequest) error {
	if request.add {
		return fmt.Errorf("login %s: --add is not supported with --remote", request.provider)
	}
	plan, err := env.planRemoteLogin(request)
	if err != nil {
		return err
	}
	session, err := env.connect(ctx)
	if err != nil {
		return err
	}
	defer session.close(env)
	if plan.provider == "" {
		return env.showRemoteAccount(ctx, session)
	}
	if err = env.runRemoteLogin(ctx, session, plan); err != nil {
		return fmt.Errorf("login %s: %w", plan.provider, err)
	}
	_, err = fmt.Fprintf(env.Stdout, "logged in to %s in remote %s\n", plan.provider, env.Remote)
	return err
}

func (env CLIEnv) planRemoteLogin(request loginRequest) (remoteLoginPlan, error) {
	switch {
	case request.provider == "":
		return remoteLoginPlan{}, nil
	case request.hasAPIKey:
		key, err := env.readAPIKey(request)
		return remoteLoginPlan{provider: request.provider, flow: rpc.AuthFlowAPIKey, apiKey: key}, err
	case isRemoteDeviceCodeProvider(request.provider):
		return remoteLoginPlan{provider: request.provider, flow: rpc.AuthFlowDeviceCode, mode: rpc.AuthCallbackDevice}, nil
	case request.provider == "cursor":
		return remoteLoginPlan{provider: request.provider, flow: rpc.AuthFlowCursorDeepLink}, nil
	case slices.Contains(slices.Concat(auth.APIKeyProviders(), auth.RunnerServices()), request.provider):
		key, err := env.readAPIKey(request)
		return remoteLoginPlan{provider: request.provider, flow: rpc.AuthFlowAPIKey, apiKey: key}, err
	case request.provider == "claudesub" || slices.Contains(auth.OAuthProviders(), request.provider):
		return remoteLoginPlan{}, fmt.Errorf(
			"login %s cannot run inside remote %s; run `%s login %s` here, then `%s cloud up %s --copy-auth`",
			request.provider, env.Remote, env.Product, request.provider, env.Product, env.Remote)
	}
	return remoteLoginPlan{}, fmt.Errorf("unknown provider %q; known providers: %s", request.provider, strings.Join(auth.Providers(), ", "))
}

func isRemoteDeviceCodeProvider(provider string) bool {
	switch provider {
	case "chatgpt", "muse-code", "xai", "kimi", "copilot":
		return true
	default:
		return false
	}
}

func (env CLIEnv) runRemoteLogin(ctx context.Context, session *cliSession, plan remoteLoginPlan) error {
	startParams := rpc.AuthStartParams{
		Target:       rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: plan.provider},
		Flow:         plan.flow,
		CallbackMode: plan.mode,
		OperationID:  rpc.NewOperationID(),
	}
	var started rpc.AuthStatus
	if err := session.client.Call(ctx, rpc.MethodAuthStart, startParams, &started); err != nil {
		return err
	}
	if plan.flow == rpc.AuthFlowAPIKey {
		return submitRemoteAPIKey(ctx, session, started.TransactionID, plan.apiKey)
	}
	env.printLoginPrompt(plan.provider, started.Challenge)
	return session.awaitLogin(ctx, started.TransactionID)
}

func submitRemoteAPIKey(ctx context.Context, session *cliSession, transactionID, key string) error {
	submitParams := rpc.AuthSubmitParams{
		TransactionID: transactionID,
		Response:      rpc.AuthResponse{Kind: rpc.AuthResponseAPIKey, Value: key},
		OperationID:   rpc.NewOperationID(),
	}
	var done rpc.AuthStatus
	if err := session.client.Call(ctx, rpc.MethodAuthSubmit, submitParams, &done); err != nil {
		return err
	}
	if done.State != rpc.AuthStateSucceeded {
		return errors.New(cmp.Or(done.Error, "sign-in did not finish; run login again"))
	}
	return nil
}

func (env CLIEnv) resolveAPIKey(request loginRequest) (string, error) {
	if request.apiKey != "-" {
		return request.apiKey, nil
	}
	prompt := ""
	if isTerminal(env.Stdin) {
		prompt = apiKeyPrompt(request.provider)
	}
	key, err := readSecretInput(env, prompt)
	if err != nil {
		return "", fmt.Errorf("login %s: %w", request.provider, err)
	}
	return key, nil
}

func (env CLIEnv) readAPIKey(request loginRequest) (string, error) {
	if request.hasAPIKey {
		return env.resolveAPIKey(request)
	}
	key, err := readSecretInput(env, apiKeyPrompt(request.provider))
	if err != nil {
		return "", fmt.Errorf("login %s: %w", request.provider, err)
	}
	return key, nil
}

func (env CLIEnv) printLoginPrompt(provider string, challenge *rpc.AuthChallenge) {
	if challenge == nil {
		return
	}
	if challenge.UserCode != "" {
		printDeviceCode(env.Stdout, provider, challenge.VerificationURL, challenge.UserCode)
		return
	}
	_ = printBrowserLogin(env.Stdout, provider, challenge.AuthorizationURL)
}

func (env CLIEnv) showRemoteAccount(ctx context.Context, session *cliSession) error {
	var listed rpc.AuthProvidersResponse
	if err := session.client.Call(ctx, rpc.MethodAuthProviders, rpc.AuthProvidersParams{}, &listed); err != nil {
		return err
	}
	state := "not logged in"
	signedIn := map[string]bool{}
	for _, target := range listed.Targets {
		if target.Target.Kind != rpc.AuthKindProvider || !target.SignedIn {
			continue
		}
		signedIn[target.Target.ID] = true
		if target.Target.ID == "chatgpt" {
			state = "logged in to chatgpt"
			if target.AccountLabel != "" {
				state += " as " + target.AccountLabel
			}
		} else if state == "not logged in" {
			state = "logged in with an API key"
		}
	}
	env.listProviders(signedIn)
	_, err := fmt.Fprintf(env.Stdout, "remote %s: %s\n", env.Remote, state)
	return err
}

type logoutRequest struct {
	provider string
	slot     int
	hasSlot  bool
}

func (env CLIEnv) parseLogout(args []string) (logoutRequest, error) {
	var req logoutRequest
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		req.provider, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet(string(env.Product)+" logout", flag.ContinueOnError)
	fs.IntVar(&req.slot, "slot", -1, "remove only the 0-based credential `slot`")
	if err := env.parseFlags(fs, args); err != nil {
		return req, err
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "slot" {
			req.hasSlot = true
		}
	})
	return env.finalizeLogoutParse(req, fs)
}

func (env CLIEnv) finalizeLogoutParse(req logoutRequest, fs *flag.FlagSet) (logoutRequest, error) {
	if req.provider == "" && fs.NArg() == 1 {
		req.provider = fs.Arg(0)
	} else if fs.NArg() > 0 || req.provider == "" {
		fmt.Fprintf(env.Stderr, "usage: %s logout <provider> [--slot n]\n", env.Product)
		return req, errUsage
	}
	if req.hasSlot && req.slot < 0 {
		fmt.Fprintf(env.Stderr, "usage: %s logout <provider> [--slot n]\n", env.Product)
		return req, errUsage
	}
	return req, nil
}

func (env CLIEnv) logout(ctx context.Context, args []string) error {
	req, err := env.parseLogout(args)
	if err != nil {
		return err
	}
	if env.Remote != "" {
		if req.hasSlot {
			return fmt.Errorf("logout %s: --slot is not supported with --remote", req.provider)
		}
		return env.remoteLogout(ctx, req.provider)
	}
	store, err := auth.Load(env.Home)
	if err != nil {
		return err
	}
	target := canonicalLoginProvider(req.provider)
	removedSubs := snapshotRemovedClaudeSubSlots(ctx, store, target, req.hasSlot, req.slot)
	if req.hasSlot {
		err = store.RemoveSlot(target, req.slot)
	} else {
		err = store.Logout(target)
	}
	if err != nil {
		return err
	}
	cleanupRemovedClaudeSubSlots(ctx, store, target, claudesubConfigDir(config.Config{Home: env.Home}, store), removedSubs)
	return nil
}

func snapshotRemovedClaudeSubSlots(ctx context.Context, store *auth.Store, provider string, hasSlot bool, slot int) []auth.Credential {
	if store == nil || provider != "anthropic" {
		return nil
	}
	slots, err := store.StoredSlots(ctx, provider)
	if err != nil {
		return nil
	}
	if hasSlot {
		return selectClaudeSubSlot(slots, slot)
	}
	return filterClaudeSubSlots(slots)
}

func selectClaudeSubSlot(slots []auth.Credential, slot int) []auth.Credential {
	if slot >= 0 && slot < len(slots) && isClaudeSubCredential(slots[slot]) {
		return []auth.Credential{slots[slot]}
	}
	return nil
}

func filterClaudeSubSlots(slots []auth.Credential) []auth.Credential {
	var out []auth.Credential
	for _, cred := range slots {
		if isClaudeSubCredential(cred) {
			out = append(out, cred)
		}
	}
	return out
}

func cleanupRemovedClaudeSubSlots(ctx context.Context, store *auth.Store, provider, baseDir string, removed []auth.Credential) {
	if len(removed) == 0 || baseDir == "" {
		return
	}
	for _, cred := range removed {
		claudesub.RemoveSlotConfigDir(ctx, "", baseDir, cred.IdentityKey(), nil)
	}
	if !hasClaudeSubSlot(ctx, store, provider) {
		_ = claudesub.Logout(ctx, "", baseDir, nil)
	}
}

func hasClaudeSubSlot(ctx context.Context, store *auth.Store, provider string) bool {
	if store == nil || provider != "anthropic" {
		return false
	}
	slots, err := store.StoredSlots(ctx, provider)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(slots, isClaudeSubCredential)
}

func (env CLIEnv) remoteLogout(ctx context.Context, provider string) error {
	session, err := env.connect(ctx)
	if err != nil {
		return err
	}
	defer session.close(env)
	params := rpc.AuthTargetParams{
		Target:      rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: provider},
		OperationID: rpc.NewOperationID(),
	}
	if err := session.client.Call(ctx, rpc.MethodAuthLogout, params, &rpc.AuthLogoutResponse{}); err != nil {
		return fmt.Errorf("logout %s: %w", provider, err)
	}
	return nil
}

func (env CLIEnv) models(ctx context.Context) error {
	session, err := env.connect(ctx)
	if err != nil {
		return err
	}
	defer session.close(env)
	var list rpc.ModelListResponse
	if err := session.client.Call(ctx, "model/list", rpc.ModelListParams{}, &list); err != nil {
		return err
	}
	for _, m := range list.Data {
		mark := ""
		if m.IsDefault {
			mark = " (default)"
		}
		fmt.Fprintf(env.Stdout, "%s%s\n", m.ID, mark)
	}
	return nil
}

type terminalLog struct {
	file *os.File
	mu   sync.Mutex
	err  error
}

func (l *terminalLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n, err := l.file.Write(p)
	if l.err == nil {
		l.err = err
	}
	return n, err
}

func (l *terminalLog) close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return errors.Join(l.err, l.file.Close())
}

func (env CLIEnv) interactive(ctx context.Context, f cliFlags) (result error) {
	if env.TUI == nil {
		return errors.New("app: interactive terminal is not wired")
	}
	cwd, err := env.prepareWorkspace(ctx, &f)
	if err != nil {
		return err
	}
	if env.Home != "" {
		if err := auth.ProtectHomeDir(env.Home); err != nil {
			return fmt.Errorf("protect terminal log directory: %w", err)
		}
		path := filepath.Join(env.Home, string(env.Product)+".log")
		file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return fmt.Errorf("open terminal log: %w", err)
		}
		output := &terminalLog{file: file}
		defer func() { result = errors.Join(result, output.close()) }()
		defer log.SetFlags(log.Flags())
		defer log.SetOutput(log.Writer())
		defer slog.SetDefault(slog.Default())
		slog.SetDefault(slog.New(slog.NewTextHandler(output, nil)))
	}
	return env.TUI(ctx, TUIOptions{
		OnStatus: env.OnStatus, OnChildSpawned: env.OnChildSpawned, Stdin: env.Stdin, Stdout: env.Stdout,
		ThreadID: f.resume, Latest: f.latest, Model: f.model, Preset: f.preset, Gate: f.gate, Worktree: f.worktree,
		Approval: f.approval, Sandbox: f.sandbox, Cwd: cwd, ExplicitCwd: f.dir != "" || f.worktree,
	})
}

func closeQuiet(conn io.Closer) error {
	if err := conn.Close(); err != nil && !errors.Is(err, io.ErrClosedPipe) && !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}

type cliSession struct {
	conn   io.ReadWriteCloser
	client *rpc.Conn
	book   *turnBook
}

func (env CLIEnv) connect(ctx context.Context) (*cliSession, error) {
	dialed, err := env.Dial(ctx)
	if err != nil {
		return nil, err
	}
	conn := &watchedConn{ReadWriteCloser: dialed, lost: make(chan struct{})}
	book := newTurnBook(env.Stderr)
	book.lost = conn.lost
	client := rpc.Dial(ctx, conn, book)
	s := &cliSession{conn: conn, client: client, book: book}
	params := rpc.InitializeParams{ClientInfo: rpc.ClientInfo{Name: string(env.Product), Version: "cli"}}
	if err := client.Initialize(ctx, params, &rpc.InitializeResult{}); err != nil {
		s.close(env)
		return nil, err
	}
	return s, nil
}

var errConnectionLost = errors.New("the daemon connection closed; reconnect and check the result before retrying")

type watchedConn struct {
	io.ReadWriteCloser
	lost chan struct{}
	once sync.Once
}

func (w *watchedConn) Read(p []byte) (int, error) {
	n, err := w.ReadWriteCloser.Read(p)
	if err != nil {
		w.once.Do(func() { close(w.lost) })
	}
	return n, err
}

func (s *cliSession) close(env CLIEnv) {
	if err := errors.Join(closeQuiet(s.client), closeQuiet(s.conn)); err != nil {
		fmt.Fprintf(env.Stderr, "%s: close: %v\n", env.Product, err)
	}
}

func (s *cliSession) latest(ctx context.Context) (string, error) {
	var list rpc.ThreadListResponse
	if err := s.client.Call(ctx, "thread/list", rpc.ThreadListParams{Limit: 1}, &list); err != nil {
		return "", err
	}
	if len(list.Data) == 0 {
		return "", errors.New("no thread to continue; omit -c to start a thread")
	}
	return list.Data[0].ID, nil
}

func (s *cliSession) awaitLogin(ctx context.Context, loginID string) error {
	note, err := s.book.waitLogin(ctx, loginID)
	if errors.Is(err, errConnectionLost) {
		return err
	}
	if err != nil {
		return errors.Join(err, s.cancelLogin(ctx, loginID))
	}
	if !note.Success {
		return errors.New(cmp.Or(note.Error, "sign-in did not finish; run login again"))
	}
	return nil
}

func (s *cliSession) cancelLogin(ctx context.Context, transactionID string) error {
	cancelCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), loginCancelTimeout)
	defer stop()
	params := rpc.AuthTransactionParams{TransactionID: transactionID}
	if err := s.client.Call(cancelCtx, rpc.MethodAuthCancel, params, &rpc.AuthCancelResponse{}); err != nil {
		return fmt.Errorf("cancel login: %w", err)
	}
	return nil
}

type openedThread struct {
	id     string
	active string
	last   *turnResult
}

func (s *cliSession) open(ctx context.Context, f cliFlags, cwd string) (openedThread, error) {
	id := f.resume
	if f.latest {
		latest, err := s.latest(ctx)
		if err != nil {
			return openedThread{}, err
		}
		id = latest
	}
	if id == "" {
		var started rpc.ThreadStartResponse
		params := rpc.ThreadStartParams{Model: f.model, ApprovalPolicy: approvalPolicy(f.approval), Sandbox: sandboxName(f.sandbox), Cwd: cwd, Gate: f.gate}
		err := s.client.Call(ctx, "thread/start", params, &started)
		s.book.lines.watch(started.Thread.ID)
		return openedThread{id: started.Thread.ID}, err
	}
	s.book.lines.watch(id)
	var resumed rpc.ThreadResumeResponse
	if err := s.client.Call(ctx, "thread/resume", rpc.ThreadResumeParams{ThreadID: id}, &resumed); err != nil {
		return openedThread{}, err
	}
	opened := openedThread{id: id}
	if turns := resumed.Thread.Turns; len(turns) > 0 {
		last := turns[len(turns)-1]
		if last.Status == "inProgress" {
			opened.active = last.ID
		}
		result := resultOf(last)
		opened.last = &result
	}
	return opened, nil
}
