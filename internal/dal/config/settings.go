package config

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/decide"
)

type SettingSpec struct {
	Key         string
	Default     any
	Options     []any
	DalgonaOnly bool
}

func (s SettingSpec) Available(product Product) bool {
	return !s.DalgonaOnly || product != ProductDal
}

type SettingValue any

type SettingEdit struct {
	Key   string
	Value SettingValue
}

var statusItems = []string{"effort", "approval", "sandbox", "folder", "queue", "cost", "context", "mark"}

var (
	reasoningOptions          = []string{"default", "auto", "low", "medium", "high", "xhigh", "max"}
	roleEffortOptions         = append([]string{""}, reasoningOptions...)
	sandboxModeOptions        = []string{string(SandboxReadOnly), string(SandboxWorkspaceWrite), string(SandboxOff)}
	sandboxNetworkOptions     = []string{string(SandboxNetworkAllow), string(SandboxNetworkDeny)}
	sandboxUnavailableOptions = []string{
		string(SandboxUnavailableAdaptive),
		string(SandboxUnavailableAsk),
		string(SandboxUnavailablePromptEach),
		string(SandboxUnavailableAllow),
		string(SandboxUnavailableFail),
	}
)

var InteractiveSettings = []SettingSpec{
	{Key: "approval", Default: "auto", Options: anys("auto", "yolo", "ask")},
	{Key: "sandbox.mode", Default: string(SandboxWorkspaceWrite), Options: anys(sandboxModeOptions...)},
	{Key: "sandbox.writable_roots", Default: []string{}, Options: []any{}},
	{Key: "sandbox.network", Default: string(SandboxNetworkAllow), Options: anys(sandboxNetworkOptions...)},
	{Key: "sandbox.on_unavailable", Default: string(SandboxUnavailableAdaptive), Options: anys(sandboxUnavailableOptions...)},
	{Key: "tool_mode", Default: "eval-first", Options: anys("normal", "eval-first", "eval-only")},
	{Key: "edit_style", Default: "anchor", Options: anys("anchor", "magic", "hashline")},
	{Key: "shell_env", Default: "snapshot", Options: anys("snapshot", "inherit")},
	{Key: "usage_reserve_pct", Default: DefaultUsageReservePct, Options: anys(0, 5, 10, 15, 20, 25, 30, 50)},
	{Key: "verbosity", Default: "medium", Options: anys("low", "medium", "high")},
	{Key: "theme", Default: "auto", Options: anys("auto", "auto-soft", "night", "soft-night", "day", "soft-day")},
	{Key: "icons", Default: string(IconsAuto), Options: anys(string(IconsAuto), string(IconsUnicode), string(IconsNerd), string(IconsASCII))},
	{Key: "status_hide", Default: []string{}, Options: anys(statusItems...)},
	{Key: "edit_review.enabled", Default: false, Options: anys(true, false), DalgonaOnly: true},
	{Key: "memory.enabled", Default: true, Options: anys(true, false), DalgonaOnly: true},
	{Key: "lsp.enabled", Default: false, Options: anys(true, false), DalgonaOnly: true},
	{Key: "notifications", Default: true, Options: anys(true, false)},
	{Key: "reduce_motion", Default: false, Options: anys(true, false)},
}

func LookupInteractiveSetting(key string) (SettingSpec, bool) {
	for _, spec := range InteractiveSettings {
		if spec.Key == key {
			return spec, true
		}
	}
	return SettingSpec{}, false
}

func anys[T any](values ...T) []any {
	out := make([]any, 0, len(values))
	for _, value := range values {
		out = append(out, value)
	}
	return out
}

func optionsOf(key string) []string {
	for _, spec := range InteractiveSettings {
		if spec.Key != key {
			continue
		}
		out := make([]string, 0, len(spec.Options))
		for _, option := range spec.Options {
			out = append(out, fmt.Sprint(option))
		}
		return out
	}
	return nil
}

func validateStatusHide(ids []string) error {
	for _, id := range ids {
		if id == "model" {
			return errors.New("status_hide: model cannot be hidden")
		}
		if !slices.Contains(statusItems, id) {
			return fmt.Errorf("status_hide: unsupported item %s", id)
		}
	}
	return nil
}

type settingSetter func(c *Config, value any) error

var settingSetters = map[string]settingSetter{
	"approval_decider.decider": deciderSetting,

	"model":                  textSetting("model", nil, func(c *Config, v string) { c.Model = v }),
	"preset":                 textSetting("preset", nil, func(c *Config, v string) { c.Preset = v }),
	"usage_reserve_pct":      reservePctSetting,
	"reasoning":              textSetting("reasoning", reasoningOptions, func(c *Config, v string) { c.Reasoning = Reasoning(v) }),
	"approval":               textSetting("approval", optionsOf("approval"), func(c *Config, v string) { c.Approval = Approval(v) }),
	"sandbox.mode":           textSetting("sandbox.mode", sandboxModeOptions, func(c *Config, v string) { c.Sandbox.Mode = SandboxMode(v) }),
	"sandbox.writable_roots": sandboxWritableRootsSetting,
	"sandbox.network":        textSetting("sandbox.network", sandboxNetworkOptions, func(c *Config, v string) { c.Sandbox.Network = SandboxNetwork(v) }),
	"sandbox.on_unavailable": textSetting("sandbox.on_unavailable", sandboxUnavailableOptions, func(c *Config, v string) { c.Sandbox.OnUnavailable = SandboxUnavailablePolicy(v) }),
	"tool_mode":              textSetting("tool_mode", optionsOf("tool_mode"), func(c *Config, v string) { c.ToolMode = ToolMode(v) }),
	"edit_style":             textSetting("edit_style", optionsOf("edit_style"), func(c *Config, v string) { c.EditStyle.Default = v }),
	"shell_env":              textSetting("shell_env", optionsOf("shell_env"), func(c *Config, v string) { c.ShellEnv = ShellEnvMode(v) }),
	"verbosity":              textSetting("verbosity", optionsOf("verbosity"), func(c *Config, v string) { c.Verbosity = Verbosity(v) }),
	"theme":                  textSetting("theme", optionsOf("theme"), func(c *Config, v string) { c.Theme = Theme(v) }),
	"icons":                  textSetting("icons", optionsOf("icons"), func(c *Config, v string) { c.Icons = Icons(v) }),
	"status_hide":            statusHideSetting,
	"edit_review.enabled":    flagSetting("edit_review.enabled", func(c *Config, v bool) { c.EditReview.Enabled = v }),
	"memory.enabled":         flagSetting("memory.enabled", func(c *Config, v bool) { c.Memory.Enabled = v }),
	"lsp.enabled":            flagSetting("lsp.enabled", func(c *Config, v bool) { c.LSP.Enabled = v }),
	"notifications":          flagSetting("notifications", func(c *Config, v bool) { c.Notifications = v }),
	"reduce_motion":          flagSetting("reduce_motion", func(c *Config, v bool) { c.ReduceMotion = v }),
	"roles.slow":             textSetting("roles.slow", nil, func(c *Config, v string) { c.Roles.Slow = v }),
	"roles.smol":             textSetting("roles.smol", nil, func(c *Config, v string) { c.Roles.Smol = v }),
	"roles.advisor":          textSetting("roles.advisor", nil, func(c *Config, v string) { c.Roles.Advisor = v }),
	"roles.slow_effort":      textSetting("roles.slow_effort", roleEffortOptions, func(c *Config, v string) { c.Roles.SlowEffort = v }),
	"roles.smol_effort":      textSetting("roles.smol_effort", roleEffortOptions, func(c *Config, v string) { c.Roles.SmolEffort = v }),
	"roles.advisor_effort":   textSetting("roles.advisor_effort", roleEffortOptions, func(c *Config, v string) { c.Roles.AdvisorEffort = v }),
}

var sandboxWritableRootsSetting settingSetter = func(c *Config, value any) error {
	roots, ok := value.([]string)
	if !ok {
		return errors.New("sandbox.writable_roots must be a list of strings")
	}
	c.Sandbox.WritableRoots = slices.Clone(roots)
	return nil
}

var statusHideSetting settingSetter = func(c *Config, value any) error {
	ids, ok := value.([]string)
	if !ok {
		return errors.New("status_hide must be a list of strings")
	}
	if err := validateStatusHide(ids); err != nil {
		return err
	}
	c.StatusHide = slices.Clone(ids)
	return nil
}

var reservePctSetting settingSetter = func(c *Config, value any) error {
	pct, ok := value.(int)
	if !ok {
		return errors.New("usage_reserve_pct must be an integer")
	}
	if pct < 0 || pct > 100 {
		return errors.New("usage_reserve_pct must be between 0 and 100")
	}
	c.UsageReservePct = pct
	return nil
}

func deciderSetting(c *Config, value any) error {
	text, ok := value.(string)
	if !ok {
		return errors.New("approval_decider.decider must be a string")
	}
	if text != "" {
		if _, err := decide.Parse(text); err != nil {
			return err
		}
	}
	c.ApprovalDecider.Decider = text
	return nil
}

func textSetting(key string, options []string, set func(*Config, string)) settingSetter {
	return func(c *Config, value any) error {
		text, ok := value.(string)
		if !ok {
			return fmt.Errorf("%s must be a string", key)
		}
		if options != nil && !slices.Contains(options, text) {
			return fmt.Errorf("%s must be one of %s", key, strings.Join(options, ", "))
		}
		set(c, text)
		return nil
	}
}

func flagSetting(key string, set func(*Config, bool)) settingSetter {
	return func(c *Config, value any) error {
		flag, ok := value.(bool)
		if !ok {
			return fmt.Errorf("%s must be a boolean", key)
		}
		set(c, flag)
		return nil
	}
}

func legacySettingError(key string) error {
	if key == "sandbox" {
		return errors.New("top-level key \"sandbox\" was removed; use sandbox.mode")
	}
	if key == "sandbox_writable_roots" {
		return errors.New("top-level key \"sandbox_writable_roots\" was removed; use sandbox.writable_roots")
	}
	return nil
}

func (c Config) With(edits ...SettingEdit) (Config, error) {
	next := c
	for _, edit := range edits {
		if err := legacySettingError(edit.Key); err != nil {
			return Config{}, err
		}
		root, _, _ := strings.Cut(edit.Key, ".")
		if c.rejectDalgonaSetting(edit.Key, root) {
			return Config{}, fmt.Errorf("%s is a dalgona setting", root)
		}
		setter, ok := settingSetters[edit.Key]
		if !ok {
			return Config{}, fmt.Errorf("unsupported setting %s", edit.Key)
		}
		if err := setter(&next, edit.Value); err != nil {
			return Config{}, err
		}
	}
	return next, nil
}

func nonNilStrings(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	return slices.Clone(values)
}

func (c Config) rejectDalgonaSetting(key, root string) bool {
	if c.Product != ProductDal {
		return false
	}
	if dalgonaOnlyKeys[root] {
		return true
	}
	spec, ok := LookupInteractiveSetting(key)
	return ok && !spec.Available(c.Product)
}

var settingGetters = map[string]func(Config) any{
	"model":                  func(c Config) any { return c.Model },
	"preset":                 func(c Config) any { return c.Preset },
	"usage_reserve_pct":      func(c Config) any { return c.UsageReservePct },
	"reasoning":              func(c Config) any { return string(c.Reasoning) },
	"approval":               func(c Config) any { return string(c.Approval) },
	"sandbox.mode":           func(c Config) any { return string(cmp.Or(c.Sandbox.Mode, SandboxWorkspaceWrite)) },
	"sandbox.writable_roots": func(c Config) any { return nonNilStrings(c.Sandbox.WritableRoots) },
	"sandbox.network":        func(c Config) any { return string(cmp.Or(c.Sandbox.Network, SandboxNetworkAllow)) },
	"sandbox.on_unavailable": func(c Config) any { return string(cmp.Or(c.Sandbox.OnUnavailable, SandboxUnavailableAdaptive)) },
	"tool_mode":              func(c Config) any { return string(c.ToolMode) },
	"edit_style":             func(c Config) any { return c.EditStyle.Default },
	"shell_env":              func(c Config) any { return string(c.ShellEnv) },
	"verbosity":              func(c Config) any { return string(c.Verbosity) },
	"theme":                  func(c Config) any { return string(c.Theme) },
	"icons":                  func(c Config) any { return string(c.Icons) },
	"status_hide":            func(c Config) any { return nonNilStrings(c.StatusHide) },
	"edit_review.enabled":    func(c Config) any { return c.EditReview.Enabled },
	"memory.enabled":         func(c Config) any { return c.Memory.Enabled },
	"lsp.enabled":            func(c Config) any { return c.LSP.Enabled },
	"notifications":          func(c Config) any { return c.Notifications },
	"reduce_motion":          func(c Config) any { return c.ReduceMotion },

	"approval_decider.decider": func(c Config) any { return c.ApprovalDecider.Decider },

	"roles.slow":           func(c Config) any { return c.Roles.Slow },
	"roles.smol":           func(c Config) any { return c.Roles.Smol },
	"roles.advisor":        func(c Config) any { return c.Roles.Advisor },
	"roles.slow_effort":    func(c Config) any { return c.Roles.SlowEffort },
	"roles.smol_effort":    func(c Config) any { return c.Roles.SmolEffort },
	"roles.advisor_effort": func(c Config) any { return c.Roles.AdvisorEffort },
}

func (c Config) Setting(key string) any {
	get, ok := settingGetters[key]
	if !ok {
		return nil
	}
	return get(c)
}
