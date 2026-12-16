//go:build gui

package assistant

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func undoCases() []cases.Case {
	const (
		restore = "Restore files"
		ready   = "Turn turn-1 · 2 files ready to restore"
		fault   = "Snapshot not readable"
	)
	preview := func(result any) exchange {
		return call(rpc.MethodUndoFiles, rpc.UndoFilesParams{ThreadID: guitest.ThreadID, DryRun: true}, result)
	}
	unreadable := preview(&rpc.RPCError{Code: rpc.CodeInternal, Message: fault})
	files := rpc.UndoFilesResult{TurnID: "turn-1", Files: []rpc.UndoFileEntry{
		{Path: "chrome/surface.go", RestoredSHA: "b0c531dc68da7601"},
		{Path: "shell/window.go", RestoredSHA: "2b8824427ec4aef3"},
	}}
	out := []cases.Case{
		undo.screen("loading", "preview", "Checking restorable files", script(preview(pending{})), func(t *testing.T, r *guitest.Rig) {
			button(t, r, restore, disabled)
		}),
		undo.screen("empty", "preview", "No restorable file snapshots", script(preview(rpc.UndoFilesResult{TurnID: "turn-1"})), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("No restorable file snapshots"))
			button(t, r, restore, disabled)
		}),
		undo.screen("failed", "preview", "Undo preview failed", script(unreadable), func(t *testing.T, r *guitest.Rig) {
			panelError(t, r, fault)
			button(t, r, restore, disabled)
			button(t, r, "Try again", enabled)
		}),
		undo.screen("confirmation", "retry-preview", ready, script(unreadable, preview(files)), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Try again"))
			must(t, r.Click("Try again"))
			must(t, r.Wait(ready, "chrome/surface.go · b0c531dc68da", "shell/window.go · 2b8824427ec4"))
			button(t, r, restore, enabled)
		}),
	}
	for _, tc := range []struct {
		state, detail string
		result        any
	}{
		{"restoring", "Restoring", pending{}},
		{"failed", "Could not restore files: Workspace changed", &rpc.RPCError{Code: rpc.CodeInternal, Message: "Workspace changed"}},
		{"restored", "Turn turn-1 · Restored 2 files", files},
	} {
		apply := call(rpc.MethodUndoFiles, rpc.UndoFilesParams{ThreadID: guitest.ThreadID}, tc.result)
		out = append(out, undo.screen(tc.state, "confirm", tc.detail, script(preview(files), apply), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait(ready))
			button(t, r, restore, enabled)
			must(t, r.Click(restore))
			must(t, r.Wait(tc.detail))
			switch tc.state {
			case "restoring":
				button(t, r, "Restoring", disabled)
			case "failed":
				button(t, r, restore, enabled)
				must(t, r.Wait(ready))
			case "restored":
				button(t, r, restore, disabled)
				must(t, r.Until("restored history", func() bool {
					tv, ok := r.View.Thread(r.Shell.Open())
					return ok && tv.Live && tv.HistoryComplete && tv.Cut >= 2
				}))
			}
		}))
	}
	return out
}

func handoffCases() []cases.Case {
	const (
		goal   = "Finish the palette audit"
		field  = "Next thread goal (optional)"
		create = "Create handoff thread"
		brief  = "The chrome changes are ready. Check the remaining palettes."
	)
	failure := &rpc.RPCError{Code: rpc.CodeInternal, Message: "Unable to prepare brief"}
	out := []cases.Case{
		handoff.screen("empty", "open", field, nil, func(t *testing.T, r *guitest.Rig) {
			checkHandoffDraft(t, r, field, "")
			button(t, r, create, enabled)
		}),
		handoff.screen("unsaved", "edit-goal", field, nil, func(t *testing.T, r *guitest.Rig) {
			edit(t, r, field, goal)
			button(t, r, create, enabled)
		}),
	}
	for _, tc := range []struct {
		state, detail string
		result        any
	}{
		{"creating", "Creating", pending{}},
		{"failed", "Unable to prepare brief", failure},
		{"created", "New thread: desktop-follow-up", rpc.HandoffResult{NewThreadID: "desktop-follow-up", Brief: brief}},
	} {
		start := call(rpc.MethodHandoff, rpc.HandoffParams{ThreadID: guitest.ThreadID, Goal: goal}, tc.result)
		prepare := script(start)
		if tc.state == "created" {
			prepare = script(call(rpc.MethodHandoff, rpc.HandoffParams{ThreadID: guitest.ThreadID, Goal: goal}, failure), start)
		}
		out = append(out, handoff.screen(tc.state, "submit", tc.detail, prepare, func(t *testing.T, r *guitest.Rig) {
			edit(t, r, field, goal)
			must(t, r.Click(create))
			if tc.state == "created" {
				panelError(t, r, "Unable to prepare brief")
				must(t, r.Click(create))
			}
			must(t, r.Wait(tc.detail))
			switch tc.state {
			case "creating":
				button(t, r, "Creating", disabled)
			case "failed":
				button(t, r, create, enabled)
				checkHandoffDraft(t, r, field, goal)
			case "created":
				must(t, r.Wait(brief))
				if !panelBounds(r, "Unable to prepare brief").Empty() {
					t.Fatal("retry kept the failed handoff status")
				}
				button(t, r, "Open new thread", enabled)
				button(t, r, "Copy brief", enabled)
			}
		}))
	}
	return out
}

func checkHandoffDraft(t *testing.T, r *guitest.Rig, field, want string) {
	t.Helper()
	if got := r.Access.Find(t, field, platform.RoleTextField).Value; got != want || r.HasLabel("Open new thread") {
		t.Fatalf("uncreated handoff: goal = %q, want %q and no destination", got, want)
	}
}

func copyCases() []cases.Case {
	const (
		reply   = "Palette audit complete."
		patch   = "@@ -1 +1 @@\n-false\n+true\n"
		missing = "No file change diff is loaded"
	)
	out := []cases.Case{
		copyOut.screen("ready", "open", "Copy latest reply", nil, func(t *testing.T, r *guitest.Rig) {
			for _, name := range []string{"Copy latest reply", "Copy latest diff", "Copy Markdown", "Copy JSON"} {
				button(t, r, name, enabled)
			}
		}),
		copyOut.screen("empty", "latest-diff", missing, func(f *guitest.Fixture) error {
			f.Turns = nil
			return nil
		}, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Click("Copy latest diff"))
			panelError(t, r, missing)
			if _, _, ok := r.Router.WriteClipboard(); ok {
				t.Fatal("empty diff queued a clipboard write")
			}
		}),
		copyOut.screen("loaded", "latest-reply", "Copied latest reply", func(f *guitest.Fixture) error {
			item, err := f.Item("reply", rpc.KindAgent, nil, guitest.Field{Name: "text", Data: reply})
			if err != nil {
				return err
			}
			f.Turns[0].Items, f.Turns[0].NextItemIndex = []rpc.ItemHeader{item}, 1
			return nil
		}, func(t *testing.T, r *guitest.Rig) {
			item := state.ItemKey{Turn: "turn-1", Item: "reply"}
			id := r.Fixture.Turns[0].Items[0].Contents[0].ContentID
			r.Owner.Submit(state.ReadContent{Thread: r.Shell.Open(), Item: item, ContentID: id})
			must(t, r.Until("latest assistant text loaded", func() bool {
				tv, _ := r.View.Thread(r.Shell.Open())
				page, ok := tv.Content(state.ContentKey{Item: item, ContentID: id})
				return ok && string(page.Data) == reply
			}))
			must(t, r.Click("Copy latest reply"))
			queuedText(t, r, reply)
		}),
		copyOut.screen("loaded", "latest-diff", "Copied latest diff", nil, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Fixture.Notify("item/fileChange/patchUpdated", map[string]any{
				"threadId": guitest.ThreadID, "turnId": "turn-1", "itemId": "item-f1",
				"changes": []rpc.FileChange{{Path: "palette.go", Kind: "update", Diff: patch, Additions: 1, Deletions: 1}},
			}))
			must(t, r.Until("live file patch", func() bool {
				tv, _ := r.View.Thread(r.Shell.Open())
				return tv.Applied == 3
			}))
			must(t, r.Click("Copy latest diff"))
			queuedText(t, r, patch)
		}),
	}
	return append(out, exportCases()...)
}

func exportCases() []cases.Case {
	const export = "# Palette audit\n"

	var out []cases.Case
	for _, tc := range []struct {
		state, format, action, detail string
		result                        any
	}{
		{"exporting", "markdown", "Copy Markdown", "Exporting", pending{}},
		{"failed", "json", "Copy JSON", "Export temporarily unavailable", &rpc.RPCError{Code: rpc.CodeInternal, Message: "Export temporarily unavailable"}},
		{"empty", "markdown", "Copy Markdown", "Nothing available to copy", rpc.ThreadExportResult{Filename: "audit.md"}},
		{"exported", "markdown", "Copy Markdown", "Copied audit.md", rpc.ThreadExportResult{Content: export, Filename: "audit.md"}},
	} {
		request := call(rpc.MethodThreadExport, rpc.ThreadExportParams{ThreadID: guitest.ThreadID, Format: tc.format}, tc.result)
		out = append(out, copyOut.screen(tc.state, tc.format, tc.detail, script(request), func(t *testing.T, r *guitest.Rig) {
			must(t, r.Click(tc.action))
			must(t, r.Wait(tc.detail))
			if tc.state == "exported" {
				queuedText(t, r, export)
				return
			}
			if _, _, ok := r.Router.WriteClipboard(); ok {
				t.Fatal("incomplete export queued a clipboard write")
			}
			if tc.state == "exporting" {
				button(t, r, "Exporting", disabled)
			} else {
				button(t, r, tc.action, enabled)
			}
		}))
	}
	return out
}

func queuedText(t *testing.T, r *guitest.Rig, want string) {
	t.Helper()
	must(t, r.Wait("Copied "))
	mime, data, ok := r.Router.WriteClipboard()
	if !ok || mime != "application/text" || string(data) != want {
		t.Fatalf("headless clipboard request: %q %q, want exact text %q", mime, data, want)
	}
}
