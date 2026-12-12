package daemon

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/battery"
)

const (
	mcpEditLimit       = 32
	mcpWriteBytes      = 256 << 10
	mcpIssuedLimit     = 256
	mcpNameBytes       = 256
	mcpSourceUser      = "user"
	mcpActionPut       = "put"
	mcpActionRemove    = "remove"
	mcpServersSettings = "mcp_servers."
)

type mcpConfigService struct {
	batteries     *battery.Daemon
	writeDisabled func(string, map[string]config.MCPServerSpec) error
	write         sync.Mutex
	mu            sync.Mutex
	issued        map[string]string
	order         []string
}

type mcpConfigCall struct {
	service *mcpConfigService
	host    *agent.Host
}

func newMCPConfigService(batteries *battery.Daemon) *mcpConfigService {
	return &mcpConfigService{
		batteries:     batteries,
		writeDisabled: config.WriteDisabledMCPServers,
		issued:        map[string]string{},
	}
}

func (m *mcpConfigService) saveDisabled(home string, disabled map[string]config.MCPServerSpec) error {
	if m.writeDisabled != nil {
		return m.writeDisabled(home, disabled)
	}
	return config.WriteDisabledMCPServers(home, disabled)
}

func (m *mcpConfigService) extensions(host *agent.Host) map[string]rpcserver.Extension {
	call := mcpConfigCall{service: m, host: host}
	return map[string]rpcserver.Extension{
		rpc.MethodMCPConfigRead: rpcserver.WithDeadline(rpcserver.PageDeadline, call.read),
		methodMCPHealth:         rpcserver.WithDeadline(rpcserver.PageDeadline, call.health),
		methodMCPToggle:         call.toggle,
		methodMCPReconnect:      call.reconnect,
	}
}

func (m *mcpConfigService) operations(host *agent.Host) map[string]rpcserver.Extension {
	call := mcpConfigCall{service: m, host: host}
	return map[string]rpcserver.Extension{rpc.MethodMCPConfigWrite: call.write}
}

func (m *mcpConfigService) remember(version, cwd string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, known := m.issued[version]; known {
		return
	}
	if len(m.order) == mcpIssuedLimit {
		delete(m.issued, m.order[0])
		m.order = m.order[1:]
	}
	m.issued[version] = cwd
	m.order = append(m.order, version)
}

func (m *mcpConfigService) workspaceOf(version string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cwd, ok := m.issued[version]
	return cwd, ok
}

func (c mcpConfigCall) read(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeNative[rpc.MCPConfigReadParams](params)
	if err != nil {
		return nil, err
	}
	cwd, err := c.workspace(p.ThreadID)
	if err != nil {
		return nil, err
	}
	inventory, err := c.inventory(ctx, cwd)
	if err != nil {
		return nil, err
	}
	view := rpc.MCPConfigInventory{
		Version:          inventory.Version,
		Servers:          make([]rpc.MCPServer, 0, len(inventory.Servers)),
		TrustedWorkspace: inventory.TrustedWorkspace,
	}
	for _, server := range inventory.Servers {
		view.Servers = append(view.Servers, rpc.MCPServer{
			Name: server.Name, Source: server.Source, Editable: server.Source == mcpSourceUser,
			Config: projectMCPConfig(server.Config), Effective: server.Effective,
		})
	}
	return encodeNative(view)
}

func (c mcpConfigCall) write(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	if len(params) > mcpWriteBytes {
		return nil, nativeFailure(rpc.ErrorLimitExceeded, "the MCP configuration edit exceeds 256 KiB; send fewer edits")
	}
	p, err := decodeNative[rpc.MCPConfigWriteParams](params)
	if err != nil {
		return nil, err
	}
	if len(p.Edits) > mcpEditLimit {
		return nil, nativeFailure(rpc.ErrorLimitExceeded, "send at most 32 MCP configuration edits at once")
	}
	c.service.write.Lock()
	defer c.service.write.Unlock()
	cwd, ok := c.service.workspaceOf(p.ExpectedVersion)
	if !ok {
		return nil, staleMCPConfig("", "the MCP configuration version is unknown; read dalgona/mcp/config/read again")
	}
	user, err := c.expected(cwd, p.ExpectedVersion)
	if err != nil {
		return nil, err
	}
	return c.apply(ctx, cwd, user, p.Edits)
}

func (c mcpConfigCall) snapshot(cwd string) (agent.MCPInventory, config.UserMCPServers, error) {
	inventory, user, err := c.service.batteries.MCPConfigSnapshot(cwd)
	if err != nil {
		return agent.MCPInventory{}, config.UserMCPServers{}, nativeFailure(rpc.ErrorUnavailable, "read the MCP configuration: "+err.Error())
	}
	return inventory, user, nil
}

func (c mcpConfigCall) expected(cwd, version string) (config.UserMCPServers, error) {
	inventory, user, err := c.snapshot(cwd)
	if err != nil {
		return config.UserMCPServers{}, err
	}
	if inventory.Version != version {
		return config.UserMCPServers{}, staleMCPConfig(inventory.Version, "the MCP configuration changed; read dalgona/mcp/config/read again and reapply the edits")
	}
	return user, nil
}

func (c mcpConfigCall) apply(ctx context.Context, cwd string, user config.UserMCPServers, edits []rpc.MCPEdit) (jsontext.Value, error) {
	home := c.host.Config().Home
	settings, err := settingEdits(edits, user)
	if err != nil {
		return nil, err
	}
	if _, writeErr := config.WriteSettingsIf(home, user.SettingsVersion, settings...); writeErr != nil {
		if errors.Is(writeErr, config.ErrSettingsChanged) {
			current, _ := c.inventory(ctx, cwd)
			return nil, staleMCPConfig(current.Version, "settings.toml changed during the write; read dalgona/mcp/config/read again")
		}
		return nil, invalidNative(writeErr.Error())
	}
	restart, err := c.service.batteries.ReloadUserMCP()
	if err != nil {
		restart = restartRequired(c.host.MCPStatus(ctx, cwd), edits)
	}
	after, err := c.inventory(ctx, cwd)
	if err != nil {
		return nil, err
	}
	return encodeNative(rpc.MCPConfigWriteResult{Version: after.Version, RestartRequiredServers: restart})
}

func (c mcpConfigCall) inventory(ctx context.Context, cwd string) (agent.MCPInventory, error) {
	inventory, err := c.host.MCPInventory(ctx, cwd)
	if err != nil {
		return agent.MCPInventory{}, nativeFailure(rpc.ErrorUnavailable, "read the MCP configuration: "+err.Error())
	}
	c.service.remember(inventory.Version, cwd)
	return inventory, nil
}

func (c mcpConfigCall) workspace(threadID string) (string, error) {
	if threadID == "" {
		return c.host.Config().Cwd, nil
	}
	for _, info := range c.host.AllThreads() {
		if info.ID == threadID {
			return info.Cwd, nil
		}
	}
	return "", invalidNative("unknown thread " + strconv.Quote(threadID))
}

func projectMCPConfig(spec config.MCPServerSpec) rpc.MCPConfig {
	if spec.URL != "" {
		return rpc.MCPConfig{
			Kind: rpc.MCPKindHTTP, URL: spec.URL, BearerTokenEnv: spec.BearerTokenEnv, OAuth: spec.OAuth,
			OAuthScopes: spec.OAuthScopes, OAuthClientID: spec.OAuthClientID, OAuthCallbackPort: spec.OAuthCallbackPort,
		}
	}
	env := make(map[string]rpc.MCPEnvValue, len(spec.Env))
	for key := range spec.Env {
		env[key] = rpc.MCPEnvValue{Redacted: true}
	}
	return rpc.MCPConfig{Kind: rpc.MCPKindStdio, Command: spec.Command, Args: spec.Args, Env: env}
}

func settingEdits(edits []rpc.MCPEdit, user config.UserMCPServers) ([]config.SettingEdit, error) {
	if len(edits) == 0 {
		return nil, invalidNative("edits must hold at least one edit")
	}
	seen := map[string]bool{}
	settings := make([]config.SettingEdit, 0, len(edits))
	for _, edit := range edits {
		if seen[edit.Name] {
			return nil, invalidNative("edits name server " + strconv.Quote(edit.Name) + " twice; send one edit for each server")
		}
		seen[edit.Name] = true
		setting, err := settingEdit(edit, user)
		if err != nil {
			return nil, err
		}
		settings = append(settings, setting)
	}
	return settings, nil
}

func settingEdit(edit rpc.MCPEdit, user config.UserMCPServers) (config.SettingEdit, error) {
	if err := checkServerName(edit.Name); err != nil {
		return config.SettingEdit{}, err
	}
	key := mcpServersSettings + edit.Name
	switch edit.Action {
	case mcpActionRemove:
		return config.SettingEdit{Key: key}, removable(edit, user)
	case mcpActionPut:
		if edit.Config == nil {
			return config.SettingEdit{}, invalidNative("put for " + strconv.Quote(edit.Name) + " needs a config")
		}
		table, err := mcpConfigTable(*edit.Config, edit.Name, user.Servers[edit.Name].Env)
		return config.SettingEdit{Key: key, Value: table}, err
	}
	return config.SettingEdit{}, invalidNative("action must be put or remove")
}

func removable(edit rpc.MCPEdit, user config.UserMCPServers) error {
	name := strconv.Quote(edit.Name)
	_, defined := user.Servers[edit.Name]
	switch {
	case edit.Config != nil:
		return invalidNative("remove for " + name + " takes no config")
	case user.InSettings[edit.Name]:
		return nil
	case defined:
		return invalidNative("server " + name + " is defined in config.toml; remove it there")
	}
	return invalidNative("no user server is named " + name)
}

func checkServerName(name string) error {
	policy := textinput.Policy{Lines: textinput.SingleLine, Limit: textinput.Limit{Unit: textinput.Bytes, Max: mcpNameBytes}}
	if err := textinput.CheckRequest([]textinput.Item{{Field: "edits.name", Policy: policy, Text: name}}); err != nil {
		return invalidNative(err.Error())
	}
	if name == "" || strings.ContainsAny(name, ".\"") {
		return invalidNative("server names must be nonempty and contain no dot or quotation mark")
	}
	return nil
}

func mcpConfigTable(cfg rpc.MCPConfig, name string, stored map[string]string) (map[string]any, error) {
	switch cfg.Kind {
	case rpc.MCPKindStdio:
		return mcpStdioTable(cfg, name, stored)
	case rpc.MCPKindHTTP:
		return mcpHTTPTable(cfg, name)
	}
	return nil, invalidNative("config.kind for " + strconv.Quote(name) + " must be stdio or http")
}

func mcpStdioTable(cfg rpc.MCPConfig, name string, stored map[string]string) (map[string]any, error) {
	if cfg.HasHTTPFields() {
		return nil, invalidNative("the stdio config for " + strconv.Quote(name) + " takes no HTTP fields")
	}
	if cfg.Command == "" {
		return nil, invalidNative("the stdio config for " + strconv.Quote(name) + " needs a command")
	}
	table := map[string]any{"command": cfg.Command}
	if len(cfg.Args) > 0 {
		table["args"] = cfg.Args
	}
	env, err := resolveEnv(name, cfg.Env, stored)
	if len(env) > 0 {
		table["env"] = env
	}
	return table, err
}

func mcpHTTPTable(cfg rpc.MCPConfig, name string) (map[string]any, error) {
	if cfg.HasStdioFields() {
		return nil, invalidNative("the http config for " + strconv.Quote(name) + " takes no command, args, or env")
	}
	if cfg.URL == "" {
		return nil, invalidNative("the http config for " + strconv.Quote(name) + " needs a url")
	}
	table := map[string]any{"url": cfg.URL}
	for key, value := range httpOptionsTable(cfg) {
		table[key] = value
	}
	return table, nil
}

func httpOptionsTable(cfg rpc.MCPConfig) map[string]any {
	table := map[string]any{}
	for key, value := range httpOptionalFields(cfg) {
		if value != "" {
			table[key] = value
		}
	}
	if cfg.OAuth {
		table["oauth"] = true
	}
	if len(cfg.OAuthScopes) > 0 {
		table["oauth_scopes"] = cfg.OAuthScopes
	}
	if cfg.OAuthCallbackPort != 0 {
		table["oauth_callback_port"] = int64(cfg.OAuthCallbackPort)
	}
	return table
}

func httpOptionalFields(cfg rpc.MCPConfig) map[string]string {
	return map[string]string{"bearer_token_env": cfg.BearerTokenEnv, "oauth_client_id": cfg.OAuthClientID}
}

func resolveEnv(name string, entries map[string]rpc.MCPEnvValue, stored map[string]string) (map[string]string, error) {
	env := make(map[string]string, len(entries))
	for key, entry := range entries {
		value, err := resolveEnvValue(entry, name, key, stored)
		if err != nil {
			return nil, err
		}
		env[key] = value
	}
	return env, nil
}

func resolveEnvValue(entry rpc.MCPEnvValue, name, key string, stored map[string]string) (string, error) {
	where := "env " + strconv.Quote(key) + " of " + strconv.Quote(name)
	switch {
	case entry.Redacted:
		return "", invalidNative(where + " sends the redaction placeholder; send {value} or {preserve:true}")
	case entry.Value != nil && entry.Preserve:
		return "", invalidNative(where + " sets both value and preserve; send one")
	case entry.Value != nil:
		return *entry.Value, nil
	case !entry.Preserve:
		return "", invalidNative(where + " needs {value} or {preserve:true}")
	}
	value, ok := stored[key]
	if !ok {
		return "", invalidNative(where + " has no stored value to preserve; send {value}")
	}
	return value, nil
}

func restartRequired(running []agent.MCPServerStatus, edits []rpc.MCPEdit) []string {
	names := []string{}
	for _, edit := range edits {
		if slices.ContainsFunc(running, func(status agent.MCPServerStatus) bool { return status.Name == edit.Name }) {
			names = append(names, edit.Name)
		}
	}
	slices.Sort(names)
	return names
}

func staleMCPConfig(current, message string) error {
	native := rpc.NativeError(rpc.ErrorData{Kind: rpc.ErrorStaleRevision, CurrentRevision: current})
	return &rpc.RPCError{Code: native.Code, Message: message, Data: native.Data}
}
