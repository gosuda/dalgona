package webfetch

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dal/tool"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const defaultMaxBytes int64 = 1048576

var errFetchTimeout = errors.New("remote fetch timed out")

type Tool struct {
	cache  pageCache
	client *http.Client
	allow  func(net.IP) bool
}

type arguments struct {
	url      string
	maxBytes int64
}

type processResult struct {
	data   []byte
	exit   *runner.Exit
	path   string
	offset int64
}

func New() tool.Tool { return &Tool{client: newHTTPClient(), allow: publicAddrs} }

func (t *Tool) Spec() tool.Spec {
	return tool.Spec{
		Name:        "web_fetch",
		Description: "Fetch a public URL as untrusted Markdown or text. Increase max_bytes for truncated pages. Do not cite failed fetches.",
		Schema:      jsontext.Value(`{"type":"object","properties":{"url":{"type":"string"},"max_bytes":{"type":"integer","minimum":1,"maximum":16777216}},"required":["url"],"additionalProperties":false}`),
		Keep:        tool.KeepHead,
		Network:     true,
	}
}

func (t *Tool) Class() tool.Class { return tool.ClassRead }

func (t *Tool) Run(ctx context.Context, call tool.Call, env tool.Env) (tool.Result, error) {
	args, err := parseArgs(call.Args, t.allow)
	if err != nil {
		return tool.Result{}, err
	}
	if env.Runner == nil || tool.IsLocalRunner(env.Runner) {
		return t.execute(ctx, args)
	}
	return executeRemote(ctx, call.ID, args, env)
}

func newHTTPClient() *http.Client {
	return newClient(publicAddrs)
}

func newClient(allow func(net.IP) bool) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = dialGuard(allow)
	transport.TLSHandshakeTimeout = 10 * time.Second
	transport.ResponseHeaderTimeout = 15 * time.Second
	client := &http.Client{Transport: transport, Timeout: 30 * time.Second}
	client.CheckRedirect = checkRedirect(allow)
	return client
}

func publicAddrs(ip net.IP) bool {
	return !blockedIP(ip)
}

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("255.255.255.255/32"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("64:ff9b:1::/48"), netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("2001::/32"),
}

func blockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if !addr.IsValid() {
		return true
	}
	for _, prefix := range blockedPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func hostIP(host string) net.IP {
	bare, _, _ := strings.Cut(host, "%")
	return net.ParseIP(bare)
}

func dialGuard(allow func(net.IP) bool) func(context.Context, string, string) (net.Conn, error) {
	return guardedResolver(allow, net.DefaultResolver.LookupIPAddr)
}

func guardedResolver(allow func(net.IP) bool, resolve func(context.Context, string) ([]net.IPAddr, error)) func(context.Context, string, string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("web_fetch: invalid dial address: %w", err)
		}
		if ip := hostIP(host); ip != nil {
			if !allow(ip) {
				return nil, fmt.Errorf("web_fetch: blocked address %q", host)
			}
			return dialer.DialContext(ctx, network, address)
		}
		resolved, err := resolve(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("web_fetch: resolve %q: %w", host, err)
		}
		plan := dialPlan{dialer: dialer, network: network, host: host, port: port, addrs: resolved, allow: allow}
		return plan.connect(ctx)
	}
}

type dialPlan struct {
	dialer  *net.Dialer
	network string
	host    string
	port    string
	addrs   []net.IPAddr
	allow   func(net.IP) bool
}

func (plan dialPlan) connect(ctx context.Context) (net.Conn, error) {
	var lastErr error
	for _, addr := range plan.addrs {
		if !plan.allow(addr.IP) {
			continue
		}
		var conn net.Conn
		conn, lastErr = plan.dialer.DialContext(ctx, plan.network, net.JoinHostPort(addr.IP.String(), plan.port))
		if lastErr == nil {
			return conn, nil
		}
	}
	return nil, cmp.Or(lastErr, fmt.Errorf("web_fetch: host %q resolves only to blocked addresses", plan.host))
}

func checkRedirect(allow func(net.IP) bool) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("web_fetch: stopped after 10 redirects")
		}
		previous := via[len(via)-1].URL
		if previous.Scheme == "https" && req.URL.Scheme != "https" {
			return errors.New("blocked insecure redirect")
		}
		if !strings.EqualFold(previous.Host, req.URL.Host) || previous.Scheme != req.URL.Scheme {
			req.Header.Del("Referer")
			if previous.RawQuery != "" || req.URL.RawQuery != "" {
				return errors.New("blocked cross-origin redirect with query")
			}
		}
		return validateURL(req.URL.String(), allow)
	}
}

func readCapped(body io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read response body: %w", err)
	}
	return data, nil
}

type browserError struct{ url string }

func (e *browserError) Error() string { return "web_fetch: page needs a browser: " + e.url }

func renderBody(body []byte, contentType string, originalURL, finalURL *url.URL, maxBytes int64) ([]byte, error) {
	sourceLen := int64(len(body))
	body = body[:min(sourceLen, maxBytes)]
	mediaType := bodyMediaType(body, contentType)
	switch {
	case mediaType == "text/html" || mediaType == "application/xhtml+xml":
		enc, name, certain := charset.DetermineEncoding(body, contentType)
		if name != "utf-8" && (certain || !utf8.Valid(body)) {
			decoded, err := readCapped(enc.NewDecoder().Reader(bytes.NewReader(body)), maxBytes)
			if err != nil {
				return nil, err
			}
			body = decoded[:min(int64(len(decoded)), maxBytes)]
			sourceLen = max(sourceLen, int64(len(decoded)))
		}
		return renderHTML(body, sourceLen, originalURL, finalURL, maxBytes)
	case textualMediaType(mediaType):
		return limitText(body, sourceLen, maxBytes), nil
	default:
		return binaryPlaceholder(mediaType, body, sourceLen, maxBytes), nil
	}
}

func renderHTML(body []byte, sourceLen int64, originalURL, finalURL *url.URL, maxBytes int64) ([]byte, error) {
	if sourceLen > maxBytes {
		body = trimPartialRune(body)
	}
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("parse HTML: %w", err)
	}
	if LooksLikeAppShell(doc) {
		return nil, &browserError{url: originalURL.String()}
	}
	markdown, err := htmlMarkdown(doc, finalURL)
	if err != nil {
		return nil, err
	}
	return limitText(markdown, sourceLen, maxBytes), nil
}

func limitText(text []byte, sourceLen, maxBytes int64) []byte {
	truncated := sourceLen > maxBytes
	if int64(len(text)) > maxBytes {
		text = text[:maxBytes]
		truncated = true
	}
	if !truncated {
		return text
	}
	return withNotice(trimPartialRune(text), maxBytes)
}

func binaryPlaceholder(mediaType string, body []byte, sourceLen, maxBytes int64) []byte {
	text := []byte("[binary content " + mediaType + ", " + strconv.Itoa(len(body)) + " bytes]")
	if sourceLen > maxBytes {
		return withNotice(text, maxBytes)
	}
	return text
}

func withNotice(text []byte, maxBytes int64) []byte {
	return append(slices.Clip(text), "\n[content truncated at "+strconv.FormatInt(maxBytes, 10)+" bytes. Increase max_bytes up to 16777216 or use a smaller source.]"...)
}

func trimPartialRune(data []byte) []byte {
	for i := len(data) - 1; i >= 0 && i >= len(data)-utf8.UTFMax; i-- {
		if !utf8.RuneStart(data[i]) {
			continue
		}
		if utf8.FullRune(data[i:]) {
			return data
		}
		return data[:i]
	}
	return data
}

func bodyMediaType(body []byte, contentType string) string {
	if contentType == "" {
		return strings.ToLower(strings.SplitN(http.DetectContentType(body), ";", 2)[0])
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	}
	return strings.ToLower(mediaType)
}

func textualMediaType(mediaType string) bool {
	if strings.HasPrefix(mediaType, "text/") {
		return true
	}
	if strings.HasSuffix(mediaType, "+json") || strings.HasSuffix(mediaType, "+xml") {
		return true
	}
	switch mediaType {
	case "application/json", "application/xml", "application/javascript", "application/x-javascript", "application/x-www-form-urlencoded":
		return true
	default:
		return false
	}
}

func executeRemote(ctx context.Context, id string, args arguments, env tool.Env) (tool.Result, error) {
	if id == "" {
		return tool.Result{Failure: tool.FailureInternal}, errors.New("web_fetch: call id is required for remote fetch")
	}
	remoteCtx, cancel := context.WithTimeoutCause(ctx, 35*time.Second, errFetchTimeout)
	defer cancel()
	spec := runner.ProcessSpec{
		ID:      id,
		Argv:    []string{"@self", "__fetch", args.url, strconv.FormatInt(args.maxBytes, 10)},
		Dir:     env.Cwd,
		Sandbox: env.Sandbox,
	}
	if err := env.Runner.Start(remoteCtx, spec); err != nil {
		return tool.Result{Failure: tool.MachineryFailure(remoteCtx, err)}, fmt.Errorf("web_fetch: start subprocess: %w", err)
	}
	result, err := collectRemote(remoteCtx, env.Runner, id)
	if err != nil {
		failed := tool.Result{Failure: tool.MachineryFailure(remoteCtx, err)}
		if killErr := killRemote(remoteCtx, env.Runner, id); killErr != nil {
			return failed, errors.Join(err, killErr)
		}
		if waitErr := runner.AwaitExit(ctx, env.Runner, id, 5*time.Second); waitErr != nil {
			return failed, errors.Join(err, fmt.Errorf("web_fetch: wait for subprocess exit: %w", waitErr))
		}
		return failed, err
	}
	code := result.exit.Code
	return tool.Result{Output: result.data, OK: code == 0, ExitCode: &code, Path: result.path}, nil
}

func collectRemote(ctx context.Context, run runner.Runner, id string) (processResult, error) {
	var result processResult
	for {
		previous := result.offset
		out, err := run.Read(ctx, id, previous)
		if err != nil {
			return processResult{}, fmt.Errorf("web_fetch: read subprocess: %w", err)
		}
		result.data = append(result.data, out.Data...)
		result.offset = out.Next
		result.path = out.Path
		if out.Exit != nil {
			result.exit = out.Exit
		}
		if result.exit != nil {
			if result.offset == previous {
				return result, nil
			}
			continue
		}
		if !out.Alive {
			return processResult{}, errors.New("web_fetch: subprocess stopped without an exit record")
		}
		if err := waitRemote(ctx); err != nil {
			return processResult{}, err
		}
	}
}

func killRemote(ctx context.Context, run runner.Runner, id string) error {
	killCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if err := run.Signal(killCtx, id, runner.SignalKill); err != nil {
		return fmt.Errorf("web_fetch: kill subprocess: %w", err)
	}
	return nil
}

func waitRemote(ctx context.Context) error {
	timer := time.NewTimer(5 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("web_fetch: wait for subprocess: %w", context.Cause(ctx))
	case <-timer.C:
		return nil
	}
}

func Main(argv []string, stdout io.Writer) int {
	if len(argv) != 2 {
		_, _ = fmt.Fprint(stdout, "usage: __fetch <url> <max-bytes>")
		return 2
	}
	limit, err := positiveBytes(argv[1])
	if err != nil {
		_, _ = fmt.Fprint(stdout, err)
		return 2
	}
	args := arguments{url: argv[0], maxBytes: limit}
	if validationErr := validateURL(args.url, publicAddrs); validationErr != nil {
		_, _ = fmt.Fprint(stdout, validationErr)
		return 2
	}
	result, err := (&Tool{client: newHTTPClient()}).execute(context.Background(), args)
	if err != nil {
		_, _ = fmt.Fprint(stdout, err)
		return 1
	}
	if _, err := stdout.Write(result.Output); err != nil {
		return 1
	}
	if !result.OK {
		return 1
	}
	return 0
}

func parseArgs(raw jsontext.Value, allow func(net.IP) bool) (arguments, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.ReadToken()
	if err != nil {
		return arguments{}, fmt.Errorf("web_fetch: read arguments: %w", err)
	}
	if start.Kind() != '{' {
		return arguments{}, errors.New("web_fetch: arguments must be an object")
	}
	args := arguments{maxBytes: defaultMaxBytes}
	for decoder.PeekKind() != '}' {
		name, err := decoder.ReadToken()
		if err != nil {
			return arguments{}, fmt.Errorf("web_fetch: read argument name: %w", err)
		}
		if err := parseArgument(decoder, name.String(), &args); err != nil {
			return arguments{}, err
		}
	}
	if _, err := decoder.ReadToken(); err != nil {
		return arguments{}, fmt.Errorf("web_fetch: read argument end: %w", err)
	}
	if err := validateURL(args.url, allow); err != nil {
		return arguments{}, err
	}
	return args, nil
}

func parseArgument(decoder *jsontext.Decoder, name string, args *arguments) error {
	value, err := decoder.ReadValue()
	if err != nil {
		return fmt.Errorf("web_fetch: read argument %s: %w", name, err)
	}
	switch name {
	case "url":
		text, err := jsonString(value)
		if err != nil {
			return fmt.Errorf("web_fetch: invalid url: %w", err)
		}
		args.url = text
		return nil
	case "max_bytes":
		limit, err := positiveBytes(string(bytes.TrimSpace(value)))
		if err != nil {
			return fmt.Errorf("web_fetch: invalid max_bytes: %w", err)
		}
		args.maxBytes = limit
		return nil
	default:
		return nil
	}
}

func jsonString(value []byte) (string, error) {
	decoder := jsontext.NewDecoder(bytes.NewReader(value))
	token, err := decoder.ReadToken()
	if err != nil {
		return "", fmt.Errorf("read string: %w", err)
	}
	if token.Kind() != '"' {
		return "", errors.New("expected string")
	}
	return token.String(), nil
}

func positiveBytes(raw string) (int64, error) {
	limit, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("web_fetch: max_bytes must be an integer: %w", err)
	}
	if limit <= 0 || limit == int64(^uint64(0)>>1) {
		return 0, errors.New("web_fetch: max_bytes must be positive and less than the maximum signed integer")
	}
	if limit > 16<<20 {
		return 0, errors.New("web_fetch: max_bytes must be at most 16777216")
	}
	return limit, nil
}

func validateURL(raw string, allow func(net.IP) bool) error {
	parsed, err := url.ParseRequestURI(raw)
	if err != nil {
		return fmt.Errorf("web_fetch: invalid URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.Host == "" {
		return errors.New("web_fetch: URL must use http or https and include a host")
	}
	if parsed.User != nil {
		return errors.New("web_fetch: remove URL credentials")
	}
	if ip := hostIP(parsed.Hostname()); ip != nil && !allow(ip) {
		return fmt.Errorf("web_fetch: URL host %q is blocked", parsed.Hostname())
	}
	return nil
}

var _ tool.Tool = (*Tool)(nil)
