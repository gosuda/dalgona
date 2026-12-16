//go:build gui

package documents

import (
	"image"
	"slices"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

const (
	firstDiff  = `[{"path":"layout.go","kind":{"type":"update"},"diff":"@@ -14 +14 @@\n-narrow\n+wide\n","additions":1,"deletions":1}]`
	secondDiff = `[{"path":"tokens.go","kind":{"type":"update"},"diff":"@@ -21 +21 @@\n-cold\n+warm\n","additions":1,"deletions":1}]`
)

func changes() []cases.Case {
	inline := guitest.Scene{Setup: patches(firstDiff)}
	drawer := guitest.Scene{Panel: "changes", Label: "Changes", Setup: patches(secondDiff, firstDiff)}
	empty := message("No edits were needed.")
	empty.Panel, empty.Label = "changes", "Changes"
	return []cases.Case{
		{Component: 18, Route: "changes", State: "inline", Step: "unified", Scene: inline, Exercise: inlineDiff},
		{Component: 18, Route: "changes", State: "drawer", Step: "unified", Scene: drawer, Exercise: unified},
		{Component: 18, Route: "changes", State: "drawer", Step: "split-next-file", Scene: drawer, Exercise: split},
		{Component: 18, Route: "changes", State: "drawer", Step: "filtered-empty", Scene: drawer, Exercise: filtered},
		{Component: 18, Route: "changes", State: "empty", Step: "open-drawer", Scene: empty, Exercise: func(t *testing.T, r *guitest.Rig) {
			drawerReady(t, r, "No changed files in this thread yet.")
			if _, ok := r.Button("Quote"); ok {
				t.Fatal("empty changes drawer offered a diff quote")
			}
		}},
	}
}

func patches(changes ...string) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		f.Turns = f.Turns[:len(changes)]
		for i, patch := range changes {
			id := f.Turns[i].TurnID
			file, err := f.Item("file-"+id, rpc.KindFileChange, map[string]any{"status": rpc.StatusCompleted}, guitest.Field{Name: "changes", Data: patch, JSON: true})
			if err != nil {
				return err
			}
			f.Turns[i] = turn(id, file)
		}
		return nil
	}
}

func inlineDiff(t *testing.T, r *guitest.Rig) {
	restore := roomForControls(t, r)
	require(t, r.Wait("layout.go", "1 file · +1 −1", "Details"))
	if r.Access.Find(t, "Details", platform.RoleButton).Expanded || r.HasLabel("-narrow") || r.HasLabel("+wide") {
		t.Fatal("file change exposed the diff before Details")
	}
	require(t, r.Click("Details"))
	require(t, r.Wait("@@ -14 +14 @@", "-narrow", "+wide", "Old line 14", "New line 14"))
	restore()
	checkDiffHeader(t, r)
	roles := map[string]string{"-narrow": "removed line", "+wide": "added line"}
	for _, n := range r.Nodes {
		if role, ok := roles[n.Desc.Label]; ok && n.Desc.Description == role {
			delete(roles, n.Desc.Label)
		}
	}
	if len(roles) != 0 || r.Shell.DrawerOpen() {
		t.Fatalf("missing inline diff distinctions %v, drawer open: %t", roles, r.Shell.DrawerOpen())
	}
}

func checkDiffHeader(t *testing.T, r *guitest.Rig) {
	t.Helper()
	const header = "diff layout.go · Changed · +1 −1\n"
	want := []string{header, "@@ -14 +14 @@\n", "-narrow\n", "+wide"}
	rows := make([]string, 0, len(want))
	var headerBounds image.Rectangle
	for _, n := range r.Access.Nodes {
		if n.Role != platform.RoleCode {
			continue
		}
		if n.Value == header {
			headerBounds = n.Bounds
		}
		rows = append(rows, n.Value)
	}
	if !slices.Equal(rows, want) {
		t.Fatalf("accessible unified diff = %q, want %q", rows, want)
	}
	if r.Size.X == 320 && r.Metric.PxPerSp == 2 && !headerBounds.Empty() {
		t.Fatalf("expected clipped diff header at minimum size, got %v", headerBounds)
	}
	if r.Size.X >= 900 {
		require(t, r.Wait("Collapse file"))
	}
}

func drawerReady(t *testing.T, r *guitest.Rig, labels ...string) {
	t.Helper()
	require(t, r.Wait(labels...))
	if r.Shell.DrawerTab() != "changes" {
		t.Fatalf("expected changes drawer, got %q", r.Shell.DrawerTab())
	}
}

func unified(t *testing.T, r *guitest.Rig) {
	t.Helper()
	drawerReady(t, r, "1/2", "Filter changed files", "Unified", "Split")
	first := r.Access.Find(t, "layout.go", platform.RoleButton)
	second := r.Access.Find(t, "tokens.go", platform.RoleButton)
	if !first.Selected || second.Selected || first.Description != "Changed +1 −1" {
		t.Fatalf("wrong initial file or counts: %+v, %+v", first, second)
	}
}

func split(t *testing.T, r *guitest.Rig) {
	restore := roomForControls(t, r)
	unified(t, r)
	require(t, r.Click("Next"))
	require(t, r.Wait("2/2", "cold", "warm"))
	require(t, r.Click("Split"))
	drawerReady(t, r, "cold", "warm")
	var left, right image.Rectangle
	for _, n := range r.Nodes {
		switch n.Desc.Label {
		case "cold":
			left = n.Desc.Bounds
		case "warm":
			right = n.Desc.Bounds
		}
	}
	restore()
	if !r.Access.Find(t, "tokens.go", platform.RoleButton).Selected || left.Empty() || right.Empty() || left.Min.Y != right.Min.Y || left.Max.X > right.Min.X {
		t.Fatalf("expected removed and added lines side by side for tokens.go: %v, %v", left, right)
	}
}

func filtered(t *testing.T, r *guitest.Rig) {
	restore := roomForControls(t, r)
	unified(t, r)
	filter := r.Access.Find(t, "Filter changed files", platform.RoleTextField)
	r.Access.Request(t, filter, platform.ActionFocus)
	require(t, r.Until("focused file filter", func() bool { return r.Access.Tree.Snapshot().Focus() == filter.ID }))
	require(t, r.Input(key.EditEvent{Text: "missing.go"}))
	drawerReady(t, r, "Clear the filter", "0/0")
	restore()
	if r.Access.Find(t, "Filter changed files", platform.RoleTextField).Value != "missing.go" {
		t.Fatal("changes filter did not retain the unmatched filename")
	}
}
