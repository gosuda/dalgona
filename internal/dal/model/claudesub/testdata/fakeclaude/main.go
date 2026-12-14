package main

import (
	"bufio"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type fakeConfig struct {
	Mode   string `json:"mode"`
	Record string `json:"record"`
}

type mcpConfig struct {
	MCPServers map[string]mcpServer `json:"mcpServers"`
}

type mcpServer struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

type rpcResponse struct {
	Result struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	} `json:"result"`
}

type bridge struct {
	url  string
	auth string
}

func main() {
	cfg, err := loadConfig()
	if err != nil {
		fail(err)
	}
	if err := run(cfg, os.Args[1:]); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(2)
}

func loadConfig() (fakeConfig, error) {
	exe, err := os.Executable()
	if err != nil {
		return fakeConfig{}, err
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "fake-claude.json"))
	if err != nil {
		return fakeConfig{}, err
	}
	var cfg fakeConfig
	return cfg, json.Unmarshal(raw, &cfg)
}

func run(cfg fakeConfig, args []string) error {
	switch cfg.Mode {
	case "login":
		return runAuth(args, func() error { return recordedLogin(cfg.Record, args) })
	case "fast-login":
		return runAuth(args, func() error { emit("Login successful."); return nil })
	case "error":
		_, _ = io.Copy(io.Discard, os.Stdin)
		emit(`{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["OAuth session expired and could not be refreshed"],"api_error_status":401}`)
		return nil
	case "bridge-gate":
		return runBridgeGate(args)
	case "inband-read":
		return runInBandRead(args)
	}
	return fmt.Errorf("unknown fake mode %q", cfg.Mode)
}

func runAuth(args []string, login func() error) error {
	if len(args) >= 2 && args[0] == "auth" && args[1] == "login" {
		return login()
	}
	if len(args) >= 2 && args[0] == "auth" && args[1] == "status" {
		emit(`{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty","email":"u@example.com","subscriptionType":"max"}`)
		return nil
	}
	return fmt.Errorf("unexpected arguments %q", args)
}

func recordedLogin(record string, args []string) error {
	lines := []string{"ARGV:" + strings.Join(args, " "), "DIR:" + os.Getenv("CLAUDE_CONFIG_DIR")}
	emit("If the browser didn't open, visit: https://claude.ai/oauth/authorize?code=true")
	browser := exec.Command(os.Getenv("BROWSER"), "https://claude.ai/oauth/authorize?auto=1") //nolint:gosec // G702: the test harness sets BROWSER to the capture helper
	if err := browser.Run(); err != nil {
		return err
	}
	code, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return err
	}
	lines = append(lines, "CODE:"+strings.TrimRight(code, "\r\n"))
	if err := os.WriteFile(record, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	emit("Login successful.")
	return nil
}

func flagValue(args []string, name string) string {
	i := slices.Index(args, name)
	if i < 0 || i+1 >= len(args) {
		return ""
	}
	return args[i+1]
}

func loadBridge(args []string) (bridge, error) {
	_, _ = io.Copy(io.Discard, os.Stdin)
	raw, err := os.ReadFile(flagValue(args, "--mcp-config"))
	if err != nil {
		return bridge{}, err
	}
	var cfg mcpConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return bridge{}, err
	}
	srv := cfg.MCPServers["dalgona"]
	return bridge{url: srv.URL, auth: srv.Headers["Authorization"]}, nil
}

func (b bridge) post(auth, body string) (int, rpcResponse, error) {
	req, err := http.NewRequest(http.MethodPost, b.url, strings.NewReader(body))
	if err != nil {
		return 0, rpcResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return 0, rpcResponse{}, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		return resp.StatusCode, rpcResponse{}, err
	}
	var out rpcResponse
	return resp.StatusCode, out, json.Unmarshal(raw, &out)
}

func expectStatus(b bridge, auth string, want int) error {
	got, _, err := b.post(auth, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("expected %d for authorization %q, got %d", want, auth, got)
	}
	return nil
}

func runBridgeGate(args []string) error {
	b, err := loadBridge(args)
	if err != nil {
		return err
	}
	if err = expectStatus(b, "", http.StatusUnauthorized); err != nil {
		return err
	}
	if err = expectStatus(b, "Bearer wrong-nonce", http.StatusForbidden); err != nil {
		return err
	}
	if err = checkAdvertised(b, flagValue(args, "--allowedTools")); err != nil {
		return err
	}
	text, err := callRead(b, "a.go")
	if err != nil {
		return err
	}
	emit(`{"type":"stream_event","event":{"type":"message_start","message":{"usage":{"input_tokens":12}}}}`)
	emitText(text)
	emit(`{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}}`)
	emit(`{"type":"result","subtype":"success","is_error":false,"usage":{"input_tokens":12,"output_tokens":5}}`)
	return nil
}

func checkAdvertised(b bridge, allowed string) error {
	status, listed, err := b.post(b.auth, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	if err != nil {
		return err
	}
	if status != http.StatusOK || len(listed.Result.Tools) != 3 {
		return fmt.Errorf("tools/list returned %d with %d tools", status, len(listed.Result.Tools))
	}
	advertised := make([]string, 0, len(listed.Result.Tools))
	for _, tool := range listed.Result.Tools {
		advertised = append(advertised, "mcp__dalgona__"+tool.Name)
	}
	permitted := strings.Split(allowed, ",")
	slices.Sort(advertised)
	slices.Sort(permitted)
	if !slices.Equal(slices.Compact(advertised), slices.Compact(permitted)) {
		return fmt.Errorf("CLI permissions %q differ from the advertised bridge tools %q", permitted, advertised)
	}
	return nil
}

func callRead(b bridge, path string) (string, error) {
	body := `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"read","arguments":{"path":"` + path + `"}}}`
	status, res, err := b.post(b.auth, body)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK || len(res.Result.Content) == 0 {
		return "", fmt.Errorf("tools/call returned %d", status)
	}
	return res.Result.Content[0].Text, nil
}

func runInBandRead(args []string) error {
	b, err := loadBridge(args)
	if err != nil {
		return err
	}
	text, err := callRead(b, "x.go")
	if err != nil {
		return err
	}
	emitText(text)
	emit(`{"type":"result","subtype":"success","is_error":false,"usage":{"input_tokens":4,"output_tokens":2}}`)
	return nil
}

func emitText(text string) {
	quoted, err := json.Marshal(text)
	if err != nil {
		fail(err)
	}
	emit(`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":` + string(quoted) + `}}}`)
}

func emit(line string) {
	_, _ = fmt.Fprintln(os.Stdout, line)
}
