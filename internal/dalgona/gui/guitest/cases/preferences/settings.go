//go:build gui

package preferences

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"image"
	"sync/atomic"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func settingsCases() []cases.Case {
	return []cases.Case{
		{Component: 25, Route: "settings", State: "ready", Step: "shortcut", Exercise: openSettings},
		{Component: 25, Route: "settings", State: "focused", Step: "tab", Exercise: focusApproval},
		{Component: 25, Route: "settings", State: "dirty", Step: "enter", Exercise: changeApproval},
		{Component: 25, Route: "settings", State: "saving", Step: "save", Scene: guitest.Scene{Setup: func(f *guitest.Fixture) error {
			f.Handlers["config/batchWrite"] = pending
			return nil
		}}, Exercise: func(t *testing.T, r *guitest.Rig) {
			changeApproval(t, r)
			require(t, r.Click("Save"))
			require(t, r.Wait("Saving"))
			dialog(t, r, "Settings")
			save := r.Access.Find(t, "Saving", platform.RoleButton)
			if !save.Disabled || save.Bounds.Empty() {
				t.Fatal("in-flight Save did not expose disabled progress")
			}
		}},
		{Component: 25, Route: "settings", State: "conflict", Step: "reload", Scene: guitest.Scene{Setup: settingsWrite(&rpc.RPCError{Code: rpc.CodeInvalidRequest, Message: "stale version"})}, Exercise: conflict},
		{Component: 25, Route: "settings", State: "saved", Step: "refresh", Scene: guitest.Scene{Setup: settingsWrite(nil)}, Exercise: saved},
		{Component: 25, Route: "settings", State: "save-failed", Step: "retain-edit", Scene: guitest.Scene{Setup: reply("config/batchWrite", nil, &rpc.RPCError{Code: rpc.CodeInternal, Message: "configuration is read-only"})}, Exercise: failedSave},
		{Component: 25, Route: "settings", State: "read-failed", Step: "retry-offered", Scene: guitest.Scene{Panel: "settings", Label: "Unable to read the settings", Setup: reply("dalgona/settings/read", nil, errors.New("settings file unavailable"))}, Exercise: func(t *testing.T, r *guitest.Rig) {
			dialog(t, r, "Settings")
			reveal(t, r, "Try again", platform.RoleButton)
			if !r.Access.Find(t, "Save", platform.RoleButton).Disabled {
				t.Fatal("Save enabled without a settings version")
			}
		}},
	}
}

func openSettings(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Key(",", key.ModShortcut))
	require(t, r.Wait("Endpoint: Local", "Approval", "Auto"))
	dialog(t, r, "Settings")
	button(t, r, "Save")
	auto := r.Access.Find(t, "Auto", platform.RoleRadioButton)
	if auto.Checked || auto.Bounds.Empty() || auto.Bounds.Max.Y > button(t, r, "Save").Bounds.Min.Y {
		t.Fatalf("expected unselected first approval choice above Save, got %+v", auto)
	}
	if r.Size == image.Pt(320, 320) && r.Metric.PxPerSp == 2 && has(r, "Low", platform.RoleRadioButton) {
		t.Fatal("compact Settings now exposes Verbosity; review the clipped baseline")
	}
}

func focusApproval(t *testing.T, r *guitest.Rig) {
	t.Helper()
	openSettings(t, r)
	r.Access.Request(t, button(t, r, "Close"), platform.ActionFocus)
	require(t, r.Advance(0))
	require(t, r.Key(key.NameTab, 0))
	if r.Access.Tree.Snapshot().Focus() != r.Access.Find(t, "Auto", platform.RoleRadioButton).ID {
		t.Fatal("Tab did not wrap from Close to the first approval choice")
	}
}

func changeApproval(t *testing.T, r *guitest.Rig) {
	t.Helper()
	focusApproval(t, r)
	require(t, r.Key(key.NameReturn, 0))
	if !r.Access.Find(t, "Auto", platform.RoleRadioButton).Checked || r.View.Endpoints()[0].Approval != "ask" {
		t.Fatal("Enter did not leave an unsaved approval change")
	}
}

const (
	initialVersion = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	revisedVersion = "123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0"
)

func settingsWrite(conflict error) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		var written atomic.Bool
		f.Handlers["dalgona/settings/read"] = func(context.Context, jsontext.Value) (any, error) {
			version, approval, verbosity := initialVersion, "ask", "medium"
			if written.Load() {
				version = revisedVersion
				if conflict != nil {
					verbosity = "high"
				} else {
					approval = "auto"
				}
			}
			return jsontext.Value(`{"version":"` + version + `","settings":[{"key":"approval","value":"` + approval + `","options":["auto","ask"]},{"key":"verbosity","value":"` + verbosity + `","options":["low","medium","high"]}]}`), nil
		}
		f.Handlers["config/batchWrite"] = func(_ context.Context, raw jsontext.Value) (any, error) {
			if err := acceptApprovalBatch(raw, &written); err != nil {
				return nil, err
			}
			return rpc.ConfigWriteResponse{Status: "ok", Version: revisedVersion}, conflict
		}
		return nil
	}
}

func acceptApprovalBatch(raw jsontext.Value, written *atomic.Bool) error {
	var batch struct {
		ExpectedVersion string                       `json:"expectedVersion"`
		Edits           []rpc.ConfigValueWriteParams `json:"edits"`
	}
	if err := json.Unmarshal(raw, &batch); err != nil {
		return err
	}
	if batch.ExpectedVersion != initialVersion || len(batch.Edits) != 1 || batch.Edits[0].KeyPath != "approval" || batch.Edits[0].Value != "auto" || batch.Edits[0].MergeStrategy != "replace" || written.Swap(true) {
		return errors.New("expected a single versioned approval replacement")
	}
	return nil
}

func settingsSaveEnabled(r *guitest.Rig) bool {
	for i := range r.Access.Nodes {
		n := &r.Access.Nodes[i]
		if n.Role != platform.RoleButton || n.Name != "Save" || n.Disabled {
			continue
		}
		parent, ok := r.Access.Tree.Snapshot().Node(n.Parent)
		if ok && parent.Role == platform.RoleDialog && parent.Name == "Settings" {
			return true
		}
	}
	return false
}

func conflict(t *testing.T, r *guitest.Rig) {
	changeApproval(t, r)
	require(t, r.Click("Save"))
	require(t, r.Until("conflicting settings reloaded", func() bool {
		ep := r.View.Endpoints()[0]
		return ep.Approval == "ask" && ep.Verbosity == "high" &&
			r.HasLabel("Settings changed elsewhere") && settingsSaveEnabled(r)
	}))
	dialog(t, r, "Settings")
	button(t, r, "Save")
	if !reveal(t, r, "Auto", platform.RoleRadioButton).Checked {
		t.Fatal("conflict discarded the local approval choice")
	}
	wheel(t, r, -320)
	require(t, r.Wait("Settings changed elsewhere"))
}

func saved(t *testing.T, r *guitest.Rig) {
	changeApproval(t, r)
	require(t, r.Click("Save"))
	require(t, r.Until("saved approval reloaded after closing Settings", func() bool {
		return !has(r, "Settings", platform.RoleDialog) && r.View.Endpoints()[0].Approval == "auto" && r.HasLabel("Transcript")
	}))
}

func failedSave(t *testing.T, r *guitest.Rig) {
	changeApproval(t, r)
	require(t, r.Click("Save"))
	require(t, r.Until("failed settings save released the button", func() bool {
		return settingsSaveEnabled(r)
	}))
	dialog(t, r, "Settings")
	button(t, r, "Save")
	if !r.Access.Find(t, "Auto", platform.RoleRadioButton).Checked || r.View.Endpoints()[0].Approval != "ask" {
		t.Fatal("failed save discarded the edit or changed the endpoint")
	}
	scrollToText(t, r, "Could not save settings: configuration is read-only")
}
