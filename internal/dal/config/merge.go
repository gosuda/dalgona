package config

import (
	"bytes"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/keywords"
)

type fileDocBase struct {
	Model                *string                `toml:"model"`
	Preset               *string                `toml:"preset"`
	UsageReservePct      *int                   `toml:"usage_reserve_pct"`
	Reasoning            *string                `toml:"reasoning"`
	ApprovalValue        *string                `toml:"approval"`
	ToolMode             *string                `toml:"tool_mode"`
	Sandbox              sandboxDoc             `toml:"sandbox"`
	ShellEnv             *string                `toml:"shell_env"`
	Verbosity            *string                `toml:"verbosity"`
	Theme                *string                `toml:"theme"`
	Icons                *string                `toml:"icons"`
	StatusHide           *[]string              `toml:"status_hide"`
	Notifications        *bool                  `toml:"notifications"`
	EditStyle            editStyleDoc           `toml:"edit_style"`
	CompactionThreshold  *float64               `toml:"compaction_threshold"`
	CompactionKeepTokens *int                   `toml:"compaction_keep_tokens"`
	StreamStartTimeout   *string                `toml:"stream_start_timeout"`
	StreamIdleTimeout    *string                `toml:"stream_idle_timeout"`
	Limits               limitsDoc              `toml:"limits"`
	Runner               *string                `toml:"runner"`
	Remote               *string                `toml:"remote"`
	TLSCAFile            *string                `toml:"tls_ca_file"`
	Models               map[string]modelDoc    `toml:"models"`
	Runners              map[string]runnerDoc   `toml:"runners"`
	Remotes              map[string]remoteDoc   `toml:"remotes"`
	MCPServers           map[string]mcpDoc      `toml:"mcp_servers"`
	MCPTrustedWorkspaces []string               `toml:"mcp_trusted_workspaces"`
	Discovery            discoveryDoc           `toml:"discovery"`
	ApprovalDecider      approvalDeciderDoc     `toml:"approval_decider"`
	EditReview           editReviewDoc          `toml:"edit_review"`
	Eval                 *evalDoc               `toml:"eval"`
	Secrets              secretsDoc             `toml:"secrets"`
	Keywords             map[string]keywordDoc  `toml:"keywords"`
	Herdr                herdrDoc               `toml:"herdr"`
	Web                  webDoc                 `toml:"web"`
	Roles                rolesDoc               `toml:"roles"`
	Presets              map[string]presetDoc   `toml:"presets"`
	Memory               memoryDoc              `toml:"memory"`
	LSP                  lspDoc                 `toml:"lsp"`
	Advisor              advisorDoc             `toml:"advisor"`
	Advisors             map[string]advisorsDoc `toml:"advisors"`
	Daltoki              daltokiDoc             `toml:"daltoki"`
	FailureReports       failureReportsDoc      `toml:"failure_reports"`
}

type fileDoc struct {
	fileDocBase
	Providers            map[string]providerDoc
	DeclarativeProviders []declarativeProviderDoc
}

type limitsDoc struct {
	MaxSubagentStarts *int `toml:"max_subagent_starts"`
}

type editStyleDoc struct {
	Spec EditStyleSpec
	Set  bool
}

func (d *editStyleDoc) UnmarshalTOML(raw []byte) error {
	raw = bytes.TrimSpace(raw)
	var scalar struct {
		Value string `toml:"value"`
	}
	scalarRaw := append([]byte("value = "), raw...)
	if err := toml.Unmarshal(scalarRaw, &scalar); err == nil {
		d.Spec = EditStyleSpec{Default: scalar.Value}
		d.Set = true
		return nil
	}
	styles, err := decodeEditStyleTable(raw)
	if err != nil {
		return err
	}
	keys, err := orderedEditStyleKeys(raw)
	if err != nil {
		return fmt.Errorf("edit_style order: %w", err)
	}
	d.Spec = editStyleFromKeys(keys, styles)
	d.Set = true
	return nil
}

func decodeEditStyleTable(raw []byte) (map[string]string, error) {
	if len(raw) > 0 && raw[0] == '{' {
		var inline struct {
			Value map[string]string `toml:"value"`
		}
		if err := toml.Unmarshal(append([]byte("value = "), raw...), &inline); err != nil {
			return nil, fmt.Errorf("edit_style inline table: %w", err)
		}
		return inline.Value, nil
	}
	var styles map[string]string
	if err := toml.Unmarshal(raw, &styles); err != nil {
		return nil, fmt.Errorf("edit_style table: %w", err)
	}
	return styles, nil
}

func editStyleFromKeys(keys []string, styles map[string]string) EditStyleSpec {
	spec := EditStyleSpec{Rows: make([]EditStyleRow, 0, len(keys))}
	for _, key := range keys {
		if key == "default" {
			spec.Default = styles[key]
			continue
		}
		spec.Rows = append(spec.Rows, EditStyleRow{Glob: key, Style: styles[key]})
	}
	return spec
}

func orderedEditStyleKeys(raw []byte) ([]string, error) {
	if len(raw) > 0 && raw[0] == '{' {
		raw = append([]byte("edit_style = "), raw...)
	}
	var parser unstable.Parser
	parser.Reset(raw)
	var keys []string
	for parser.NextExpression() {
		expression := parser.Expression()
		if expression.Kind != unstable.KeyValue {
			continue
		}
		if expression.Value().Kind == unstable.InlineTable {
			children := expression.Value().Children()
			for children.Next() {
				keys = append(keys, tomlKey(children.Node()))
			}
			continue
		}
		keys = append(keys, tomlKey(expression))
	}
	if err := parser.Error(); err != nil {
		return nil, fmt.Errorf("parse edit_style: %w", err)
	}
	return keys, nil
}

func tomlKey(node *unstable.Node) string {
	parts := node.Key()
	var key strings.Builder
	for parts.Next() {
		if key.Len() > 0 {
			key.WriteByte('.')
		}
		key.Write(parts.Node().Data)
	}
	return key.String()
}

type (
	providerDoc struct {
		Wire      string              `toml:"wire"`
		BaseURL   string              `toml:"base_url"`
		APIKeyEnv string              `toml:"api_key_env"`
		Models    map[string]modelDoc `toml:"models"`
	}
	declarativeProviderDoc struct {
		ID        string              `toml:"id"`
		Wire      string              `toml:"wire"`
		BaseURL   string              `toml:"base_url"`
		APIKeyEnv string              `toml:"api_key_env"`
		Models    map[string]modelDoc `toml:"models"`
	}
	modelDoc struct {
		ContextWindow        *int     `toml:"context_window"`
		MaxOutput            *int     `toml:"max_output"`
		Efforts              []string `toml:"efforts"`
		Images               *bool    `toml:"images"`
		ToolChoice           *bool    `toml:"tool_choice"`
		InputUSDPerMTok      *float64 `toml:"input_usd_per_mtok"`
		OutputUSDPerMTok     *float64 `toml:"output_usd_per_mtok"`
		CacheReadUSDPerMTok  *float64 `toml:"cache_read_usd_per_mtok"`
		CacheWriteUSDPerMTok *float64 `toml:"cache_write_usd_per_mtok"`
	}
	runnerDoc struct {
		Service  string `toml:"service"`
		Image    string `toml:"image"`
		Template string `toml:"template"`
		URL      string `toml:"url"`
	}
	remoteDoc struct {
		Kind           *string `toml:"kind"`
		Service        *string `toml:"service"`
		Image          *string `toml:"image"`
		Template       *string `toml:"template"`
		URL            *string `toml:"url"`
		BoxID          *string `toml:"box_id"`
		TokenFile      *string `toml:"token_file"`
		MachineID      *string `toml:"machine_id"`
		PublicKeyPin   *string `toml:"public_key_pin"`
		SSHDestination *string `toml:"ssh_destination"`
		SSHPlatform    *string `toml:"ssh_platform"`
		SSHInstall     *string `toml:"ssh_install"`
	}
	mcpDoc struct {
		Command           string            `toml:"command"`
		Args              []string          `toml:"args"`
		Env               map[string]string `toml:"env"`
		URL               string            `toml:"url"`
		BearerTokenEnv    string            `toml:"bearer_token_env"`
		OAuth             bool              `toml:"oauth"`
		OAuthScopes       []string          `toml:"oauth_scopes"`
		OAuthClientID     string            `toml:"oauth_client_id"`
		OAuthCallbackPort int               `toml:"oauth_callback_port"`
	}
	discoveryDoc struct {
		Sources []string `toml:"sources"`
	}
	sandboxDoc struct {
		Mode          *string   `toml:"mode"`
		WritableRoots *[]string `toml:"writable_roots"`
		Network       *string   `toml:"network"`
		OnUnavailable *string   `toml:"on_unavailable"`
	}
	approvalDeciderDoc struct {
		Decider   *string  `toml:"decider"`
		Threshold *float64 `toml:"threshold"`
	}
	editReviewDoc struct {
		Enabled  *bool    `toml:"enabled"`
		Feedback []string `toml:"feedback"`
	}
	evalDoc struct {
		Uses []string `toml:"uses"`
	}
	secretsDoc struct {
		Patterns []string `toml:"patterns"`
		Builtin  *bool    `toml:"builtin"`
	}
	keywordDoc struct {
		Notice   string   `toml:"notice"`
		Text     string   `toml:"text"`
		Hue      []int    `toml:"hue"`
		Effort   string   `toml:"effort"`
		Requires []string `toml:"requires"`
		Enabled  *bool    `toml:"enabled"`
	}
	herdrDoc struct {
		SubagentPanes *bool `toml:"subagent_panes"`
	}
	webDoc struct {
		Listen   *string `toml:"listen"`
		Token    *string `toml:"token"`
		CertFile *string `toml:"cert_file"`
		KeyFile  *string `toml:"key_file"`
	}
	daltokiDoc struct {
		Enabled                 *bool    `toml:"enabled"`
		AppID                   *int64   `toml:"app_id"`
		PrivateKeyFile          *string  `toml:"private_key_file"`
		Repositories            []string `toml:"repositories"`
		PollIntervalSeconds     *int     `toml:"poll_interval_seconds"`
		WebhookSecretRef        *string  `toml:"webhook_secret_ref"`
		RelayURL                *string  `toml:"relay_url"`
		RelayTokenRef           *string  `toml:"relay_token_ref"`
		Concurrency             *int     `toml:"concurrency"`
		JobsPerDay              *int     `toml:"jobs_per_day"`
		Model                   *string  `toml:"model"`
		Profile                 *string  `toml:"profile"`
		JobTokenLimit           *int     `toml:"job_token_limit"`
		DailyTokenLimit         *int     `toml:"daily_token_limit"`
		JobCostLimitUSDMicros   *int64   `toml:"job_cost_limit_usd_micros"`
		DailyCostLimitUSDMicros *int64   `toml:"daily_cost_limit_usd_micros"`
	}
	failureReportsDoc struct {
		Enabled *bool   `toml:"enabled"`
		Auth    *string `toml:"auth"`
	}
	rolesDoc struct {
		Smol          *string `toml:"smol"`
		Slow          *string `toml:"slow"`
		Advisor       *string `toml:"advisor"`
		SmolEffort    *string `toml:"smol_effort"`
		SlowEffort    *string `toml:"slow_effort"`
		AdvisorEffort *string `toml:"advisor_effort"`
	}
)

func (c *Config) merge(current layer) error {
	if err := c.mergeScalars(current); err != nil {
		return err
	}
	if value := current.doc.Limits.MaxSubagentStarts; value != nil {
		if *value < 1 {
			source := lineMap(current.path, current.raw)["limits.max_subagent_starts"]
			return fmt.Errorf("%s:%d: limits.max_subagent_starts must be positive", filepath.Base(current.path), source.line)
		}
		c.MaxSubagentStarts = *value
	}
	if err := c.mergeProviders(current); err != nil {
		return err
	}
	c.mergeMaps(current.doc)
	if err := c.mergeMCPServers(current); err != nil {
		return err
	}
	c.mergeTables(current.doc)
	c.mergeAdvisor(current.doc)
	maps.Copy(c.lines, lineMap(current.path, current.raw))
	maps.Copy(c.lines, providerLineOrigins(current.path, current.raw))
	return nil
}

func (c *Config) mergeScalars(current layer) error {
	doc := current.doc
	set(doc.Model, &c.Model)
	set(doc.Preset, &c.Preset)
	set(doc.UsageReservePct, &c.UsageReservePct)
	set(doc.Reasoning, (*string)(&c.Reasoning))
	set(doc.ApprovalValue, (*string)(&c.Approval))
	set(doc.ToolMode, (*string)(&c.ToolMode))
	set(doc.ShellEnv, (*string)(&c.ShellEnv))
	set(doc.Verbosity, (*string)(&c.Verbosity))
	set(doc.Theme, (*string)(&c.Theme))
	set(doc.Icons, (*string)(&c.Icons))
	set(doc.StatusHide, &c.StatusHide)
	set(doc.Notifications, &c.Notifications)
	set(doc.Runner, &c.Runner)
	set(doc.Remote, &c.Remote)
	set(doc.TLSCAFile, &c.TLSCAFile)
	if c.TLSCAFile != "" && !filepath.IsAbs(c.TLSCAFile) {
		c.TLSCAFile = filepath.Join(c.Home, c.TLSCAFile)
	}
	if doc.EditStyle.Set {
		c.EditStyle = doc.EditStyle.Spec
	}
	if doc.CompactionThreshold != nil {
		c.CompactionThreshold = *doc.CompactionThreshold
	}
	if doc.CompactionKeepTokens != nil {
		c.CompactionKeepTokens = *doc.CompactionKeepTokens
	}
	if err := c.mergeDurations(current); err != nil {
		return err
	}
	return nil
}

func set[T any](source *T, target *T) {
	if source != nil {
		*target = *source
	}
}

func (c *Config) mergeDurations(current layer) error {
	for _, item := range []struct {
		key    string
		raw    *string
		target *time.Duration
	}{
		{key: "stream_start_timeout", raw: current.doc.StreamStartTimeout, target: &c.StreamStartTimeout},
		{key: "stream_idle_timeout", raw: current.doc.StreamIdleTimeout, target: &c.StreamIdleTimeout},
	} {
		if item.raw == nil {
			continue
		}
		value, err := time.ParseDuration(*item.raw)
		if err != nil {
			location := lineMap(current.path, current.raw)[item.key]
			return fmt.Errorf("%s:%d: %s: %w", location.file, location.line, item.key, err)
		}
		*item.target = value
	}
	return nil
}

func (c *Config) mergeMaps(doc *fileDoc) {
	c.mergeModels(doc)
	c.mergeBoxes(doc)
	c.mergePresets(doc)
	for word, value := range doc.Keywords {
		keyword := KeywordSpec{Notice: value.Notice, Text: value.Text, Effort: value.Effort, Requires: value.Requires}
		if len(value.Hue) == 2 {
			keyword.Hue = [2]int{value.Hue[0], value.Hue[1]}
		}
		if value.Enabled != nil {
			keyword.Enabled = *value.Enabled
		} else if existing, ok := c.Keywords[word]; ok {
			keyword.Enabled = existing.Enabled
		} else {
			keyword.Enabled = keywords.DefaultEnabled(string(c.Product), word)
		}
		c.Keywords[word] = keyword
	}
}

func (c *Config) mergeBoxes(doc *fileDoc) {
	for name, value := range doc.Runners {
		c.Runners[name] = RunnerSpec(value)
	}
	for name, value := range doc.Remotes {
		c.Remotes[name] = c.mergeRemote(c.Remotes[name], value)
	}
}

func (c *Config) mergeTables(doc *fileDoc) {
	mergeSandbox(&c.Sandbox, doc.Sandbox)
	if doc.Discovery.Sources != nil {
		c.Discovery.Sources = doc.Discovery.Sources
	}
	set(doc.ApprovalDecider.Decider, &c.ApprovalDecider.Decider)
	if doc.ApprovalDecider.Threshold != nil {
		c.ApprovalDecider.Threshold = *doc.ApprovalDecider.Threshold
	}
	if doc.EditReview.Enabled != nil {
		c.EditReview.Enabled = *doc.EditReview.Enabled
	}
	if doc.EditReview.Feedback != nil {
		c.EditReview.Feedback = doc.EditReview.Feedback
	}
	if doc.Eval != nil {
		c.Eval = EvalConfig{Uses: doc.Eval.Uses, Set: true}
	}
	if doc.Secrets.Patterns != nil {
		c.Secrets.Patterns = doc.Secrets.Patterns
	}
	set(doc.Secrets.Builtin, &c.Secrets.Builtin)
	if doc.Herdr.SubagentPanes != nil {
		c.Herdr.SubagentPanes = *doc.Herdr.SubagentPanes
	}
	mergeWeb(&c.Web, doc.Web)
	set(doc.Roles.Smol, &c.Roles.Smol)
	set(doc.Roles.Slow, &c.Roles.Slow)
	set(doc.Roles.Advisor, &c.Roles.Advisor)
	set(doc.Roles.SmolEffort, &c.Roles.SmolEffort)
	set(doc.Roles.SlowEffort, &c.Roles.SlowEffort)
	set(doc.Roles.AdvisorEffort, &c.Roles.AdvisorEffort)
	mergeMemory(&c.Memory, doc.Memory)
	mergeLSP(&c.LSP, doc.LSP)
	mergeDaltoki(&c.Daltoki, doc.Daltoki)
	set(doc.FailureReports.Enabled, &c.FailureReports.Enabled)
	set(doc.FailureReports.Auth, &c.FailureReports.Auth)
}

func mergeDaltoki(target *DaltokiConfig, source daltokiDoc) {
	set(source.Enabled, &target.Enabled)
	if source.AppID != nil {
		target.AppID = *source.AppID
	}
	set(source.PrivateKeyFile, &target.PrivateKeyFile)
	if source.Repositories != nil {
		target.Repositories = source.Repositories
	}
	set(source.PollIntervalSeconds, &target.PollIntervalSeconds)
	set(source.WebhookSecretRef, &target.WebhookSecretRef)
	set(source.RelayURL, &target.RelayURL)
	set(source.RelayTokenRef, &target.RelayTokenRef)
	set(source.Concurrency, &target.Concurrency)
	set(source.JobsPerDay, &target.JobsPerDay)
	set(source.Model, &target.Model)
	set(source.Profile, &target.Profile)
	set(source.JobTokenLimit, &target.JobTokenLimit)
	set(source.DailyTokenLimit, &target.DailyTokenLimit)
	if source.JobCostLimitUSDMicros != nil {
		target.JobCostLimitUSDMicros = *source.JobCostLimitUSDMicros
	}
	if source.DailyCostLimitUSDMicros != nil {
		target.DailyCostLimitUSDMicros = *source.DailyCostLimitUSDMicros
	}
}

func mergeSandbox(target *SandboxConfig, source sandboxDoc) {
	set(source.Mode, (*string)(&target.Mode))
	if source.WritableRoots != nil {
		target.WritableRoots = slices.Clone(*source.WritableRoots)
	}
	set(source.Network, (*string)(&target.Network))
	set(source.OnUnavailable, (*string)(&target.OnUnavailable))
}

func mergeWeb(target *WebConfig, source webDoc) {
	set(source.Listen, &target.Listen)
	set(source.Token, &target.Token)
	set(source.CertFile, &target.CertFile)
	set(source.KeyFile, &target.KeyFile)
}

func (c *Config) applyFlags(flags Flags) {
	c.setFlag(flags.Model, &c.Model, "model")
	c.setFlag(flags.Preset, &c.Preset, "preset")
	c.setFlag(flags.Gate, &c.Gate, "gate")
	if flags.Worktree {
		c.Worktree = true
		c.lines["worktree"] = origin{file: "flags", line: 0}
	}
	c.setFlag(flags.Reasoning, (*string)(&c.Reasoning), "reasoning")
	c.setFlag(flags.Approval, (*string)(&c.Approval), "approval")
	c.setFlag(flags.ToolMode, (*string)(&c.ToolMode), "tool_mode")
	c.setFlag(flags.Sandbox, (*string)(&c.Sandbox.Mode), "sandbox.mode")
	c.setFlag(flags.Runner, &c.Runner, "runner")
	c.setFlag(flags.Remote, &c.Remote, "remote")
	c.setFlag(flags.Cwd, &c.Cwd, "cwd")
}

func (c *Config) setFlag(source string, target *string, key string) {
	if source == "" {
		return
	}
	*target = source
	c.lines[key] = origin{file: "flags", line: 0}
}

type exactError string

func (e exactError) Error() string { return string(e) }

func (c *Config) validate() error {
	var errs []error
	errs = append(errs, c.validateEnums()...)
	errs = append(errs, c.validateApprovalDecider()...)
	errs = append(errs, c.validateEditStyle()...)
	errs = append(errs, c.validateRemotes()...)
	errs = append(errs, c.validateRunners()...)
	errs = append(errs, c.validateKeywords()...)
	errs = append(errs, c.validateAdvisors()...)
	errs = append(errs, c.validateStatusHideList()...)
	errs = append(errs, c.validateTLSCAFile()...)
	errs = append(errs, c.validateProviders()...)
	errs = append(errs, c.validateModelCapabilities()...)
	errs = append(errs, c.validatePrices()...)
	errs = append(errs, c.validatePresets()...)
	errs = append(errs, c.validateRoles()...)
	errs = append(errs, c.validateUsageReservePct()...)
	errs = append(errs, c.validateCompaction()...)
	errs = append(errs, c.validateMemory()...)
	errs = append(errs, c.validateLSP()...)
	if !one(c.FailureReports.Auth, "app", "gh") {
		errs = append(errs, errors.New("config: failure_reports.auth must be one of app, gh"))
	}
	return errors.Join(errs...)
}

const tlsCAMaxBytes = 1048576

func (c *Config) validateTLSCAFile() []error {
	if c.TLSCAFile == "" {
		return nil
	}
	info, err := os.Stat(c.TLSCAFile)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []error{c.tlsCAFileError("no such file")}
		}
		return []error{err}
	}
	if !info.Mode().IsRegular() {
		return []error{c.tlsCAFileError("not a regular file")}
	}
	if info.Size() > tlsCAMaxBytes {
		return []error{c.tlsCAFileError("larger than 1048576 bytes")}
	}
	data, err := os.ReadFile(c.TLSCAFile)
	if err != nil {
		return []error{err}
	}
	if !x509.NewCertPool().AppendCertsFromPEM(data) {
		return []error{c.tlsCAFileError("holds no PEM certificate")}
	}
	return nil
}

func (c *Config) tlsCAFileError(message string) error {
	return c.valueError("tls_ca_file", "tls_ca_file "+c.TLSCAFile+": "+message)
}

func (c *Config) validateCompaction() []error {
	var errs []error
	if !(c.CompactionThreshold >= 0 && c.CompactionThreshold <= 1) {
		errs = append(errs, c.valueError("compaction_threshold", "compaction_threshold must be in [0, 1]; 0 selects the default"))
	}
	if c.CompactionKeepTokens < 0 {
		errs = append(errs, c.valueError("compaction_keep_tokens", "compaction_keep_tokens must not be negative"))
	}
	return errs
}

func (c *Config) validateRoles() []error {
	var errs []error
	for _, entry := range []struct {
		key   string
		value string
	}{
		{"roles.smol_effort", c.Roles.SmolEffort},
		{"roles.slow_effort", c.Roles.SlowEffort},
		{"roles.advisor_effort", c.Roles.AdvisorEffort},
	} {
		if entry.value != "" && !one(entry.value, reasoningOptions...) {
			errs = append(errs, c.valueError(entry.key, entry.key+" must be one of "+strings.Join(reasoningOptions, ", ")))
		}
	}
	return errs
}

func (c *Config) validateEnums() []error {
	var errs []error
	for _, choice := range []struct {
		key     string
		value   string
		options []string
	}{
		{"approval", string(c.Approval), optionsOf("approval")},
		{"sandbox.mode", string(c.Sandbox.Mode), sandboxModeOptions},
		{"sandbox.network", string(c.Sandbox.Network), sandboxNetworkOptions},
		{"sandbox.on_unavailable", string(c.Sandbox.OnUnavailable), sandboxUnavailableOptions},
		{"tool_mode", string(c.ToolMode), optionsOf("tool_mode")},
		{"shell_env", string(c.ShellEnv), optionsOf("shell_env")},
		{"reasoning", string(c.Reasoning), reasoningOptions},
		{"verbosity", string(c.Verbosity), optionsOf("verbosity")},
		{"theme", string(c.Theme), optionsOf("theme")},
		{"icons", string(c.Icons), optionsOf("icons")},
	} {
		if !one(choice.value, choice.options...) {
			errs = append(errs, c.valueError(choice.key, choice.key+" must be one of "+strings.Join(choice.options, ", ")))
		}
	}
	return errs
}

func (c *Config) validateStatusHideList() []error {
	if err := validateStatusHide(c.StatusHide); err != nil {
		return []error{c.valueError("status_hide", err.Error())}
	}
	return nil
}

func (c *Config) validateApprovalDecider() []error {
	var errs []error
	if c.ApprovalDecider.Decider != "" {
		if _, err := decide.Parse(c.ApprovalDecider.Decider); err != nil {
			errs = append(errs, c.valueError("approval_decider.decider", "[approval_decider] decider must be decisions:<id> or llm:<role or id>"))
		}
	}
	if c.ApprovalDecider.Threshold <= 0 || c.ApprovalDecider.Threshold > 1 {
		errs = append(errs, c.valueError("approval_decider.threshold", "[approval_decider] threshold must be in (0, 1]"))
	}
	return errs
}

func (c *Config) validateEditStyle() []error {
	if c.EditStyle.Default == "" {
		return []error{exactError(c.originFile("edit_style") + ": edit_style table needs a default entry.")}
	}
	if !validEditStyle(c.EditStyle.Default) {
		return []error{exactError(c.originFile("edit_style") + ": " + editStyleError)}
	}
	for _, row := range c.EditStyle.Rows {
		if row.Glob == "" {
			return []error{exactError(c.originFile("edit_style") + ": edit_style keys must not be empty.")}
		}
		if !validEditStyle(row.Style) {
			return []error{exactError(c.originFile("edit_style") + ": " + editStyleError)}
		}
	}
	return nil
}

var editStyleOptions = []string{"anchor", "replace", "hashline", "hashline-light", "hashline-enhanced", "apply_patch", "magic", "simple", "balanced", "strict"}

var editStyleError = "edit_style must be one of " + strings.Join(editStyleOptions, ", ") + "."

func validEditStyle(style string) bool {
	return one(style, editStyleOptions...)
}

func ValidEditStyle(style string) bool {
	return validEditStyle(style)
}

func (c *Config) validateRunners() []error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(c.Runners)) {
		runner := c.Runners[name]
		if runner.Service != "sandbox0" {
			continue
		}
		key := "runners." + name
		if runner.Image != "" {
			errs = append(errs, fmt.Errorf("%s: runners.%s: sandbox0 takes template, not image", c.originFile(key), name))
		} else if runner.Template == "" {
			errs = append(errs, fmt.Errorf("%s: runners.%s: sandbox0 requires a template", c.originFile(key), name))
		}
	}
	return errs
}

func (c *Config) validateKeywords() []error {
	var errs []error
	for _, word := range slices.Sorted(maps.Keys(c.Keywords)) {
		if err := validateKeyword(c.Home, c.originFile("keywords."+word), word, c.Keywords[word]); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

func (c *Config) originFile(key string) string {
	if location, ok := c.lines[key]; ok {
		return location.file
	}
	return "config.toml"
}

func (c *Config) valueError(key, message string) error {
	location, ok := c.lines[key]
	if !ok {
		if root, _, hasDot := strings.Cut(key, "."); hasDot {
			location, ok = c.lines[root]
		}
	}
	if !ok {
		location = origin{file: "config.toml", line: 1}
	}
	if location.line == 0 {
		return fmt.Errorf("%s: %s", location.file, message)
	}
	return fmt.Errorf("%s:%d: %s", location.file, location.line, message)
}

func rejectLegacySandboxKeys(path string, raw []byte) error {
	section := ""
	var parser unstable.Parser
	parser.Reset(raw)
	for parser.NextExpression() {
		expression := parser.Expression()
		if expression.Kind == unstable.Table || expression.Kind == unstable.ArrayTable {
			section = tomlKey(expression)
			continue
		}
		if section != "" || expression.Kind != unstable.KeyValue {
			continue
		}
		if err := legacySandboxKeyError(path, raw, expression); err != nil {
			return err
		}
	}
	return nil
}

func legacySandboxKeyError(path string, raw []byte, expression *unstable.Node) error {
	key := tomlKey(expression)
	line := tomlKeyLine(raw, expression)
	if key == "sandbox" {
		if value := expression.Value(); value != nil && value.Kind != unstable.InlineTable {
			return fmt.Errorf("%s:%d: top-level key \"sandbox\" was removed; move it to [sandbox] mode", filepath.Base(path), line)
		}
	}
	if key == "sandbox_writable_roots" {
		return fmt.Errorf("%s:%d: top-level key \"sandbox_writable_roots\" was removed; move it to [sandbox] writable_roots", filepath.Base(path), line)
	}
	return nil
}

func one(value string, allowed ...string) bool {
	return slices.Contains(allowed, value)
}

var keywordWordRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,31}$`)

var builtinKeywords = map[string]bool{"ultrathink": true, "jevify": true, "workflowz": true, "orchestrate": true, "ratchet": true, "decide": true, "simplify": true}

func validateKeyword(home, originFile, word string, keyword KeywordSpec) error {
	if !keywordWordRe.MatchString(word) {
		return fmt.Errorf("%s: keyword %q must be lowercase letters, digits, _ or -, 2-32 chars", originFile, word)
	}
	if !builtinKeywords[word] && (keyword.Notice == "") == (keyword.Text == "") {
		return fmt.Errorf("%s: keyword %q needs exactly one of notice or text", originFile, word)
	}
	if builtinKeywords[word] && keyword.Notice != "" && keyword.Text != "" {
		return fmt.Errorf("%s: keyword %q needs exactly one of notice or text", originFile, word)
	}
	if keyword.Notice != "" && !keywordNoticeExists(home, keyword.Notice) {
		return fmt.Errorf("%s: keyword %q notice file %s not found", originFile, word, keyword.Notice)
	}
	return nil
}

func keywordNoticeExists(home, notice string) bool {
	clean := filepath.Clean(notice)
	if filepath.IsAbs(notice) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return false
	}
	info, err := os.Stat(filepath.Join(home, clean))
	return err == nil && info.Mode().IsRegular()
}

var dalgonaOnlyKeys = map[string]bool{"runner": true, "remote": true, "runners": true, "remotes": true, "mcp_servers": true, "mcp_trusted_workspaces": true, "discovery": true, "herdr": true, "web": true, "edit_review": true, "daltoki": true, "failure_reports": true}

func validateProductLayer(product Product, current layer) error {
	if product != ProductDal {
		return nil
	}
	var found *origin
	foundKey := ""
	for key, location := range lineMap(current.path, current.raw) {
		root, _, _ := strings.Cut(key, ".")
		if dalgonaOnlyKeys[root] && (found == nil || location.line < found.line) {
			found = &location
			foundKey = root
		}
	}
	if found == nil {
		return nil
	}
	return fmt.Errorf("%s:%d: %s is a dalgona setting", found.file, found.line, foundKey)
}

func lineMap(path string, raw []byte) map[string]origin {
	locations := map[string]origin{}
	section := ""
	var parser unstable.Parser
	parser.Reset(raw)
	for parser.NextExpression() {
		expression := parser.Expression()
		if expression.Kind == unstable.Table || expression.Kind == unstable.ArrayTable {
			section = tomlKey(expression)
			locations[section] = origin{file: filepath.Base(path), line: tomlKeyLine(raw, expression)}
			continue
		}
		if expression.Kind == unstable.KeyValue {
			key := tomlKey(expression)
			if section != "" {
				key = section + "." + key
			}
			locations[key] = origin{file: filepath.Base(path), line: tomlKeyLine(raw, expression)}
		}
	}
	return locations
}

func tomlKeyLine(raw []byte, node *unstable.Node) int {
	offset := node.Raw.Offset
	parts := node.Key()
	if parts.Next() {
		offset = parts.Node().Raw.Offset
	}
	return 1 + bytes.Count(raw[:offset], []byte{'\n'})
}

var ErrSettingsChanged = errors.New("settings.toml changed")

func WriteSettings(home string, edits ...SettingEdit) error {
	_, err := WriteSettingsIf(home, "", edits...)
	return err
}

func WriteSettingsIf(home, expectedVersion string, edits ...SettingEdit) (string, error) {
	unlock, err := auth.LockHome(home)
	if err != nil {
		return "", fmt.Errorf("lock settings write: %w", err)
	}
	defer func() { _ = unlock() }()
	path := filepath.Join(home, "settings.toml")
	raw, err := readSettingsFile(path)
	if err != nil {
		return "", err
	}
	if expectedVersion != "" && digestSettings(raw) != expectedVersion {
		return "", fmt.Errorf("%w; expected version %s", ErrSettingsChanged, expectedVersion)
	}
	original, doc, err := decodeSettingsDocument(path, raw)
	if err != nil {
		return "", err
	}
	if err := applySettingEdits(doc, edits); err != nil {
		return "", err
	}
	return persistSettingsDocument(home, path, doc, original)
}

func applySettingEdits(doc map[string]any, edits []SettingEdit) error {
	for _, edit := range edits {
		if err := applySettingEdit(doc, edit); err != nil {
			return err
		}
	}
	return nil
}

func applySettingEdit(doc map[string]any, edit SettingEdit) error {
	if updateEditStyleDefault(doc, edit) {
		return nil
	}
	parts, err := splitSettingKey(edit.Key)
	if err != nil {
		return err
	}
	setNested(doc, parts, edit.Value)
	return nil
}

func updateEditStyleDefault(doc map[string]any, edit SettingEdit) bool {
	if edit.Key != "edit_style" {
		return false
	}
	style, ok := edit.Value.(string)
	if !ok {
		return false
	}
	styles, ok := doc["edit_style"].(map[string]any)
	if !ok {
		return false
	}
	styles["default"] = style
	return true
}

func persistSettingsDocument(home, path string, doc map[string]any, original *fileDoc) (string, error) {
	output, err := encodeSettingsDocument(doc, original)
	if err != nil {
		return "", err
	}
	if err := persistSettings(home, path, output); err != nil {
		return "", err
	}
	return digestSettings(output), nil
}

func digestSettings(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TrustedWorkspaces(home string) ([]string, error) {
	stored := readLayer(filepath.Join(home, "settings.toml"))
	if stored.err != nil {
		return nil, stored.err
	}
	if stored.doc == nil {
		return nil, nil
	}
	return slices.Clone(stored.doc.MCPTrustedWorkspaces), nil
}

func CanonicalWorkspace(cwd string) string {
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return filepath.Clean(cwd)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(resolved)
}

func TrustWorkspace(home, cwd string) error {
	clean := CanonicalWorkspace(cwd)
	trusted, err := TrustedWorkspaces(home)
	if err != nil {
		return err
	}
	if slices.Contains(trusted, clean) {
		return nil
	}
	return WriteSettings(home, SettingEdit{Key: "mcp_trusted_workspaces", Value: append(trusted, clean)})
}

func splitSettingKey(key string) ([]string, error) {
	parts := strings.Split(key, ".")
	if slices.Contains(parts, "") {
		return nil, errors.New("settings key must contain nonempty dot-separated parts")
	}
	return parts, nil
}

func readSettingsFile(path string) ([]byte, error) {
	raw, readErr := os.ReadFile(path)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return nil, fmt.Errorf("read settings.toml: %w", readErr)
	}
	return raw, nil
}

func encodeSettingsDocument(doc map[string]any, original *fileDoc) ([]byte, error) {
	preserveEditStyleOrder(doc, original)
	var output bytes.Buffer
	if encodeErr := toml.NewEncoder(&output).EnableMarshalerInterface().Encode(doc); encodeErr != nil {
		return nil, fmt.Errorf("encode settings.toml: %w", encodeErr)
	}
	return output.Bytes(), nil
}

func persistSettings(home, path string, output []byte) error {
	if validateErr := validateSettings(home, path, output); validateErr != nil {
		return validateErr
	}
	if dirErr := auth.ProtectHomeDir(home); dirErr != nil {
		return fmt.Errorf("create config home: %w", dirErr)
	}
	if writeErr := writeSettings(path, output); writeErr != nil {
		return writeErr
	}
	return nil
}

func decodeSettingsDocument(path string, raw []byte) (*fileDoc, map[string]any, error) {
	original := layer{path: path}
	if len(raw) > 0 {
		original = decodeLayer(path, raw)
	}
	if original.err != nil {
		return nil, nil, original.err
	}
	doc := map[string]any{}
	if len(raw) > 0 {
		if err := toml.Unmarshal(raw, &doc); err != nil {
			return nil, nil, fmt.Errorf("settings.toml: %w", err)
		}
	}
	return original.doc, doc, nil
}

func preserveEditStyleOrder(doc map[string]any, original *fileDoc) {
	styles, ok := doc["edit_style"].(map[string]any)
	if !ok {
		return
	}
	var order []string
	if original != nil && original.EditStyle.Set {
		order = append(order, "default")
		for _, row := range original.EditStyle.Spec.Rows {
			order = append(order, row.Glob)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(styles)) {
		if !slices.Contains(order, key) {
			order = append(order, key)
		}
	}
	doc["edit_style"] = orderedEditStyle{values: styles, order: order}
}

type orderedEditStyle struct {
	values map[string]any
	order  []string
}

func (s orderedEditStyle) MarshalTOML() ([]byte, error) {
	var output bytes.Buffer
	for _, key := range s.order {
		value, ok := s.values[key]
		if !ok {
			continue
		}
		encoded, err := toml.Marshal(map[string]any{key: value})
		if err != nil {
			return nil, fmt.Errorf("encode edit_style.%s: %w", key, err)
		}
		output.Write(encoded)
	}
	return output.Bytes(), nil
}

func validateSettings(home, path string, raw []byte) error {
	parsed := decodeLayer(path, raw)
	if parsed.err != nil {
		return parsed.err
	}
	cfg := defaultConfigWithHome(ProductDalgona, "", "")
	cfg.Home = home
	if base := readLayer(filepath.Join(home, "config.toml")); base.err == nil && base.doc != nil {
		cfg.mergePresets(base.doc)
	}
	if err := cfg.merge(parsed); err != nil {
		return fmt.Errorf("validate settings.toml: %w", err)
	}
	if err := cfg.validate(); err != nil {
		return fmt.Errorf("validate settings.toml: %w", err)
	}
	return nil
}

func writeSettings(path string, raw []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".settings-*.tmp")
	if err != nil {
		return fmt.Errorf("create settings temporary file: %w", err)
	}
	temporary := file.Name()
	defer func() { _ = os.Remove(temporary) }()
	if _, err := file.Write(raw); err != nil {
		return errors.Join(fmt.Errorf("write settings.toml: %w", err), file.Close())
	}
	if err := file.Chmod(0o600); err != nil {
		return errors.Join(fmt.Errorf("chmod settings.toml: %w", err), file.Close())
	}
	if err := file.Sync(); err != nil {
		return errors.Join(fmt.Errorf("sync settings.toml: %w", err), file.Close())
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close settings.toml: %w", err)
	}
	if err := os.Rename(temporary, path); err != nil {
		return fmt.Errorf("replace settings.toml: %w", err)
	}
	return syncDir(filepath.Dir(path))
}

func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	directory, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	syncErr := directory.Sync()
	closeErr := directory.Close()
	if syncErr != nil {
		return fmt.Errorf("fsync %s: %w", dir, syncErr)
	}
	return closeErr
}

func setNested(values map[string]any, parts []string, value any) {
	for _, part := range parts[:len(parts)-1] {
		nested, ok := values[part].(map[string]any)
		if !ok {
			nested = map[string]any{}
			values[part] = nested
		}
		values = nested
	}
	values[parts[len(parts)-1]] = value
}

func (c *Config) SettingsPath() string { return filepath.Join(c.Home, "settings.toml") }
