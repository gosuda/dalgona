//go:build gui

package navigation

import (
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func openMenu(t *testing.T, r *guitest.Rig) {
	showThreads(t, r)
	require(t, r.Click("Menu"))
	require(t, r.Advance(0))
	button := visible(t, r, "Menu", platform.RoleButton)
	first := visible(t, r, "Model", platform.RoleMenuItem)
	if !button.Expanded || !button.Expandable || r.Access.Tree.Snapshot().Focus() != first.ID {
		t.Fatalf("opening the menu did not focus Model: expanded=%t focus=%q", button.Expanded, r.Access.Tree.Snapshot().Focus())
	}
}

func searchPalette(t *testing.T, r *guitest.Rig, query string) {
	t.Helper()
	require(t, r.Key("K", key.ModShortcut))
	require(t, r.Until("focused global palette", func() bool {
		s := r.Access.Tree.Snapshot()
		field, ok := s.Node(s.Focus())
		return ok && field.Role == platform.RoleTextField && field.Name == "Command palette"
	}))
	visible(t, r, "Command palette", platform.RoleDialog)
	if query != "" {
		require(t, r.Input(key.EditEvent{Text: query}))
	}
	field := visible(t, r, "Command palette", platform.RoleTextField)
	if field.Value != query || r.Access.Tree.Snapshot().Focus() != field.ID {
		t.Fatalf("palette wanted focused query %q, got %q with focus %q", query, field.Value, r.Access.Tree.Snapshot().Focus())
	}
}

func selectedCommand(t *testing.T, r *guitest.Rig, name string) {
	t.Helper()
	item := visible(t, r, name, platform.RoleMenuItem)
	if item.Disabled || !item.Selectable || !item.Selected {
		t.Fatalf("palette did not select %q: %+v", name, item)
	}
}

func openPalette(t *testing.T, r *guitest.Rig) {
	searchPalette(t, r, "")
	selectedCommand(t, r, "Model")
}

func movePalette(t *testing.T, r *guitest.Rig) {
	openPalette(t, r)
	require(t, r.Key(key.NameDownArrow, 0))
	selectedCommand(t, r, "Settings")
}

func commandHit(t *testing.T, r *guitest.Rig) {
	searchPalette(t, r, "endp")
	selectedCommand(t, r, "Endpoints")
}

func invokeKeywords(t *testing.T, r *guitest.Rig) {
	searchPalette(t, r, "/keywords")
	selectedCommand(t, r, "Keywords")
	require(t, r.Key(key.NameReturn, 0))
	require(t, r.Wait("Active keywords (1)"))
	keywordPanel(t, r)
}

func emptyPalette(t *testing.T, r *guitest.Rig) {
	searchPalette(t, r, "zzzxqv")
	require(t, r.Wait("No matching commands or threads"))
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleMenuItem {
			t.Fatalf("empty query result retained %q", n.Name)
		}
	}
}

func disabledCommand(t *testing.T, r *guitest.Rig) {
	require(t, r.Until("no open thread", func() bool { return r.View.Lane(guitest.EndpointID).Loaded }))
	searchPalette(t, r, "Fork at a turn")
	item := visible(t, r, "Fork at a turn", platform.RoleMenuItem)
	if !item.Disabled || item.Reason != "Open a thread first" || r.Shell.Open() != (state.ThreadKey{}) {
		t.Fatalf("fork without a thread: %+v", item)
	}
	require(t, r.Key(key.NameReturn, 0))
	if after := visible(t, r, item.Name, item.Role); after.ID != item.ID || !after.Disabled || !after.Selected {
		t.Fatalf("disabled-only palette should keep its highlighted row without opening Fork: %+v", after)
	}
}

func chooseThread(t *testing.T, r *guitest.Rig) {
	row := r.Fixture.Threads[1]
	searchPalette(t, r, "macOS")
	selectedCommand(t, r, row.Name)
	require(t, r.Key(key.NameReturn, 0))
	opened(t, r, row)
}

func slashMatches(t *testing.T, r *guitest.Rig) {
	if draft := r.View.Draft(messageKey); draft.Text != "/mo" {
		t.Fatalf("slash query changed: %q", draft.Text)
	}
	if hiddenDock(t, r) {
		if r.HasLabel("Commands") {
			t.Fatal("hidden dock exposed slash suggestions")
		}
		return
	}
	first, ok := r.Button("/model")
	second, another := r.Button("/remote")
	if !ok || !another || !first.Desc.Selected || second.Desc.Selected || first.Desc.Bounds.Min.Y >= second.Desc.Bounds.Min.Y {
		t.Fatalf("slash prefix did not outrank substring: model=%+v remote=%+v", first.Desc, second.Desc)
	}
}
