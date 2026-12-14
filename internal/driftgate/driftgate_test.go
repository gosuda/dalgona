package driftgate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		mod, readErr := os.ReadFile(filepath.Join(dir, "go.mod"))
		if readErr == nil && strings.HasPrefix(string(mod), "module github.com/gosuda/dalgona") {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no go.mod for github.com/gosuda/dalgona above %s", dir)
		}
		dir = parent
	}
}

func writeFixture(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func findingSymbols(findings []Finding) []string {
	out := make([]string, len(findings))
	for i, f := range findings {
		out[i] = f.Symbol
	}
	return out
}

func TestCheckCIToolchain(t *testing.T) {
	t.Run("matching pins pass", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			ciWorkflowRel:   "jobs:\n  web:\n    steps:\n      - with:\n          node-version: \"26.15.0\"\n",
			webToolchainRel: "|Package|Pin|\n|---|---|\n|Node.js (`.github/workflows/ci.yml`)|26.15.0|\n",
		})
		if got := CheckCIToolchain(root); len(got) != 0 {
			t.Fatalf("got findings %v, want none", got)
		}
	})
	t.Run("mismatched node version fails", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			ciWorkflowRel:   "jobs:\n  web:\n    steps:\n      - with:\n          node-version: \"24.0.0\"\n",
			webToolchainRel: "|Package|Pin|\n|---|---|\n|Node.js (`.github/workflows/ci.yml`)|26.15.0|\n",
		})
		got := CheckCIToolchain(root)
		if len(got) != 1 || got[0].Want != "26.15.0" || got[0].Got != "24.0.0" || got[0].Line != 5 {
			t.Fatalf("got %+v, want single mismatch on line 5", got)
		}
	})
	t.Run("missing workflow fails closed", func(t *testing.T) {
		root := t.TempDir()
		if got := CheckCIToolchain(root); len(got) != 1 || got[0].Symbol != "file" {
			t.Fatalf("got %+v, want fail-closed file finding", got)
		}
	})
}

func TestCheckConfigBijection(t *testing.T) {
	baseGo := `package config
type fileDoc struct {
	Approval *string ` + "`toml:\"approval\"`" + `
	Daltoki  daltokiDoc ` + "`toml:\"daltoki\"`" + `
}
type daltokiDoc struct {
	Enabled *bool ` + "`toml:\"enabled\"`" + `
	AppID   *int64 ` + "`toml:\"app_id\"`" + `
}
`
	t.Run("matching keys pass", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			"internal/dal/config/merge.go": baseGo,
			configSpecRel:                  "# Configuration\n\n```toml\napproval = \"auto\"\n\n[daltoki]\nenabled = true\n```\n\nThe `[daltoki]` table configures Daltoki.\n\n| Key | Default |\n|---|---|\n| `app_id` | `0` |\n",
		})
		if got := CheckConfigBijection(root); len(got) != 0 {
			t.Fatalf("got findings %v, want none", got)
		}
	})
	t.Run("undocumented key fails", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			"internal/dal/config/merge.go": baseGo,
			configSpecRel:                  "# Configuration\n\n```toml\n[daltoki]\nphantom_knob = true\n```\n",
		})
		got := CheckConfigBijection(root)
		if len(got) != 1 || got[0].Symbol != "daltoki.phantom_knob" {
			t.Fatalf("got %+v, want daltoki.phantom_knob finding", got)
		}
	})
	t.Run("negated invalid key line is ignored", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			"internal/dal/config/merge.go": baseGo,
			configSpecRel:                  "# Configuration\n\n`approval_cfg` and `[approval]` are not valid configuration keys.\n\n```toml\napproval = \"auto\"\n```\n",
		})
		if got := CheckConfigBijection(root); len(got) != 0 {
			t.Fatalf("got findings %v, want none", got)
		}
	})
}

func TestCheckConfigBijectionEmbeddedStructs(t *testing.T) {
	mergeGo := `package config
type sharedBase struct {
	Model *string ` + "`toml:\"model\"`" + `
}
type fileDocBase struct {
	sharedBase
	Approval *string    ` + "`toml:\"approval\"`" + `
	Daltoki  daltokiDoc ` + "`toml:\"daltoki\"`" + `
}
type fileDoc struct {
	fileDocBase
	Providers            map[string]providerDoc
	DeclarativeProviders []declarativeProviderDoc
}
type daltokiDoc struct {
	Enabled *bool ` + "`toml:\"enabled\"`" + `
}
type providerDoc struct {
	Wire      string ` + "`toml:\"wire\"`" + `
	BaseURL   string ` + "`toml:\"base_url\"`" + `
	APIKeyEnv string ` + "`toml:\"api_key_env\"`" + `
}
type declarativeProviderDoc struct {
	ID        string ` + "`toml:\"id\"`" + `
	Wire      string ` + "`toml:\"wire\"`" + `
	BaseURL   string ` + "`toml:\"base_url\"`" + `
	APIKeyEnv string ` + "`toml:\"api_key_env\"`" + `
}
type cycleA struct {
	cycleB
}
type cycleB struct {
	cycleA
}
`
	declGo := `package config
type tableFileDoc struct {
	fileDocBase
	Providers map[string]providerDoc ` + "`toml:\"providers\"`" + `
}
type arrayFileDoc struct {
	fileDocBase
	Providers []declarativeProviderDoc ` + "`toml:\"providers\"`" + `
}
`
	t.Run("inherited base and dual provider docs pass", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			"internal/dal/config/merge.go":                 mergeGo,
			"internal/dal/config/providers_declarative.go": declGo,
			configSpecRel: "# Configuration\n\n```toml\nmodel = \"openai/gpt-5\"\napproval = \"auto\"\n\n[daltoki]\nenabled = true\n\n[providers.custom]\nwire = \"chat-completions\"\nbase_url = \"https://api.example.test/v1\"\napi_key_env = \"CUSTOM_KEY\"\n\n[[providers]]\nid = \"local\"\nwire = \"openai-responses\"\nbase_url = \"https://local.example.test/v1\"\n```\n",
		})
		assertNoFindings(t, CheckConfigBijection(root))
	})
	t.Run("unknown top-level and provider keys fail closed", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			"internal/dal/config/merge.go":                 mergeGo,
			"internal/dal/config/providers_declarative.go": declGo,
			configSpecRel: "# Configuration\n\n```toml\nphantom_top = true\n\n[[providers]]\nid = \"local\"\nphantom_field = \"bad\"\n```\n",
		})
		assertExactSymbols(t, CheckConfigBijection(root), []string{"phantom_top", "providers.phantom_field"})
	})
}

func TestCheckProviderBijection(t *testing.T) {
	baseAuth := `package auth
func APIKeyProviders() []string { return []string{"openai", "openrouter"} }
func OAuthProviders() []string { return []string{"anthropic", "chatgpt"} }
`
	t.Run("all providers covered pass", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			authProvidersRel: baseAuth,
			providersSpecRel: "# Providers\nOpenAI, Anthropic, ChatGPT, and openrouter-api.ts.\n",
			oauthSpecRel:     "# OAuth\nThe `anthropic` and `chatgpt` entries.\n",
		})
		if got := CheckProviderBijection(root); len(got) != 0 {
			t.Fatalf("got findings %v, want none", got)
		}
	})
	t.Run("missing provider and oauth coverage fails", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			authProvidersRel: baseAuth,
			providersSpecRel: "# Providers\nOpenAI and Anthropic only.\n",
			oauthSpecRel:     "# OAuth\nAnthropic only.\n",
		})
		got := CheckProviderBijection(root)
		want := []string{"chatgpt", "chatgpt", "openrouter"}
		gotSyms := findingSymbols(got)
		slices.Sort(gotSyms)
		if !slices.Equal(gotSyms, want) {
			t.Fatalf("got symbols %v (%v), want %v", gotSyms, got, want)
		}
	})
}

func TestCheckCommandParity(t *testing.T) {
	root := t.TempDir()
	fixture := map[string]string{
		tuiSpec:                   "| `/preset [name]` | Choose a preset |\n| `/exit` | Quit |\n",
		webSpec:                   "| `/preset` | preset | Switch a model preset |\n| `/exit` | none | Disconnect |\n",
		webPalette:                `const threadRequiredPanels = new Set(["clear", "compact", "copy"]);`,
		tuiDirRel + "/confirm.go": "package tui\nconst confirmClear = \"clear\"\n",
		tuiSlashRel: `package tui
var busyThreadCommands = map[string]bool{confirmClear: true, "new": true, "compact": true, "run": true}
var commands = []command{
	{name: "machines"}, {name: "rename"}, {name: "new"}, {name: confirmClear}, {name: "compact"},
	{name: "copy"}, {name: "mcp"}, {name: "exit"}, {name: "preset", args: "[name]"},
	{name: "run", args: "<target> [prompt]"},
}`,
		gioShellDirRel + "/routes.go": "package shell\nconst newRoute = \"new\"\n",
		gioCommandsRel: `package shell
var Commands = [...]Command{
	{Name: newRoute, Label:"New"}, {Name: "compact", Needs: NeedsThread | NeedsIdle},
	{Name: "clear", Needs: NeedsThread | NeedsIdle}, {Name: "copy"}, {Name: "mcp"},
	{Name: "exit"}, {Name: "preset"}, {Name: "run", Needs: NeedsThread | NeedsIdle},
	{Name: "remote"}, {Name: "runner"}, {Name: "changes"}, {Name: "files"},
	{Name: "terminal"}, {Name: "doctor"}, {Name: "failures"},
}`,
		webCommandsRel: `export const slashCommands = [
	{name: "new", panel: "new"}, {name: "clear", panel: "clear"}, {name: "compact", panel: "compact"},
	{name: "copy", panel: "copy"}, {name: "mcp", panel: "mcp"}, {name: "run", panel: "agents"},
	{name: "exit", panel: null, summary: "Disconnect"},
	{name: "preset", panel: "preset", summary: "Switch a model preset"},
];
export const panelsRefusedWhileRunning = {new: true, clear: true, compact: true};`,
	}
	writeFixture(t, root, fixture)
	assertNoFindings(t, CheckCommandParity(root))
	for _, tc := range []struct{ fault, file, before, after, symbol string }{
		{"missing new", webCommandsRel, `name: "new"`, `name: "other"`, "/new"},
		{"missing copy", webCommandsRel, `name: "copy"`, `name: "other"`, "/copy"},
		{"missing mcp", webCommandsRel, `name: "mcp"`, `name: "other"`, "/mcp"},
		{"missing clear", webCommandsRel, `name: "clear"`, `name: "other"`, "/clear"},
		{"missing exit", tuiSlashRel, `name: "exit"`, `name: "other"`, "/exit"},
		{"obsolete exemption", tuiSlashRel, `name: "machines"`, `name: "other"`, "/machines"},
		{"wrong preset summary", webCommandsRel, `Switch a model preset`, `Delete a model preset`, "/preset"},
		{"wrong preset panel", webCommandsRel, `panel: "preset"`, `panel: "model"`, "/preset"},
		{"exit opens panel", webCommandsRel, `panel: null`, `panel: "model"`, "/exit"},
		{"optional recipe target", tuiSlashRel, `<target> [prompt]`, `[target] [prompt]`, "/run"},
		{"required preset", tuiSlashRel, `args: "[name]"`, `args: "<name>"`, "/preset"},
		{"busy clear accepted", tuiSlashRel, `confirmClear: true, "new"`, `confirmClear: false, "new"`, "/clear"},
		{"busy web clear accepted", webCommandsRel, `clear: true`, `clear: false`, "/clear"},
		{"web compact without thread", webPalette, `"compact", `, ``, "/compact"},
		{"missing thread", gioCommandsRel, `Needs: NeedsThread | NeedsIdle`, `Needs: NeedsIdle`, "/compact"},
		{"busy compact accepted", gioCommandsRel, `Needs: NeedsThread | NeedsIdle`, `Needs: NeedsThread`, "/compact"},
		{"busy native new refused", gioCommandsRel, `Name: newRoute,`, `Name: newRoute, Needs: NeedsIdle,`, "/new"},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			text := fixture[tc.file]
			if !strings.Contains(text, tc.before) {
				t.Fatalf("mutation target absent: %s", tc.before)
			}
			t.Cleanup(func() { writeFixture(t, root, map[string]string{tc.file: text}) })
			writeFixture(t, root, map[string]string{tc.file: strings.Replace(text, tc.before, tc.after, 1)})
			got := CheckCommandParity(root)
			if !slices.Contains(findingSymbols(got), tc.symbol) {
				t.Fatalf("gate missed %s: %+v", tc.fault, got)
			}
		})
	}
}

func TestCheckStarlarkPluginSurface(t *testing.T) {
	pluginSrc := `package orchestrate
const (
	EventSessionStart = "session_start"
	EventToolCall     = "tool_call"
	EventTurnEnd      = "turn_end"
)
type Plugins struct{}
func (p *Plugins) WithHookTimeout() *Plugins { return p }
func (p *Plugins) Tools() {}
func (p *Plugins) Commands() {}
func (p *Plugins) RunCommand() {}
func (p *Plugins) Emit(ev string) {}
func (p *Plugins) ToolCall() { _ = EventToolCall }
`
	wiredHost := `package orchestrate
func wire(p *Plugins) {
	p.Tools()
	p.Commands()
	p.RunCommand()
	p.ToolCall()
	p.Emit(EventSessionStart)
	p.Emit(EventTurnEnd)
}
`
	unwiredHost := `package orchestrate
func wire(p *Plugins) {
	p.Tools()
	p.ToolCall()
	p.Emit(EventTurnEnd)
}
`
	externalRouter := `package main
import "github.com/gosuda/dalgona/internal/dalgona/orchestrate"
func route(p *orchestrate.Plugins) {
	p.Commands()
	p.RunCommand()
	p.Emit(orchestrate.EventSessionStart)
}
`
	t.Run("all hooks and commands wired in same package pass", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			pluginFileRel: pluginSrc,
			scripthostRel: wiredHost,
		})
		if got := CheckStarlarkPluginSurface(root); len(got) != 0 {
			t.Fatalf("got findings %v, want none", got)
		}
	})
	t.Run("external consumer importing orchestrate satisfies selectors", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			pluginFileRel:      pluginSrc,
			scripthostRel:      unwiredHost,
			"cmd/dalgona/r.go": externalRouter,
		})
		if got := CheckStarlarkPluginSurface(root); len(got) != 0 {
			t.Fatalf("got findings %v, want none", got)
		}
	})
	t.Run("unwired exports fail closed", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, map[string]string{
			pluginFileRel: pluginSrc,
			scripthostRel: unwiredHost,
		})
		got := CheckStarlarkPluginSurface(root)
		want := []string{"Commands", "EventSessionStart", "RunCommand"}
		if !slices.Equal(findingSymbols(got), want) {
			t.Fatalf("got %v, want %v", findingSymbols(got), want)
		}
	})
}

func TestCheckDesignTokenBijection(t *testing.T) {
	root := repoRoot(t)
	tmp := t.TempDir()
	files := []string{designDocRel, tuiThemeRel, webPaletteRel, webScaleRel, gioThemeRel, gioScaleRel}
	snapshot := map[string]string{}
	for _, rel := range files {
		text, err := readRepoFile(root, rel)
		if err != nil {
			t.Fatal(err)
		}
		snapshot[rel] = text
	}
	writeFixture(t, tmp, snapshot)
	if got := CheckDesignTokenBijection(tmp); len(got) != 0 {
		t.Fatalf("clean copy got findings %v, want none", got)
	}
	mutated := strings.Replace(snapshot[webPaletteRel], `"#DA702C"`, `"#FF00FF"`, 1)
	mutatedScale := strings.Replace(snapshot[gioScaleRel], `Space4 Dp = 16`, `Space4 Dp = 18`, 1)
	mutatedTUI := strings.Replace(snapshot[tuiThemeRel], `roleAccentText: 0xDA702C`, `roleAccentText: 0x123456`, 1)
	writeFixture(t, tmp, map[string]string{
		webPaletteRel: mutated,
		gioScaleRel:   mutatedScale,
		tuiThemeRel:   mutatedTUI,
	})
	got := CheckDesignTokenBijection(tmp)
	if len(got) != 3 {
		t.Fatalf("got %d findings (%v), want 3 drifted tokens across tui, web, and gio", len(got), got)
	}
}

func assertNoFindings(t *testing.T, got []Finding) {
	t.Helper()
	for _, f := range got {
		t.Error(f.String())
	}
}

func assertExactSymbols(t *testing.T, got []Finding, want []string) {
	t.Helper()
	if !slices.Equal(findingSymbols(got), want) {
		t.Fatalf("got symbols %v (%v), want %v", findingSymbols(got), got, want)
	}
}

func assertSortedEqual(t *testing.T, label string, got, raw []string) {
	t.Helper()
	want := slices.Clone(raw)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("parsed %s %v != live %v", label, got, want)
	}
}

func TestRepoDriftGateChecks(t *testing.T) {
	root := repoRoot(t)
	t.Run("ci toolchain", func(t *testing.T) {
		assertNoFindings(t, CheckCIToolchain(root))
	})
	t.Run("config bijection", func(t *testing.T) {
		assertNoFindings(t, CheckConfigBijection(root))
	})
	t.Run("provider bijection", func(t *testing.T) {
		assertNoFindings(t, CheckProviderBijection(root))
		sets, findings := parseAuthProviders(root)
		assertNoFindings(t, findings)
		assertSortedEqual(t, "providers", sets.all, auth.Providers())
		assertSortedEqual(t, "oauth", sets.oauth, auth.OAuthProviders())
	})
	t.Run("command parity", func(t *testing.T) {
		assertNoFindings(t, CheckCommandParity(root))
	})
	t.Run("starlark plugin surface", func(t *testing.T) {
		assertNoFindings(t, CheckStarlarkPluginSurface(root))
	})
	t.Run("design token bijection", func(t *testing.T) {
		assertNoFindings(t, CheckDesignTokenBijection(root))
	})
	t.Run("check all aggregates deterministically", func(t *testing.T) {
		assertNoFindings(t, CheckAll(root))
	})
}
