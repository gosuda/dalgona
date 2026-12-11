package config

import (
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
)

const (
	PresetBalanced         = "Balanced"
	PresetDeep             = "Deep"
	PresetLight            = "Light"
	DefaultUsageReservePct = 10
	DefaultMemoryMaxBytes  = 65536
)

type (
	PresetRoleSpec struct {
		Model     string
		Effort    string
		Fallbacks []string
	}
	PresetSpec struct {
		Name      string
		Default   string
		Slow      string
		Smol      string
		Advisor   string
		Effort    string
		Fallbacks []string
		Roles     map[string]PresetRoleSpec
		Builtin   bool
	}
	MemoryConfig struct {
		Enabled  bool
		MaxBytes int
	}
	LSPServerSpec struct {
		Command     string
		Args        []string
		Languages   []string
		RootMarkers []string
		Env         map[string]string
	}
	LSPConfig struct {
		Enabled bool
		Servers map[string]LSPServerSpec
	}
)

type (
	presetDoc struct {
		Default   *string                  `toml:"default"`
		Slow      *string                  `toml:"slow"`
		Smol      *string                  `toml:"smol"`
		Advisor   *string                  `toml:"advisor"`
		Effort    *string                  `toml:"effort"`
		Fallbacks []string                 `toml:"fallbacks"`
		Roles     map[string]presetRoleDoc `toml:"roles"`
	}
	presetRoleDoc struct {
		Model     *string  `toml:"model"`
		Effort    *string  `toml:"effort"`
		Fallbacks []string `toml:"fallbacks"`
	}
	memoryDoc struct {
		Enabled  *bool `toml:"enabled"`
		MaxBytes *int  `toml:"max_bytes"`
	}
	lspDoc struct {
		Enabled *bool                   `toml:"enabled"`
		Servers map[string]lspServerDoc `toml:"servers"`
	}
	lspServerDoc struct {
		Command     string            `toml:"command"`
		Args        []string          `toml:"args"`
		Languages   []string          `toml:"languages"`
		RootMarkers []string          `toml:"root_markers"`
		Env         map[string]string `toml:"env"`
	}
)

var (
	presetNameRe    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,31}$`)
	lspServerNameRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	presetRoles     = []string{"default", "slow", "smol", "advisor"}
	builtinOrder    = []string{PresetBalanced, PresetDeep, PresetLight}
)

var providerRoleDefaults = map[string]model.Preset{
	"zai":         {Default: "glm-5.3", Slow: "glm-5.4", Smol: "glm-5.3-flash"},
	"xai":         {Default: "grok-4.6", Slow: "grok-4.7", Smol: "grok-4.20-0309-non-reasoning"},
	"muse-code":   {Default: "muse-spark-1.3", Slow: "muse-wonder-1.0", Smol: "muse-ember-1.0"},
	"devin":       {Default: "swe-1-6", Slow: "swe-1-6", Smol: "swe-1-6"},
	"cursor":      {Default: "claude-opus-5-5", Slow: "claude-fable-5-1", Smol: "claude-haiku-5-5"},
	"antigravity": {Default: "gemini-3.8-flash", Slow: "gemini-4-argon", Smol: "gemini-3.5-flash-lite"},
	"copilot":     {Default: "gpt-6.1-sol", Slow: "gpt-6-astra-1m", Smol: "gpt-6-luna-1m"},
	"openrouter":  {Default: "anthropic/claude-opus-5-5", Slow: "anthropic/claude-fable-5-1", Smol: "anthropic/claude-haiku-5-5"},
	"deepseek":    {Default: "deepseek-v4-pro", Slow: "deepseek-v4-pro", Smol: "deepseek-v4-flash"},
	"opencode-go": {Default: "kimi-k2.7-code", Slow: "kimi-k3.1-pro", Smol: "deepseek-v4-flash"},
	"commandcode": {Default: "claude-sonnet-5", Slow: "claude-fable-5-1", Smol: "claude-haiku-5-5"},
	"minimax":     {Default: "MiniMax-M4", Slow: "MiniMax-M4", Smol: "MiniMax-M3.1-Flash"},
	"qwen":        {Default: "qwen3.7-plus", Slow: "qwen3.8-max", Smol: "qwen3.8-flash"},
	"kimi":        {Default: "kimi-for-coding", Slow: "k3.1-pro", Smol: "k3"},
	"moonshot":    {Default: "kimi-k2.7-code", Slow: "kimi-k3.1-pro", Smol: "kimi-k3"},
}

var providerPriority = []string{
	"anthropic",
	"openai",
	"chatgpt",
	"google",
	"xai",
	"muse-code",
	"devin",
	"cursor",
	"antigravity",
	"copilot",
	"zai",
	"openrouter",
	"deepseek",
	"opencode-go",
	"commandcode",
	"minimax",
	"qwen",
	"kimi",
	"moonshot",
}

func PresetRoles() []string {
	return slices.Clone(presetRoles)
}

func ValidPresetRole(role string) bool {
	return one(role, presetRoles...)
}

func BuiltinPresets(authenticatedProviders ...string) []PresetSpec {
	ordered := orderPresetProviders(authenticatedProviders)
	primary := ordered[0]
	primarySet := roleModelsFor(primary)
	fallbacks := ordered[1:]
	return []PresetSpec{
		buildBuiltinPreset(PresetBalanced, primary, primarySet, fallbacks, presetProfile{defaultRole: "default", defaultEffort: "medium", slowRole: "slow", slowEffort: "high", smolRole: "smol", smolEffort: "low", advisorRole: "slow", advisorEffort: "medium"}),
		buildBuiltinPreset(PresetDeep, primary, primarySet, fallbacks, presetProfile{defaultRole: "slow", defaultEffort: "high", slowRole: "slow", slowEffort: "max", smolRole: "default", smolEffort: "medium", advisorRole: "slow", advisorEffort: "medium"}),
		buildBuiltinPreset(PresetLight, primary, primarySet, fallbacks, presetProfile{defaultRole: "smol", defaultEffort: "low", slowRole: "default", slowEffort: "medium", smolRole: "smol", smolEffort: "low", advisorRole: "slow", advisorEffort: "medium"}),
	}
}

type presetProfile struct {
	defaultRole   string
	defaultEffort string
	slowRole      string
	slowEffort    string
	smolRole      string
	smolEffort    string
	advisorRole   string
	advisorEffort string
}

func buildBuiltinPreset(name, primary string, primarySet model.Preset, altProviders []string, profile presetProfile) PresetSpec {
	defModel := qualifyRoleModel(primary, selectRoleModel(primarySet, profile.defaultRole))
	slowModel := qualifyRoleModel(primary, selectRoleModel(primarySet, profile.slowRole))
	smolModel := qualifyRoleModel(primary, selectRoleModel(primarySet, profile.smolRole))
	advisorModel := qualifyRoleModel(primary, selectRoleModel(primarySet, profile.advisorRole))
	defFallbacks := collectRoleFallbacks(altProviders, profile.defaultRole, defModel)
	slowFallbacks := collectRoleFallbacks(altProviders, profile.slowRole, slowModel)
	smolFallbacks := collectRoleFallbacks(altProviders, profile.smolRole, smolModel)
	advisorFallbacks := collectRoleFallbacks(altProviders, profile.advisorRole, advisorModel)
	return PresetSpec{
		Name:      name,
		Default:   defModel,
		Slow:      slowModel,
		Smol:      smolModel,
		Advisor:   advisorModel,
		Effort:    profile.defaultEffort,
		Fallbacks: defFallbacks,
		Builtin:   true,
		Roles: map[string]PresetRoleSpec{
			"default": {Model: defModel, Effort: profile.defaultEffort, Fallbacks: defFallbacks},
			"slow":    {Model: slowModel, Effort: profile.slowEffort, Fallbacks: slowFallbacks},
			"smol":    {Model: smolModel, Effort: profile.smolEffort, Fallbacks: smolFallbacks},
			"advisor": {Model: advisorModel, Effort: profile.advisorEffort, Fallbacks: advisorFallbacks},
		},
	}
}

func orderPresetProviders(authenticated []string) []string {
	if len(authenticated) == 0 {
		return []string{"anthropic", "openai", "google"}
	}
	present := make(map[string]bool, len(authenticated))
	for _, provider := range authenticated {
		if id := strings.ToLower(strings.TrimSpace(provider)); id != "" {
			present[id] = true
		}
	}
	var ordered []string
	for _, id := range providerPriority {
		if present[id] {
			ordered = append(ordered, id)
		}
	}
	if len(ordered) == 0 {
		return []string{"anthropic", "openai", "google"}
	}
	return ordered
}

func roleModelsFor(provider string) model.Preset {
	if preset, ok := model.PresetFor(provider); ok {
		return preset
	}
	if preset, ok := providerRoleDefaults[provider]; ok {
		return preset
	}
	preset, _ := model.PresetFor("anthropic")
	return preset
}

func selectRoleModel(set model.Preset, role string) string {
	switch role {
	case "slow":
		return set.Slow
	case "smol":
		return set.Smol
	default:
		return set.Default
	}
}

func qualifyRoleModel(provider, modelName string) string {
	return provider + "/" + modelName
}

func collectRoleFallbacks(providers []string, role, primaryModel string) []string {
	var out []string
	for _, provider := range providers {
		candidate := qualifyRoleModel(provider, selectRoleModel(roleModelsFor(provider), role))
		if candidate != primaryModel && !slices.Contains(out, candidate) {
			out = append(out, candidate)
		}
	}
	return out
}

func (c Config) ResolvedPresets(authenticatedProviders ...string) []PresetSpec {
	builtins := BuiltinPresets(authenticatedProviders...)
	byName := make(map[string]PresetSpec, len(builtins)+len(c.Presets))
	for _, item := range builtins {
		byName[item.Name] = item
	}
	var customNames []string
	for _, name := range slices.Sorted(maps.Keys(c.Presets)) {
		spec := normalizePresetSpec(name, c.Presets[name])
		if _, isBuiltin := byName[name]; !isBuiltin {
			customNames = append(customNames, name)
		}
		byName[name] = spec
	}
	out := make([]PresetSpec, 0, len(builtinOrder)+len(customNames))
	for _, name := range builtinOrder {
		out = append(out, byName[name])
	}
	for _, name := range customNames {
		out = append(out, byName[name])
	}
	return out
}

func (c Config) LookupPreset(name string, authenticatedProviders ...string) (PresetSpec, bool) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return PresetSpec{}, false
	}
	resolved := c.ResolvedPresets(authenticatedProviders...)
	for _, item := range resolved {
		if item.Name == trimmed {
			return item, true
		}
	}
	for _, item := range resolved {
		if strings.EqualFold(item.Name, trimmed) {
			return item, true
		}
	}
	return PresetSpec{}, false
}

func (p PresetSpec) ResolveRole(role string) (PresetRoleSpec, bool) {
	if !ValidPresetRole(role) {
		return PresetRoleSpec{}, false
	}
	if spec, ok := p.roleSpec(role); ok {
		return spec, true
	}
	if role == "advisor" {
		if slow, ok := p.roleSpec("slow"); ok {
			slow.Effort = cmp.Or(slow.Effort, "medium")
			return slow, true
		}
	}
	return PresetRoleSpec{}, false
}

func (p PresetSpec) roleSpec(role string) (PresetRoleSpec, bool) {
	if spec, ok := p.Roles[role]; ok && (spec.Model != "" || spec.Effort != "" || len(spec.Fallbacks) > 0) {
		spec.Fallbacks = slices.Clone(spec.Fallbacks)
		return spec, true
	}
	topModel := p.topRoleModel(role)
	if topModel == "" {
		return PresetRoleSpec{}, false
	}
	spec := PresetRoleSpec{Model: topModel}
	if role == "default" {
		spec.Effort = p.Effort
		spec.Fallbacks = slices.Clone(p.Fallbacks)
	}
	return spec, true
}

func (p PresetSpec) topRoleModel(role string) string {
	switch role {
	case "default":
		return p.Default
	case "slow":
		return p.Slow
	case "smol":
		return p.Smol
	case "advisor":
		return p.Advisor
	default:
		return ""
	}
}

func (c Config) ResolvePresetRole(role string, authenticatedProviders ...string) (PresetRoleSpec, bool) {
	if c.Preset == "" {
		return PresetRoleSpec{}, false
	}
	spec, ok := c.LookupPreset(c.Preset, authenticatedProviders...)
	if !ok {
		return PresetRoleSpec{}, false
	}
	return spec.ResolveRole(role)
}

func canonicalBuiltinPreset(name string) (string, bool) {
	for _, builtin := range builtinOrder {
		if strings.EqualFold(name, builtin) {
			return builtin, true
		}
	}
	return "", false
}

func normalizePresetSpec(name string, spec PresetSpec) PresetSpec {
	spec.Name = name
	roles := make(map[string]PresetRoleSpec, 4)
	for roleName, roleSpec := range spec.Roles {
		roleSpec.Fallbacks = slices.Clone(roleSpec.Fallbacks)
		roles[roleName] = roleSpec
	}
	spec.Default = syncRoleField(roles, "default", spec.Default, spec.Effort, spec.Fallbacks)
	spec.Slow = syncRoleField(roles, "slow", spec.Slow, "", nil)
	spec.Smol = syncRoleField(roles, "smol", spec.Smol, "", nil)
	spec.Advisor = syncRoleField(roles, "advisor", spec.Advisor, "", nil)
	spec.Fallbacks = slices.Clone(spec.Fallbacks)
	spec.Roles = roles
	return spec
}

func syncRoleField(roles map[string]PresetRoleSpec, key, topModel, topEffort string, topFallbacks []string) string {
	role := roles[key]
	role.Model = cmp.Or(role.Model, topModel)
	role.Effort = cmp.Or(role.Effort, topEffort)
	if len(role.Fallbacks) == 0 && len(topFallbacks) > 0 {
		role.Fallbacks = slices.Clone(topFallbacks)
	}
	if role.Model != "" || role.Effort != "" || len(role.Fallbacks) > 0 {
		roles[key] = role
	}
	return cmp.Or(topModel, role.Model)
}

func (c *Config) mergePresets(doc *fileDoc) {
	for name, entry := range doc.Presets {
		merged := mergePresetDoc(c.Presets[name], name, entry)
		c.Presets[name] = merged
	}
}

func mergePresetDoc(existing PresetSpec, name string, entry presetDoc) PresetSpec {
	spec := existing
	spec.Name = name
	set(entry.Default, &spec.Default)
	set(entry.Slow, &spec.Slow)
	set(entry.Smol, &spec.Smol)
	set(entry.Advisor, &spec.Advisor)
	set(entry.Effort, &spec.Effort)
	if entry.Fallbacks != nil {
		spec.Fallbacks = slices.Clone(entry.Fallbacks)
	}
	if spec.Roles == nil {
		spec.Roles = map[string]PresetRoleSpec{}
	}
	for roleName, roleDoc := range entry.Roles {
		spec.Roles[roleName] = mergePresetRoleDoc(spec.Roles[roleName], roleDoc)
	}
	return normalizePresetSpec(name, spec)
}

func mergePresetRoleDoc(existing PresetRoleSpec, entry presetRoleDoc) PresetRoleSpec {
	role := existing
	set(entry.Model, &role.Model)
	set(entry.Effort, &role.Effort)
	if entry.Fallbacks != nil {
		role.Fallbacks = slices.Clone(entry.Fallbacks)
	}
	return role
}

func mergeMemory(target *MemoryConfig, source memoryDoc) {
	set(source.Enabled, &target.Enabled)
	set(source.MaxBytes, &target.MaxBytes)
}

func mergeLSP(target *LSPConfig, source lspDoc) {
	set(source.Enabled, &target.Enabled)
	if target.Servers == nil {
		target.Servers = map[string]LSPServerSpec{}
	}
	for name, server := range source.Servers {
		target.Servers[name] = LSPServerSpec{
			Command:     strings.TrimSpace(server.Command),
			Args:        slices.Clone(server.Args),
			Languages:   slices.Clone(server.Languages),
			RootMarkers: slices.Clone(server.RootMarkers),
			Env:         maps.Clone(server.Env),
		}
	}
}

func (c *Config) validatePresets() []error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(c.Presets)) {
		errs = append(errs, c.validatePresetEntry(name, c.Presets[name])...)
	}
	if c.Preset != "" {
		if err := c.validateActivePreset(); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

func (c *Config) validateActivePreset() error {
	if _, ok := c.Presets[c.Preset]; ok {
		return nil
	}
	if canonical, ok := canonicalBuiltinPreset(c.Preset); ok {
		c.Preset = canonical
		return nil
	}
	for name := range c.Presets {
		if strings.EqualFold(name, c.Preset) {
			c.Preset = name
			return nil
		}
	}
	return c.valueError("preset", "preset "+c.Preset+" is not defined")
}

func (c *Config) validatePresetEntry(name string, spec PresetSpec) []error {
	table := "presets." + name
	if !presetNameRe.MatchString(name) {
		return []error{c.valueError(table, "["+table+"] name must start with a letter and use letters, digits, _ or -, 1-32 chars")}
	}
	var errs []error
	errs = append(errs, c.validatePresetModelField(table, "default", spec.Default)...)
	errs = append(errs, c.validatePresetModelField(table, "slow", spec.Slow)...)
	errs = append(errs, c.validatePresetModelField(table, "smol", spec.Smol)...)
	errs = append(errs, c.validatePresetModelField(table, "advisor", spec.Advisor)...)
	if spec.Effort != "" && !one(spec.Effort, effortAllowset...) {
		errs = append(errs, c.valueError(table+".effort", "["+table+"] effort must be one of "+strings.Join(effortAllowset, ", ")))
	}
	for _, fb := range spec.Fallbacks {
		errs = append(errs, c.validatePresetModelField(table, "fallbacks", fb)...)
	}
	errs = append(errs, c.validatePresetRoles(table, spec.Roles)...)
	return errs
}

func (c *Config) validatePresetRoles(table string, roles map[string]PresetRoleSpec) []error {
	var errs []error
	for _, roleName := range slices.Sorted(maps.Keys(roles)) {
		if !one(roleName, presetRoles...) {
			errs = append(errs, c.valueError(table+".roles."+roleName, "["+table+"] role must be one of default, slow, smol, advisor"))
			continue
		}
		role := roles[roleName]
		errs = append(errs, c.validatePresetModelField(table, "roles."+roleName+".model", role.Model)...)
		if role.Effort != "" && !one(role.Effort, effortAllowset...) {
			errs = append(errs, c.valueError(table+".roles."+roleName+".effort", "["+table+"] effort must be one of "+strings.Join(effortAllowset, ", ")))
		}
		for _, fb := range role.Fallbacks {
			errs = append(errs, c.validatePresetModelField(table, "roles."+roleName+".fallbacks", fb)...)
		}
	}
	return errs
}

func (c *Config) validatePresetModelField(table, field, value string) []error {
	if value == "" {
		return nil
	}
	provider, id, ok := strings.Cut(value, "/")
	if !ok || provider == "" || id == "" {
		return []error{c.valueError(table+"."+field, "["+table+"] "+field+" must use provider/model")}
	}
	return nil
}

func (c *Config) validateUsageReservePct() []error {
	if c.UsageReservePct < 0 || c.UsageReservePct > 100 {
		return []error{c.valueError("usage_reserve_pct", "usage_reserve_pct must be between 0 and 100")}
	}
	return nil
}

func (c *Config) validateMemory() []error {
	if c.Memory.MaxBytes < 1 {
		return []error{c.valueError("memory.max_bytes", "[memory] max_bytes must be positive")}
	}
	return nil
}

func (c *Config) validateLSP() []error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(c.LSP.Servers)) {
		server := c.LSP.Servers[name]
		key := "lsp.servers." + name
		if !lspServerNameRe.MatchString(name) {
			errs = append(errs, c.valueError(key, "["+key+"] server name must be lowercase letters, digits, _ or -, 1-32 chars"))
		}
		if strings.TrimSpace(server.Command) == "" {
			errs = append(errs, c.valueError(key+".command", "["+key+"] command must not be empty"))
		}
	}
	return errs
}
