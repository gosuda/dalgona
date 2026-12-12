package daemon

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/mcp"
)

const (
	methodMCPHealth    = "dalgona/mcp/health"
	methodMCPToggle    = "dalgona/mcp/toggle"
	methodMCPReconnect = "dalgona/mcp/reconnect"
)

type (
	mcpHealthParams struct {
		ThreadID string `json:"threadId,omitzero"`
		Name     string `json:"name,omitzero"`
		Probe    bool   `json:"probe,omitzero"`
	}
	mcpHealthRow struct {
		Name          string
		Source        string
		Enabled       bool
		Editable      bool
		Healthy       bool
		RuntimeStatus string
		AuthStatus    string
		ToolCount     int
		Error         string
		LatencyMs     int64
		HasLatency    bool
	}
	mcpHealthResult struct {
		Version string
		Servers []mcpHealthRow
	}
	mcpToggleParams struct {
		ThreadID string `json:"threadId"`
		Name     string `json:"name"`
		Enabled  *bool  `json:"enabled"`
	}
	mcpToggleResult struct {
		Name            string
		Enabled         bool
		Version         string
		RuntimeStatus   string
		RestartRequired bool
	}
	mcpReconnectParams struct {
		ThreadID string `json:"threadId"`
		Name     string `json:"name"`
	}
	mcpReconnectResult struct {
		Version         string
		Reconnected     []string
		RestartRequired []string
		Servers         []mcpHealthRow
	}
)

func (r mcpHealthRow) Encode(o *rpc.Writer) {
	o.Open()
	o.Str("name", r.Name)
	o.Str("source", r.Source)
	o.Bool("enabled", r.Enabled)
	o.Bool("editable", r.Editable)
	o.Bool("healthy", r.Healthy)
	o.Str("runtimeStatus", r.RuntimeStatus)
	o.Str("authStatus", cmp.Or(r.AuthStatus, "unsupported"))
	o.Int("toolCount", int64(r.ToolCount))
	o.OptStr("error", r.Error)
	if r.HasLatency {
		o.Int("latencyMs", r.LatencyMs)
	}
	o.Close()
}

func (r mcpHealthResult) Encode(o *rpc.Writer) {
	o.Open()
	o.Str("version", r.Version)
	o.Key("servers")
	o.OpenArray()
	for _, row := range r.Servers {
		row.Encode(o)
	}
	o.CloseArray()
	o.Close()
}

func (r mcpToggleResult) Encode(o *rpc.Writer) {
	o.Open()
	o.Str("name", r.Name)
	o.Bool("enabled", r.Enabled)
	o.Str("version", r.Version)
	o.Str("runtimeStatus", r.RuntimeStatus)
	o.Bool("restartRequired", r.RestartRequired)
	o.Close()
}

func (r mcpReconnectResult) Encode(o *rpc.Writer) {
	o.Open()
	o.Str("version", r.Version)
	encodeStringSlice(o, "reconnected", r.Reconnected)
	encodeStringSlice(o, "restartRequired", r.RestartRequired)
	o.Key("servers")
	o.OpenArray()
	for _, row := range r.Servers {
		row.Encode(o)
	}
	o.CloseArray()
	o.Close()
}

func encodeStringSlice(o *rpc.Writer, key string, items []string) {
	o.Key(key)
	o.OpenArray()
	for _, item := range items {
		o.Text(item)
	}
	o.CloseArray()
}

func (c mcpConfigCall) health(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeNative[mcpHealthParams](params)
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
	rows, err := c.buildHealthRows(ctx, cwd, inventory, p)
	if err != nil {
		return nil, err
	}
	return rpc.Marshal(mcpHealthResult{Version: inventory.Version, Servers: rows})
}

func (c mcpConfigCall) buildHealthRows(ctx context.Context, cwd string, inventory agent.MCPInventory, p mcpHealthParams) ([]mcpHealthRow, error) {
	statusByName := map[string]agent.MCPServerStatus{}
	for _, st := range c.host.MCPStatus(ctx, cwd) {
		statusByName[st.Name] = st
	}
	disabled, err := config.ReadDisabledMCPServers(c.host.Config().Home)
	if err != nil {
		return nil, nativeFailure(rpc.ErrorUnavailable, "read disabled MCP servers: "+err.Error())
	}
	rows, seen := c.effectiveHealthRows(ctx, inventory, statusByName, p)
	rows = appendDisabledHealthRows(rows, seen, disabled, p.Name)
	slices.SortFunc(rows, func(a, b mcpHealthRow) int { return cmp.Compare(a.Name, b.Name) })
	return rows, nil
}

func (c mcpConfigCall) effectiveHealthRows(ctx context.Context, inventory agent.MCPInventory, statusByName map[string]agent.MCPServerStatus, p mcpHealthParams) ([]mcpHealthRow, map[string]bool) {
	rows := make([]mcpHealthRow, 0, len(inventory.Servers))
	seen := map[string]bool{}
	for _, entry := range inventory.Servers {
		if !entry.Effective || (p.Name != "" && entry.Name != p.Name) {
			continue
		}
		seen[entry.Name] = true
		rows = append(rows, c.projectHealthRow(ctx, entry, statusByName[entry.Name], p.Probe))
	}
	return rows, seen
}

func appendDisabledHealthRows(rows []mcpHealthRow, seen map[string]bool, disabled map[string]config.MCPServerSpec, filter string) []mcpHealthRow {
	for _, name := range slices.Sorted(maps.Keys(disabled)) {
		if seen[name] || (filter != "" && name != filter) {
			continue
		}
		rows = append(rows, disabledHealthRow(name))
	}
	return rows
}

func (c mcpConfigCall) projectHealthRow(ctx context.Context, entry agent.MCPInventoryServer, st agent.MCPServerStatus, probe bool) mcpHealthRow {
	row := mcpHealthRow{
		Name:          entry.Name,
		Source:        entry.Source,
		Enabled:       true,
		Editable:      entry.Source == mcpSourceUser,
		Healthy:       st.Status == "connected",
		RuntimeStatus: cmp.Or(st.Status, "stopped"),
		AuthStatus:    cmp.Or(st.AuthStatus, "unsupported"),
		ToolCount:     len(st.Tools),
		Error:         st.Error,
	}
	if !probe {
		return row
	}
	return c.applyLiveProbe(ctx, entry, row)
}

func (c mcpConfigCall) applyLiveProbe(ctx context.Context, entry agent.MCPInventoryServer, row mcpHealthRow) mcpHealthRow {
	authOpts := mcp.AuthOptions{
		Name:           entry.Name,
		URL:            entry.Config.URL,
		BearerTokenEnv: entry.Config.BearerTokenEnv,
		OAuth:          entry.Config.OAuth,
		OAuthClientID:  entry.Config.OAuthClientID,
		Home:           c.host.Config().Home,
		Store:          c.host.Auth(),
	}
	if entry.Config.OAuth && mcp.AuthStatus(authOpts) != mcp.AuthOAuth {
		row.Healthy = false
		row.RuntimeStatus = "authenticationRequired"
		row.Error = "login required: run dalgona mcp login " + entry.Name
		return row
	}
	source, err := mcp.NewTokenSource(authOpts)
	if err != nil {
		row.Healthy = false
		row.Error = err.Error()
		return row
	}
	status := mcp.CheckHealth(ctx, mcpConfigForSpec(entry.Name, entry.Config, source))
	row.Healthy = status.Healthy
	row.LatencyMs = status.LatencyMs
	row.HasLatency = true
	if status.Healthy {
		row.RuntimeStatus = "connected"
		row.Error = ""
		return row
	}
	row.RuntimeStatus = "failed"
	row.Error = status.Error
	return row
}

func disabledHealthRow(name string) mcpHealthRow {
	return mcpHealthRow{
		Name:          name,
		Source:        mcpSourceUser,
		Enabled:       false,
		Editable:      true,
		Healthy:       false,
		RuntimeStatus: "disabled",
		AuthStatus:    "unsupported",
	}
}

func mcpConfigForSpec(name string, spec config.MCPServerSpec, authSource mcp.TokenSource) mcp.Config {
	env := make([]string, 0, len(spec.Env))
	for _, key := range slices.Sorted(maps.Keys(spec.Env)) {
		env = append(env, key+"="+spec.Env[key])
	}
	return mcp.Config{
		Name:    name,
		Command: spec.Command,
		Args:    spec.Args,
		Env:     env,
		URL:     spec.URL,
		Auth:    authSource,
	}
}

func (c mcpConfigCall) toggle(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeMCPToggleParams(params)
	if err != nil {
		return nil, err
	}
	cwd, err := c.workspace(p.ThreadID)
	if err != nil {
		return nil, err
	}
	c.service.write.Lock()
	defer c.service.write.Unlock()
	if *p.Enabled {
		return c.enableServer(ctx, cwd, p.Name)
	}
	return c.disableServer(ctx, cwd, p.Name)
}

func decodeMCPToggleParams(params jsontext.Value) (mcpToggleParams, error) {
	p, err := decodeNative[mcpToggleParams](params)
	if err != nil {
		return p, err
	}
	if err = checkServerName(p.Name); err != nil {
		return p, err
	}
	if p.Enabled == nil {
		return p, invalidNative("enabled is required")
	}
	return p, nil
}

type mcpToggleTarget struct {
	cwd      string
	name     string
	user     config.UserMCPServers
	disabled map[string]config.MCPServerSpec
}

func (c mcpConfigCall) disableServer(ctx context.Context, cwd, name string) (jsontext.Value, error) {
	home := c.host.Config().Home
	inventory, user, err := c.snapshot(cwd)
	if err != nil {
		return nil, err
	}
	disabled, err := config.ReadDisabledMCPServers(home)
	if err != nil {
		return nil, nativeFailure(rpc.ErrorUnavailable, "read disabled MCP servers: "+err.Error())
	}
	if _, alreadyDisabled := disabled[name]; alreadyDisabled && !user.InSettings[name] {
		status := runtimeStatusForToggle(c.host.MCPStatus(ctx, cwd), name, "disabled")
		return rpc.Marshal(mcpToggleResult{Name: name, Enabled: false, Version: inventory.Version, RuntimeStatus: status})
	}
	restart, err := c.persistDisabledServer(ctx, mcpToggleTarget{cwd: cwd, name: name, user: user, disabled: disabled})
	if err != nil {
		return nil, err
	}
	after, err := c.inventory(ctx, cwd)
	if err != nil {
		return nil, err
	}
	status := runtimeStatusForToggle(c.host.MCPStatus(ctx, cwd), name, "disabled")
	return rpc.Marshal(mcpToggleResult{
		Name:            name,
		Enabled:         false,
		Version:         after.Version,
		RuntimeStatus:   status,
		RestartRequired: slices.Contains(restart, name),
	})
}

func (c mcpConfigCall) persistDisabledServer(ctx context.Context, target mcpToggleTarget) ([]string, error) {
	if err := ensureToggleableUserServer(target.name, target.user); err != nil {
		return nil, err
	}
	home := c.host.Config().Home
	prevSpec, hadPrev := target.disabled[target.name]
	target.disabled[target.name] = target.user.Servers[target.name]
	if err := c.service.saveDisabled(home, target.disabled); err != nil {
		return nil, nativeFailure(rpc.ErrorUnavailable, "write disabled MCP servers: "+err.Error())
	}
	if _, err := config.WriteSettingsIf(home, target.user.SettingsVersion, config.SettingEdit{Key: mcpServersSettings + target.name}); err != nil {
		if hadPrev {
			target.disabled[target.name] = prevSpec
		} else {
			delete(target.disabled, target.name)
		}
		rollbackErr := c.service.saveDisabled(home, target.disabled)
		return nil, c.toggleSettingsWriteError(ctx, target.cwd, "disable", err, rollbackErr)
	}
	restart, err := c.service.batteries.ReloadUserMCP()
	if err != nil {
		return nil, nativeFailure(rpc.ErrorUnavailable, "reload MCP servers: "+err.Error())
	}
	return restart, nil
}

func (c mcpConfigCall) enableServer(ctx context.Context, cwd, name string) (jsontext.Value, error) {
	home := c.host.Config().Home
	inventory, user, err := c.snapshot(cwd)
	if err != nil {
		return nil, err
	}
	if _, active := user.Servers[name]; active {
		status := runtimeStatusForToggle(c.host.MCPStatus(ctx, cwd), name, "starting")
		return rpc.Marshal(mcpToggleResult{Name: name, Enabled: true, Version: inventory.Version, RuntimeStatus: status})
	}
	disabled, err := config.ReadDisabledMCPServers(home)
	if err != nil {
		return nil, nativeFailure(rpc.ErrorUnavailable, "read disabled MCP servers: "+err.Error())
	}
	spec, ok := disabled[name]
	if !ok {
		return nil, invalidNative("MCP server " + strconv.Quote(name) + " is not disabled")
	}
	restart, err := c.applyEnableServer(ctx, mcpToggleTarget{cwd: cwd, name: name, user: user, disabled: disabled}, spec)
	if err != nil {
		return nil, err
	}
	after, err := c.inventory(ctx, cwd)
	if err != nil {
		return nil, err
	}
	status := runtimeStatusForToggle(c.host.MCPStatus(ctx, cwd), name, "starting")
	return rpc.Marshal(mcpToggleResult{
		Name:            name,
		Enabled:         true,
		Version:         after.Version,
		RuntimeStatus:   status,
		RestartRequired: slices.Contains(restart, name),
	})
}

func (c mcpConfigCall) applyEnableServer(ctx context.Context, target mcpToggleTarget, spec config.MCPServerSpec) ([]string, error) {
	home := c.host.Config().Home
	edit := config.SettingEdit{Key: mcpServersSettings + target.name, Value: mcpSpecTable(spec)}
	newVersion, err := config.WriteSettingsIf(home, target.user.SettingsVersion, edit)
	if err != nil {
		return nil, c.toggleSettingsWriteError(ctx, target.cwd, "enable", err, nil)
	}
	delete(target.disabled, target.name)
	if err = c.service.saveDisabled(home, target.disabled); err != nil {
		_, rollbackErr := config.WriteSettingsIf(home, newVersion, config.SettingEdit{Key: mcpServersSettings + target.name})
		if rollbackErr != nil {
			return nil, nativeFailure(rpc.ErrorUnavailable, "remove disabled MCP server: "+err.Error()+"; rollback settings.toml: "+rollbackErr.Error())
		}
		return nil, nativeFailure(rpc.ErrorUnavailable, "remove disabled MCP server: "+err.Error())
	}
	restart, err := c.service.batteries.ReloadUserMCP()
	if err != nil {
		return nil, nativeFailure(rpc.ErrorUnavailable, "reload MCP servers: "+err.Error())
	}
	return restart, nil
}

func (c mcpConfigCall) toggleSettingsWriteError(ctx context.Context, cwd, op string, writeErr, rollbackErr error) error {
	if rollbackErr != nil {
		return nativeFailure(rpc.ErrorUnavailable, "rollback disabled MCP servers: "+rollbackErr.Error())
	}
	if errors.Is(writeErr, config.ErrSettingsChanged) {
		current, _ := c.inventory(ctx, cwd)
		return staleMCPConfig(current.Version, "settings.toml changed during "+op+"; retry dalgona/mcp/toggle")
	}
	return invalidNative(writeErr.Error())
}

func ensureToggleableUserServer(name string, user config.UserMCPServers) error {
	if user.InSettings[name] {
		return nil
	}
	if _, inConfig := user.Servers[name]; inConfig {
		return invalidNative("server " + strconv.Quote(name) + " is defined in config.toml; toggle or remove it there")
	}
	return invalidNative("no user server is named " + strconv.Quote(name))
}

func runtimeStatusForToggle(statuses []agent.MCPServerStatus, name, fallback string) string {
	for _, st := range statuses {
		if st.Name == name {
			return cmp.Or(st.Status, fallback)
		}
	}
	return fallback
}

func (c mcpConfigCall) reconnect(ctx context.Context, params jsontext.Value) (jsontext.Value, error) {
	p, err := decodeNative[mcpReconnectParams](params)
	if err != nil {
		return nil, err
	}
	p.Name = strings.TrimSpace(p.Name)
	cwd, err := c.workspace(p.ThreadID)
	if err != nil {
		return nil, err
	}
	c.service.write.Lock()
	defer c.service.write.Unlock()
	inventory, user, err := c.snapshot(cwd)
	if err != nil {
		return nil, err
	}
	targets, restart, err := selectReconnectTargets(inventory, user, p.Name)
	if err != nil {
		return nil, err
	}
	reconnected := []string{}
	if len(targets) > 0 {
		reconnected, err = c.service.batteries.ReconnectUserMCP(ctx, targets)
		if err != nil {
			return nil, nativeFailure(rpc.ErrorUnavailable, "reconnect MCP servers: "+err.Error())
		}
	}
	after, err := c.inventory(ctx, cwd)
	if err != nil {
		return nil, err
	}
	rows, err := c.buildHealthRows(ctx, cwd, after, mcpHealthParams{ThreadID: p.ThreadID, Name: p.Name})
	if err != nil {
		return nil, err
	}
	return rpc.Marshal(mcpReconnectResult{
		Version:         after.Version,
		Reconnected:     reconnected,
		RestartRequired: restart,
		Servers:         rows,
	})
}

func selectReconnectTargets(inventory agent.MCPInventory, user config.UserMCPServers, name string) ([]string, []string, error) {
	if name == "" {
		return slices.Sorted(maps.Keys(user.Servers)), nil, nil
	}
	if !slices.ContainsFunc(inventory.Servers, func(s agent.MCPInventoryServer) bool { return s.Effective && s.Name == name }) {
		return nil, nil, invalidNative("unknown MCP server " + strconv.Quote(name))
	}
	if _, isUser := user.Servers[name]; isUser {
		return []string{name}, nil, nil
	}
	return nil, []string{name}, nil
}

func mcpSpecTable(spec config.MCPServerSpec) map[string]any {
	if spec.URL != "" {
		return mcpHTTPTableSpec(spec)
	}
	table := map[string]any{"command": spec.Command}
	if len(spec.Args) > 0 {
		table["args"] = slices.Clone(spec.Args)
	}
	if len(spec.Env) > 0 {
		table["env"] = maps.Clone(spec.Env)
	}
	return table
}

func mcpHTTPTableSpec(spec config.MCPServerSpec) map[string]any {
	table := map[string]any{"url": spec.URL}
	if spec.BearerTokenEnv != "" {
		table["bearer_token_env"] = spec.BearerTokenEnv
	}
	if spec.OAuth {
		table["oauth"] = true
	}
	if len(spec.OAuthScopes) > 0 {
		table["oauth_scopes"] = slices.Clone(spec.OAuthScopes)
	}
	if spec.OAuthClientID != "" {
		table["oauth_client_id"] = spec.OAuthClientID
	}
	if spec.OAuthCallbackPort != 0 {
		table["oauth_callback_port"] = int64(spec.OAuthCallbackPort)
	}
	return table
}
