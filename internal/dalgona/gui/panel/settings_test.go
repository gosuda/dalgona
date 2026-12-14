//go:build gui

package panel

import (
	"encoding/json/v2"
	"slices"
	"strings"
	"testing"

	"gioui.org/io/semantic"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	originalRevision = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	latestRevision   = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
)

type settingRow struct {
	Key     string `json:"key"`
	Value   any    `json:"value"`
	Options []any  `json:"options"`
}

func sampleSettings(theme string) map[string]any {
	return map[string]any{"version": originalRevision, "settings": []settingRow{
		{Key: "approval", Value: "auto", Options: []any{"auto", "yolo", "ask"}},
		{Key: "verbosity", Value: "medium", Options: []any{"low", "medium", "high"}},
		{Key: "theme", Value: theme, Options: []any{"auto", "auto-soft", "night", "soft-night", "day", "soft-day"}},
		{Key: "icons", Value: "auto", Options: []any{"auto", "unicode", "nerd"}},
		{Key: "statusHide", Value: []string{"cost"}, Options: []any{"effort", "approval", "sandbox", "folder", "queue", "cost", "context", "mark", "model"}},
		{Key: "editReview", Value: false, Options: []any{true, false}},
	}}
}

func fullSettings(dalgona bool) map[string]any {
	rows := []settingRow{
		{Key: "approval", Value: "auto", Options: []any{"auto", "yolo", "ask"}},
		{Key: "sandbox.mode", Value: "workspace-write", Options: []any{"read-only", "workspace-write", "off"}},
		{Key: "sandbox.writable_roots", Value: []string{}, Options: nil},
		{Key: "sandbox.network", Value: "deny", Options: []any{"allow", "deny"}},
		{Key: "sandbox.on_unavailable", Value: "adaptive", Options: []any{"adaptive", "ask", "prompt-each", "allow", "fail"}},
		{Key: "tool_mode", Value: "eval-first", Options: []any{"normal", "eval-first", "eval-only"}},
		{Key: "edit_style", Value: "anchor", Options: []any{"anchor", "magic", "hashline"}},
		{Key: "shell_env", Value: "snapshot", Options: []any{"snapshot", "inherit"}},
		{Key: "usage_reserve_pct", Value: 10, Options: []any{0, 5, 10, 15, 20, 25, 30, 50}},
		{Key: "verbosity", Value: "medium", Options: []any{"low", "medium", "high"}},
		{Key: "theme", Value: "auto", Options: []any{"auto", "auto-soft", "night", "soft-night", "day", "soft-day"}},
		{Key: "icons", Value: "auto", Options: []any{"auto", "unicode", "nerd"}},
		{Key: "statusHide", Value: []string{"cost"}, Options: []any{"effort", "approval", "sandbox", "folder", "queue", "cost", "context", "mark", "model"}},
	}
	if dalgona {
		rows = append(rows,
			settingRow{Key: "editReview", Value: false, Options: []any{true, false}},
			settingRow{Key: "memory.enabled", Value: true, Options: []any{true, false}},
		)
	}
	rows = append(rows,
		settingRow{Key: "lsp.enabled", Value: false, Options: []any{true, false}},
		settingRow{Key: "notifications", Value: true, Options: []any{true, false}},
	)
	return map[string]any{"version": originalRevision, "settings": rows}
}

func settingsPanelWith(t *testing.T, theme string) *harness {
	t.Helper()
	return settingsPanelWithPayload(t, sampleSettings(theme))
}

func settingsPanelWithPayload(t *testing.T, payload any) *harness {
	t.Helper()
	h := newHarness(t)
	h.open(shell.Route{Panel: "settings"})
	if got := h.methods(); !slices.Equal(got, []string{"dalgona/settings/read"}) {
		t.Fatalf("opening Settings sent %q, want only dalgona/settings/read", got)
	}
	h.answer(h.call("dalgona/settings/read"), payload)
	return h
}

type fakeSettingsWidget struct {
	label string
}

func (w fakeSettingsWidget) Layout(gtx layout.Context, env shell.Env) layout.Dimensions {
	return chrome.DrawText(gtx, env.Shaper, noteText(env.Theme.Palette()), w.label)
}

func TestSettingsSaveSendsOnlyChangedPaths(t *testing.T) {
	h := settingsPanelWith(t, "auto")
	h.choose("Night")
	h.clickNode(semantic.CheckBox, "Queue")
	h.clickNode(semantic.CheckBox, "Review edits")
	h.click("Save")
	call := h.call("config/batchWrite")
	edits := params[batchWrite](t, call).Edits
	var paths []string
	for _, e := range edits {
		paths = append(paths, e.KeyPath)
	}
	if !slices.Equal(paths, []string{"theme", "statusHide", "editReview"}) || !call.Operation {
		t.Fatalf("saved paths %q, want theme, statusHide, editReview", paths)
	}
	h.answer(call, map[string]any{"status": "ok"})
	if refresh := submitted[state.RefreshEndpoint](h.intents); len(refresh) != 1 || refresh[0].Endpoint != call.Endpoint || h.closed != 1 {
		t.Fatalf("success refreshed %v and closed %d", refresh, h.closed)
	}
}

func TestUnknownSettingValueNamesTheFieldAndBlocksSaving(t *testing.T) {
	h := settingsPanelWith(t, "neon")
	h.click("Save")
	h.want("Choose a theme.")
	if slices.Contains(h.methods(), "config/batchWrite") {
		t.Fatal("an unknown theme was saved")
	}
}

func TestSettingsExplainApprovalAndEditReviewAndHideModel(t *testing.T) {
	h := settingsPanelWith(t, "auto")
	h.reject("Open threads keep their existing approval and sandbox.")
	h.choose("Ask")
	h.want("Open threads keep their existing approval and sandbox.")
	if n, ok := h.node(semantic.CheckBox, "Review edits"); !ok || n.Desc.Description != "Sends each edit's masked diff to the decider model." {
		t.Fatalf("edit review lacks its recipient: %+v", n.Desc)
	}
	if _, ok := h.node(semantic.CheckBox, "model"); ok {
		t.Fatal("model is offered as a hidden status item")
	}
}

func TestSettingsFailureKeepsValuesAndLinksOpenTheirPanels(t *testing.T) {
	h := settingsPanelWith(t, "auto")
	h.choose("Day")
	h.click("Save")
	h.fail(h.call("config/batchWrite"), "disk full")
	h.want("Could not save settings: disk full")
	if n, ok := h.node(semantic.RadioButton, "Day"); !ok || !n.Desc.Selected {
		t.Fatal("failure lost the chosen theme")
	}
	for _, link := range []struct{ label, panel string }{{"Endpoints", "remote"}, {"MCP servers", "mcp"}, {"Failure reporting", "failures"}} {
		h.click(link.label)
		if last := h.opened[len(h.opened)-1]; last.Panel != link.panel {
			t.Fatalf("%s opened %q", link.label, last.Panel)
		}
	}
}

func TestSettingsDalgonaRowsAndOrder(t *testing.T) {
	h := settingsPanelWithPayload(t, fullSettings(true))
	wantOrder := []string{
		"Approval", "Sandbox mode", "Additional writable roots", "Sandbox network", "When sandbox is unavailable",
		"Tool mode", "Edit style", "Shell environment",
		"Usage reserve (%)", "Verbosity", "Theme", "Icons", "Hidden status items",
		"Features", "Review edits", "Memory", "LSP diagnostics", "Notifications",
		"More settings",
	}
	labels := h.labels()
	prev := -1
	for _, label := range wantOrder {
		offset := slices.Index(labels[prev+1:], label)
		if offset < 0 {
			t.Fatalf("%q must appear after index %d in %q", label, prev, labels)
		}
		prev += 1 + offset
	}

	h.reject("Open threads keep their existing approval and sandbox.")
	h.choose("Off")
	h.want("Open threads keep their existing approval and sandbox.")
	h.choose("Normal")
	h.choose("Hashline")
	h.choose("Inherit")
	h.choose("Nerd")
	h.clickNode(semantic.CheckBox, "Memory")
	h.clickNode(semantic.CheckBox, "LSP diagnostics")
	h.clickNode(semantic.CheckBox, "Notifications")
	h.click("Save")

	edits := params[batchWrite](t, h.call("config/batchWrite")).Edits
	want := []settingEdit{
		replaceEdit("sandbox.mode", "off"),
		replaceEdit("tool_mode", "normal"),
		replaceEdit("edit_style", "hashline"),
		replaceEdit("shell_env", "inherit"),
		replaceEdit("icons", "nerd"),
		replaceEdit("memory.enabled", false),
		replaceEdit("lsp.enabled", true),
		replaceEdit("notifications", false),
	}
	if !slices.EqualFunc(edits, want, func(a, b settingEdit) bool {
		return a.KeyPath == b.KeyPath && a.MergeStrategy == b.MergeStrategy && a.Value == b.Value
	}) {
		t.Fatalf("edits = %#v, want %#v", edits, want)
	}
}

func TestSettingsDalRowsOmitDalgonaOnly(t *testing.T) {
	h := settingsPanelWithPayload(t, fullSettings(false))
	h.want(
		"Approval", "Sandbox mode", "Additional writable roots", "Sandbox network", "When sandbox is unavailable",
		"Tool mode", "Edit style", "Shell environment",
		"Usage reserve (%)", "Verbosity", "Theme", "Icons", "Hidden status items",
		"Features", "LSP diagnostics", "Notifications",
	)
	h.reject("Review edits", "Memory")
}

func rejectSettingsWrite(h *harness, fault *rpc.RPCError) {
	h.t.Helper()
	c := h.call("config/batchWrite")
	h.take()
	h.calls[c.ID] = state.CallView{ID: c.ID, Endpoint: c.Endpoint, Generation: 1, State: state.CallFailed, Err: fault}
	h.settle()
}

func TestSettingsRejectionKeepsDraftAndVersion(t *testing.T) {
	payload := sampleSettings("auto")
	h := settingsPanelWithPayload(t, payload)
	h.choose("Night")
	h.clickNode(semantic.CheckBox, "Review edits")
	h.click("Save")
	rejectSettingsWrite(h, &rpc.RPCError{Code: rpc.CodeInvalidParams, Message: "unsupported theme"})
	h.want("Could not save settings: unsupported theme")
	if got := h.methods(); len(got) != 0 || h.closed != 0 {
		t.Fatalf("invalid parameters triggered %q and closed the panel %d times", got, h.closed)
	}
	h.choose("Day")
	h.click("Save")
	retry := params[batchWrite](t, h.call("config/batchWrite"))
	want := []settingEdit{replaceEdit("theme", "day"), replaceEdit("editReview", true)}
	if retry.ExpectedVersion != originalRevision || !slices.Equal(retry.Edits, want) {
		t.Fatalf("retry = %#v, want original version and %#v", retry, want)
	}
}

func TestSettingsConflictRebasesLocalChangesBeforeExplicitRetry(t *testing.T) {
	rows := []settingRow{
		{Key: "theme", Value: "auto", Options: []any{"auto", "night", "day"}},
		{Key: "usage_reserve_pct", Value: 10, Options: []any{10, 15, 20}},
		{Key: "notifications", Value: true, Options: []any{true, false}},
		{Key: "sandbox.writable_roots", Value: []string{"/old"}},
	}
	h := settingsPanelWithPayload(t, map[string]any{"version": originalRevision, "settings": rows})
	h.choose("Night")
	h.choose("15")
	h.clickNode(semantic.CheckBox, "Notifications")
	h.click("Save")
	if got := rawParams(t, h.call("config/batchWrite"))["expectedVersion"]; got != originalRevision {
		t.Fatalf("initial save expectedVersion = %v", got)
	}
	rejectSettingsWrite(h, &rpc.RPCError{Code: rpc.CodeInvalidRequest, Message: "settings changed"})
	if got := h.methods(); !slices.Equal(got, []string{"dalgona/settings/read"}) {
		t.Fatalf("conflict triggered %q, want one reload", got)
	}
	h.fail(h.call("dalgona/settings/read"), "offline")
	h.click("Try again")
	rows[0].Value = "day"
	rows[1].Value = 20
	rows[2].Value = false
	rows[3].Value = []string{"/external"}
	h.answer(h.call("dalgona/settings/read"), map[string]any{"version": latestRevision, "settings": rows})
	h.want("Settings changed elsewhere")
	checkSettingsRebase(t, h)
}

func checkSettingsRebase(t *testing.T, h *harness) {
	t.Helper()
	if slices.Contains(h.methods(), "config/batchWrite") || h.closed != 0 {
		t.Fatal("conflict closed the panel or retried without confirmation")
	}
	if n, _ := h.node(semantic.RadioButton, "15"); !n.Desc.Selected {
		t.Fatal("conflict lost the local reserve")
	}
	if got := h.panels.settings.roots.text(); got != "/external" {
		t.Fatalf("conflict did not refresh untouched writable roots: %q", got)
	}
	h.click("Save")
	retry := params[batchWrite](t, h.call("config/batchWrite"))
	want := []settingEdit{replaceEdit("theme", "night"), replaceEdit("usage_reserve_pct", float64(15))}
	if retry.ExpectedVersion != latestRevision || !slices.Equal(retry.Edits, want) {
		t.Fatalf("retry = %#v, want latest version and only %#v", retry, want)
	}
}

func TestSettingsOffListReserveDoesNotBlockUnrelatedEdits(t *testing.T) {
	h := settingsPanelWithPayload(t, map[string]any{"version": originalRevision, "settings": []settingRow{
		{Key: "usage_reserve_pct", Value: 37, Options: []any{0, 10}},
		{Key: "notifications", Value: true, Options: []any{true, false}},
	}})
	h.clickNode(semantic.CheckBox, "Notifications")
	h.click("Save")
	edits := params[batchWrite](t, h.call("config/batchWrite")).Edits
	want := []settingEdit{replaceEdit("notifications", false)}
	if !slices.Equal(edits, want) {
		t.Fatalf("edits = %#v, want %#v", edits, want)
	}
}

func TestSettingsMalformedReservePctCanBeRepairedToZero(t *testing.T) {
	payload := map[string]any{"version": originalRevision, "settings": []settingRow{
		{Key: "usage_reserve_pct", Value: "bad", Options: []any{0, 5, 10}},
	}}
	h := settingsPanelWithPayload(t, payload)
	h.click("Save")
	h.want("Choose a usage reserve.")
	if slices.Contains(h.methods(), "config/batchWrite") {
		t.Fatal("malformed server usage_reserve_pct triggered batchWrite")
	}

	h.choose("0")
	h.click("Save")
	call := h.call("config/batchWrite")
	raw, err := json.Marshal(call.Params)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"keyPath":"usage_reserve_pct","value":0,`) {
		t.Fatalf("encoded batchWrite = %s, want integer value 0", raw)
	}
}

func TestSettingsC08NotificationsWidgetIsFinalRow(t *testing.T) {
	h := newHarness(t)
	h.panels.settings.notifications = fakeSettingsWidget{label: "Desktop notifications are on"}
	h.open(shell.Route{Panel: "settings"})
	h.answer(h.call("dalgona/settings/read"), fullSettings(true))
	labels := h.labels()
	notifIdx := slices.Index(labels, "Notifications")
	linksIdx := slices.Index(labels, "Failure reporting")
	c08Idx := slices.Index(labels, "Desktop notifications are on")
	if notifIdx < 0 || linksIdx < 0 || c08Idx < 0 || c08Idx <= linksIdx || linksIdx <= notifIdx {
		t.Fatalf("order mismatch (notif=%d, links=%d, c08=%d) in %q", notifIdx, linksIdx, c08Idx, labels)
	}
}

func TestSettingsFourKeySandboxSettings(t *testing.T) {
	h := settingsPanelWithPayload(t, fullSettings(true))
	h.want("Sandbox mode", "Read-only", "Workspace write", "Sandbox network", "When sandbox is unavailable", "Adaptive", "Additional writable roots")
	h.choose("Read-only")
	h.choose("Allow")
	h.choose("Fail")
	h.typeInto(&h.panels.settings.roots, "/tmp/extra, /var/cache")
	h.click("Save")
	call := h.call("config/batchWrite")
	edits := params[batchWrite](t, call).Edits
	got := map[string]any{}
	for _, e := range edits {
		got[e.KeyPath] = e.Value
	}
	if got["sandbox.mode"] != "read-only" || got["sandbox.network"] != "allow" || got["sandbox.on_unavailable"] != "fail" {
		t.Fatalf("saved sandbox enums = %+v", got)
	}
	roots, _ := got["sandbox.writable_roots"].([]any)
	if len(roots) != 2 || roots[0] != "/tmp/extra" || roots[1] != "/var/cache" {
		t.Fatalf("saved sandbox.writable_roots = %#v", got["sandbox.writable_roots"])
	}
}

func TestSettingsRejectInvalidRevisionBeforeSave(t *testing.T) {
	for _, version := range []string{"", strings.Repeat("a", 63), strings.Repeat("0", 65), strings.Repeat("A", 64), strings.Repeat("g", 64)} {
		payload := sampleSettings("auto")
		if version == "" {
			delete(payload, "version")
		} else {
			payload["version"] = version
		}
		h := settingsPanelWithPayload(t, payload)
		if h.panels.settings.loaded {
			t.Errorf("enabled settings for revision %q", version)
			continue
		}
		h.want("Incompatible settings response", "Try again")
	}
}
