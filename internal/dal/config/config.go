package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/gosuda/dalgona/internal/dal/auth"
	model "github.com/gosuda/dalgona/llm"
)

type Product string

const (
	ProductDal     Product = "dal"
	ProductDalgona Product = "dalgona"
)

func (p Product) Home() string {
	key, dir := "DALGONA_HOME", ".dalgona"
	if p == ProductDal {
		key, dir = "DAL_HOME", ".dal"
	}
	if value := os.Getenv(key); value != "" {
		return value
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return dir
	}
	return filepath.Join(home, dir)
}

func AnchorHome() error {
	for _, key := range []string{"DALGONA_HOME", "DAL_HOME"} {
		value := os.Getenv(key)
		if value == "" || filepath.IsAbs(value) {
			continue
		}
		wd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("config: resolve home %s: %w", key, err)
		}
		if err := os.Setenv(key, filepath.Join(wd, value)); err != nil {
			return fmt.Errorf("config: anchor home %s: %w", key, err)
		}
	}
	return nil
}

func productHome(product Product) (string, error) {
	home := product.Home()
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf("config: home %q is not absolute; resolve it at process start", home)
	}
	return home, nil
}

func newConfigWithHome(product Product, home, cwd string) Config {
	cfg := defaultConfigWithHome(product, home, cwd)
	if cfg.Cwd == "" {
		cfg.Cwd = "."
		if directory, err := os.Getwd(); err == nil {
			cfg.Cwd = directory
		}
	}
	return cfg
}

type (
	Flags struct {
		Model, Reasoning, Approval, ToolMode, Sandbox, Runner, Remote, Cwd string
		Preset, Gate                                                       string
		Worktree                                                           bool
	}
	Reasoning string
)

const (
	ReasoningDefault Reasoning = "default"
	ReasoningAuto    Reasoning = "auto"
	ReasoningLow     Reasoning = "low"
	ReasoningMedium  Reasoning = "medium"
	ReasoningHigh    Reasoning = "high"
	ReasoningXHigh   Reasoning = "xhigh"
	ReasoningMax     Reasoning = "max"
)

type Approval string

const (
	ApprovalAuto Approval = "auto"
	ApprovalYolo Approval = "yolo"
	ApprovalAsk  Approval = "ask"
)

type Verbosity string

const (
	VerbosityLow    Verbosity = "low"
	VerbosityMedium Verbosity = "medium"
	VerbosityHigh   Verbosity = "high"
)

type Theme string

const (
	ThemeAuto      Theme = "auto"
	ThemeAutoSoft  Theme = "auto-soft"
	ThemeNight     Theme = "night"
	ThemeSoftNight Theme = "soft-night"
	ThemeDay       Theme = "day"
	ThemeSoftDay   Theme = "soft-day"
)

type Icons string

const (
	IconsAuto    Icons = "auto"
	IconsUnicode Icons = "unicode"
	IconsNerd    Icons = "nerd"
	IconsASCII   Icons = "ascii"
)

type SandboxMode string

const (
	SandboxReadOnly       SandboxMode = "read-only"
	SandboxWorkspaceWrite SandboxMode = "workspace-write"
	SandboxOff            SandboxMode = "off"
)

type SandboxNetwork string

const (
	SandboxNetworkAllow SandboxNetwork = "allow"
	SandboxNetworkDeny  SandboxNetwork = "deny"
)

type SandboxUnavailablePolicy string

const (
	SandboxUnavailableAdaptive   SandboxUnavailablePolicy = "adaptive"
	SandboxUnavailableAsk        SandboxUnavailablePolicy = "ask"
	SandboxUnavailablePromptEach SandboxUnavailablePolicy = "prompt-each"
	SandboxUnavailableAllow      SandboxUnavailablePolicy = "allow"
	SandboxUnavailableFail       SandboxUnavailablePolicy = "fail"
)

type SandboxConfig struct {
	Mode          SandboxMode
	WritableRoots []string
	Network       SandboxNetwork
	OnUnavailable SandboxUnavailablePolicy
}

type ShellEnvMode string

const (
	ShellEnvSnapshot ShellEnvMode = "snapshot"
	ShellEnvInherit  ShellEnvMode = "inherit"
)

type ToolMode string

const (
	ToolModeNormal    ToolMode = "normal"
	ToolModeEvalFirst ToolMode = "eval-first"
	ToolModeEvalOnly  ToolMode = "eval-only"
)

type (
	EditStyleRow  struct{ Glob, Style string }
	EditStyleSpec struct {
		Rows    []EditStyleRow
		Default string
	}
)

func (s EditStyleSpec) EditStyle(model string) string {
	for _, row := range s.Rows {
		if globMatch(row.Glob, strings.ToLower(model)) {
			return row.Style
		}
	}
	return s.Default
}

func globMatch(pattern, value string) bool {
	patternRunes := []rune(strings.ToLower(pattern))
	valueRunes := []rune(value)
	patternIndex, valueIndex := 0, 0
	starIndex, starValueIndex := -1, 0
	for valueIndex < len(valueRunes) {
		if globCharacterMatches(patternRunes, patternIndex, valueRunes, valueIndex) {
			patternIndex++
			valueIndex++
			continue
		}
		if globStarAt(patternRunes, patternIndex) {
			starIndex = patternIndex
			starValueIndex = valueIndex
			patternIndex++
			continue
		}
		if starIndex < 0 {
			return false
		}
		patternIndex = starIndex + 1
		starValueIndex++
		valueIndex = starValueIndex
	}
	return onlyGlobStars(patternRunes[patternIndex:])
}

func globCharacterMatches(pattern []rune, patternIndex int, value []rune, valueIndex int) bool {
	return patternIndex < len(pattern) && (pattern[patternIndex] == '?' || pattern[patternIndex] == value[valueIndex])
}

func globStarAt(pattern []rune, index int) bool {
	return index < len(pattern) && pattern[index] == '*'
}

func onlyGlobStars(pattern []rune) bool {
	for _, char := range pattern {
		if char != '*' {
			return false
		}
	}
	return true
}

const (
	WireChatCompletions   = "chat-completions"
	WireOpenAIResponses   = "openai-responses"
	WireAnthropicMessages = "anthropic-messages"
)

type (
	KeywordSpec struct {
		Notice, Text string
		Hue          [2]int
		Effort       string
		Requires     []string
		Enabled      bool
	}
	RunnerSpec struct{ Service, Image, Template, URL string }
	RemoteSpec struct {
		Kind, Service, Image, Template, URL, BoxID, TokenFile            string
		MachineID, PublicKeyPin, SSHDestination, SSHPlatform, SSHInstall string
	}
	ProviderSpec struct{ Wire, BaseURL, APIKeyEnv string }
	ModelSpec    struct {
		ContextWindow int
		MaxOutput     int
		Efforts       []string
		Images        *bool
		ToolChoice    *bool
		Price         *model.Price
	}
	MCPServerSpec struct {
		Command           string
		Args              []string
		Env               map[string]string
		URL               string
		BearerTokenEnv    string
		OAuth             bool
		OAuthScopes       []string
		OAuthClientID     string
		OAuthCallbackPort int
	}
	DiscoveryConfig       struct{ Sources []string }
	ApprovalDeciderConfig struct {
		Decider   string
		Threshold float64
	}
	EditReviewConfig struct {
		Enabled  bool
		Feedback []string
	}
	EvalConfig struct {
		Uses []string
		Set  bool
	}
	SecretsConfig struct {
		Patterns []string
		Builtin  bool
	}
	DaltokiConfig struct {
		Enabled                 bool
		AppID                   int64
		PrivateKeyFile          string
		Repositories            []string
		PollIntervalSeconds     int
		WebhookSecretRef        string
		RelayURL                string
		RelayTokenRef           string
		Concurrency             int
		JobsPerDay              int
		Model                   string
		Profile                 string
		JobTokenLimit           int
		DailyTokenLimit         int
		JobCostLimitUSDMicros   int64
		DailyCostLimitUSDMicros int64
	}
	FailureReportsConfig struct {
		Enabled bool
		Auth    string
	}
	HerdrConfig struct{ SubagentPanes bool }
	WebConfig   struct{ Listen, Token, CertFile, KeyFile string }
	RolesConfig struct {
		Smol          string
		Slow          string
		Advisor       string
		SmolEffort    string
		SlowEffort    string
		AdvisorEffort string
	}
	origin struct {
		file string
		line int
	}
)

type Config struct {
	Home                                  string
	Product                               Product
	Cwd                                   string
	Model                                 string
	Preset                                string
	UsageReservePct                       int
	Gate                                  string
	Worktree                              bool
	Reasoning                             Reasoning
	Approval                              Approval
	ToolMode                              ToolMode
	Sandbox                               SandboxConfig
	ShellEnv                              ShellEnvMode
	Verbosity                             Verbosity
	Theme                                 Theme
	Icons                                 Icons
	StatusHide                            []string
	Notifications                         bool
	ReduceMotion                          bool
	TLSCAFile                             string
	EditStyle                             EditStyleSpec
	CompactionThreshold                   float64
	CompactionKeepTokens                  int
	MaxSubagentStarts                     int
	StreamStartTimeout, StreamIdleTimeout time.Duration
	Runner, Remote                        string
	Providers                             map[string]ProviderSpec
	Models                                map[string]ModelSpec
	Runners                               map[string]RunnerSpec
	Remotes                               map[string]RemoteSpec
	MCPServers                            map[string]MCPServerSpec
	Discovery                             DiscoveryConfig
	Daltoki                               DaltokiConfig
	FailureReports                        FailureReportsConfig
	ApprovalDecider                       ApprovalDeciderConfig
	EditReview                            EditReviewConfig
	Eval                                  EvalConfig
	Secrets                               SecretsConfig
	Keywords                              map[string]KeywordSpec
	Herdr                                 HerdrConfig
	Web                                   WebConfig
	Roles                                 RolesConfig
	Presets                               map[string]PresetSpec
	Memory                                MemoryConfig
	LSP                                   LSPConfig
	Advisor                               AdvisorConfig
	Advisors                              map[string]AdvisorSpec
	advisorEntries                        map[string]advisorsDoc
	priceEntries                          map[string]priceKeys
	lines                                 map[string]origin
	appliedSettingsVersion                string
	loadFlags                             Flags
}

func defaultConfigWithHome(product Product, home, cwd string) Config {
	return Config{
		Home: home, Product: product, Cwd: cwd,
		UsageReservePct: DefaultUsageReservePct,
		Reasoning:       ReasoningDefault, Approval: ApprovalAuto, ToolMode: ToolModeEvalFirst,
		Sandbox: SandboxConfig{
			Mode:          SandboxWorkspaceWrite,
			Network:       SandboxNetworkAllow,
			OnUnavailable: SandboxUnavailableAdaptive,
		},
		Runner: "local", ShellEnv: ShellEnvSnapshot,
		Verbosity: VerbosityMedium, Theme: ThemeAuto, Icons: IconsAuto, StatusHide: []string{}, Notifications: true,
		EditStyle: EditStyleSpec{Default: "anchor"}, CompactionThreshold: .8,
		MaxSubagentStarts:    32,
		CompactionKeepTokens: 20000, StreamStartTimeout: time.Minute,
		StreamIdleTimeout: 5 * time.Minute, ApprovalDecider: ApprovalDeciderConfig{Threshold: .9},
		Web: WebConfig{Listen: "127.0.0.1:7437"}, Secrets: SecretsConfig{Builtin: true}, Providers: map[string]ProviderSpec{},
		Models: map[string]ModelSpec{}, Runners: map[string]RunnerSpec{}, Remotes: map[string]RemoteSpec{},
		MCPServers: map[string]MCPServerSpec{}, Keywords: map[string]KeywordSpec{},
		Presets:        map[string]PresetSpec{},
		Memory:         MemoryConfig{Enabled: true, MaxBytes: DefaultMemoryMaxBytes},
		LSP:            LSPConfig{Enabled: false, Servers: map[string]LSPServerSpec{}},
		FailureReports: FailureReportsConfig{Auth: "app"},
		Daltoki: DaltokiConfig{
			PollIntervalSeconds: 60, Concurrency: 2, JobsPerDay: 20, Profile: "hashline-light",
			JobTokenLimit: 100000, DailyTokenLimit: 500000,
			JobCostLimitUSDMicros: 5000000, DailyCostLimitUSDMicros: 20000000,
		},
		lines: map[string]origin{}, Advisor: defaultAdvisor(), advisorEntries: map[string]advisorsDoc{}, priceEntries: map[string]priceKeys{},
	}
}

func Load(product Product, cwd string, flags Flags) (Config, error) {
	home, err := productHome(product)
	if err != nil {
		return Config{}, err
	}
	return LoadWithHome(product, home, cwd, flags)
}

func LoadWithHome(product Product, home, cwd string, flags Flags) (Config, error) {
	if home == "" {
		return Load(product, cwd, flags)
	}
	cfg := newConfigWithHome(product, home, cwd)
	if err := loadConfigLayers(&cfg, product); err != nil {
		return Config{}, err
	}
	cfg.loadFlags = flags
	cfg.applyFlags(flags)
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	cfg.resolveAdvisors()
	cfg.resolvePrices()
	return cfg, nil
}

func loadConfigLayers(cfg *Config, product Product) error {
	var settingsDoc *fileDoc
	for _, name := range []string{"config.toml", "settings.toml"} {
		layer := readLayer(filepath.Join(cfg.Home, name))
		if layer.err != nil {
			return layer.err
		}
		if layer.doc == nil {
			continue
		}
		if err := applyConfigLayer(cfg, product, layer); err != nil {
			return err
		}
		if name == "settings.toml" {
			settingsDoc = layer.doc
			cfg.appliedSettingsVersion = digestSettings(layer.raw)
		}
	}
	return filterDisabledMCPServers(cfg.Home, cfg.MCPServers, settingsMCPNames(settingsDoc))
}

func (c *Config) AppliedSettingsVersion() string {
	if c.appliedSettingsVersion == "" {
		return digestSettings(nil)
	}
	return c.appliedSettingsVersion
}

func (c *Config) ReloadSettings() (Config, error) {
	raw, err := readSettingsFile(c.SettingsPath())
	if err != nil {
		return Config{}, err
	}
	return c.settingsBase(raw)
}

func (c *Config) settingsBase(raw []byte) (Config, error) {
	version := digestSettings(raw)
	if version == c.AppliedSettingsVersion() {
		return *c, nil
	}
	fresh := newConfigWithHome(c.Product, c.Home, c.Cwd)
	for _, source := range []layer{readLayer(filepath.Join(c.Home, "config.toml")), decodeLayer(c.SettingsPath(), raw)} {
		if source.err != nil {
			return Config{}, source.err
		}
		if source.doc == nil {
			continue
		}
		if err := applyConfigLayer(&fresh, c.Product, source); err != nil {
			return Config{}, err
		}
	}
	fresh.applyFlags(c.loadFlags)
	if err := fresh.validate(); err != nil {
		return Config{}, err
	}
	next := *c
	next.Model = fresh.Model
	next.Preset = fresh.Preset
	next.UsageReservePct = fresh.UsageReservePct
	next.Reasoning = fresh.Reasoning
	next.Approval = fresh.Approval
	next.Sandbox = fresh.Sandbox
	next.ToolMode = fresh.ToolMode
	next.EditStyle = fresh.EditStyle
	next.ShellEnv = fresh.ShellEnv
	next.Verbosity = fresh.Verbosity
	next.Theme = fresh.Theme
	next.Icons = fresh.Icons
	next.StatusHide = fresh.StatusHide
	next.Notifications = fresh.Notifications
	next.ReduceMotion = fresh.ReduceMotion
	next.ApprovalDecider.Decider = fresh.ApprovalDecider.Decider
	next.EditReview.Enabled = fresh.EditReview.Enabled
	next.Memory = fresh.Memory
	next.LSP.Enabled = fresh.LSP.Enabled
	next.Roles = fresh.Roles
	next.appliedSettingsVersion = version
	return next, nil
}

func (c *Config) readSettingsForWrite(expectedVersion string) ([]byte, error) {
	raw, err := readSettingsFile(c.SettingsPath())
	if err != nil {
		return nil, err
	}
	if expectedVersion != "" && digestSettings(raw) != expectedVersion {
		return nil, fmt.Errorf("%w; expected version %s", ErrSettingsChanged, expectedVersion)
	}
	return raw, nil
}

func (c *Config) CommitSettings(expectedVersion string, checkModel func(string) error, edits ...SettingEdit) (string, error) {
	unlock, err := auth.LockHome(c.Home)
	if err != nil {
		return "", fmt.Errorf("lock settings write: %w", err)
	}
	defer func() { _ = unlock() }()
	raw, err := c.readSettingsForWrite(expectedVersion)
	if err != nil {
		return "", err
	}
	base, err := c.settingsBase(raw)
	if err != nil {
		return "", err
	}
	next, err := base.With(edits...)
	if err != nil {
		return "", err
	}
	if checkModel != nil {
		if err = checkModel(next.Model); err != nil {
			return "", err
		}
	}
	version, err := writeSettingsEdits(c.Home, raw, edits)
	if err != nil {
		return "", err
	}
	next.appliedSettingsVersion = version
	*c = next
	return version, nil
}

func writeSettingsEdits(home string, raw []byte, edits []SettingEdit) (string, error) {
	path := filepath.Join(home, "settings.toml")
	original, doc, err := decodeSettingsDocument(path, raw)
	if err != nil {
		return "", err
	}
	if err = applySettingEdits(doc, edits); err != nil {
		return "", err
	}
	return persistSettingsDocument(home, path, doc, original)
}

func applyConfigLayer(cfg *Config, product Product, l layer) error {
	if err := validateProductLayer(product, l); err != nil {
		return err
	}
	if err := validateTrustedWorkspaces(l); err != nil {
		return err
	}
	return cfg.merge(l)
}

func validateTrustedWorkspaces(l layer) error {
	if slices.Contains(l.doc.MCPTrustedWorkspaces, "") {
		return fmt.Errorf("%s: mcp_trusted_workspaces entry must be a nonempty path", filepath.Base(l.path))
	}
	return nil
}

type layer struct {
	path string
	doc  *fileDoc
	err  error
	raw  []byte
}

func readLayer(path string) layer {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return layer{path: path}
	}
	if err != nil {
		return layer{path: path, err: fmt.Errorf("config: %s: %w", path, err)}
	}
	return decodeLayer(path, raw)
}

func decodeLayer(path string, raw []byte) layer {
	doc, err := decodeTOMLDocument(path, raw)
	if err != nil {
		return layer{path: path, err: err}
	}
	return layer{path: path, doc: doc, raw: raw}
}

func formatDecode(path string, err error) error {
	strict, ok := errors.AsType[*toml.StrictMissingError](err)
	if ok && len(strict.Errors) > 0 {
		decodeError := &strict.Errors[0]
		line, _ := decodeError.Position()
		return fmt.Errorf("%s:%d: unknown key %q", filepath.Base(path), line, strings.Join(decodeError.Key(), "."))
	}
	return fmt.Errorf("%s: %w", filepath.Base(path), err)
}
