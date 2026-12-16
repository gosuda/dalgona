//go:build gui

package management

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const proposedTitle = "Review the release checklist"

func renameCases() []cases.Case {
	rename := panel{44, "rename", "Rename thread"}
	return []cases.Case{
		rename.at("disabled", "unchanged", "The title is unchanged.", nil, func(t *testing.T, r *guitest.Rig) {
			field := r.Access.Find(t, "New title", platform.RoleTextField)
			if field.Value != "Polish desktop chrome surfaces" || !button(t, r, "Rename").Disabled {
				t.Fatalf("unchanged title offered a rename or lost its original value: %q", field.Value)
			}
		}),
		rename.at("invalid", "blank", "Enter a title.", nil, func(t *testing.T, r *guitest.Rig) {
			edit(t, r, "New title", "   ")
			if !button(t, r, "Rename").Disabled {
				t.Fatal("blank title offered a rename")
			}
		}),
		rename.at("dirty", "edit", "New title", nil, proposeTitle),
		rename.at("offline", "retain-title", "connect it to rename this thread", nil, func(t *testing.T, r *guitest.Rig) {
			proposeTitle(t, r)
			offline(t, r)
			if !button(t, r, "Rename").Disabled || r.Access.Find(t, "New title", platform.RoleTextField).Value != proposedTitle {
				t.Fatal("disconnect must prevent renaming without discarding the proposed title")
			}
		}),
		rename.at("failed", "retain-title", "The daemon rejected the input", rejectRename, func(t *testing.T, r *guitest.Rig) {
			proposeTitle(t, r)
			must(t, r.Click("Rename"))
			must(t, r.Wait("The daemon rejected the input"))
			if r.Access.Find(t, "New title", platform.RoleTextField).Value != proposedTitle || button(t, r, "Rename").Disabled {
				t.Fatal("rename failure did not keep the proposed title available for retry")
			}
		}),
	}
}

func archiveCases() []cases.Case {
	archive := panel{44, "archive", "Archive thread"}
	return []cases.Case{
		archive.at("ready", "confirm", "archiving destroys no workspace", nil, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("archiving destroys no workspace", "The daemon keeps its journal"))
			if button(t, r, "Archive").Disabled {
				t.Fatal("archive stayed disabled after the workspace check")
			}
		}),
		archive.at("last-box", "offer-pull", "last thread bound to box ci-17", boundRunner, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Pull files", "every file in it that was not pulled"))
			if button(t, r, "Pull files").Disabled {
				t.Fatal("last-box confirmation blocks the protective pull")
			}
		}),
		archive.at("shared-box", "confirm", "Box ci-17 stays for 1 other threads.", sharedBox, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Box ci-17 stays for 1 other threads."))
			if r.HasLabel("Pull files") || button(t, r, "Archive").Disabled {
				t.Fatal("shared box incorrectly treated as the last binding")
			}
		}),
		archive.at("disabled", "working-turn", "Interrupt turn", nil, runningTurn),
		archive.at("failed", "check-again", "Check again", failedStatus, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Check again", "A required service is unreachable"))
			if !button(t, r, "Archive").Disabled || button(t, r, "Check again").Disabled {
				t.Fatal("unknown workspace risk must block archive and permit retry")
			}
		}),
		archive.at("upgrade", "unknown-risk", "Upgrade the daemon to see the exact risk", without(rpc.FeatureRunnerManagement), nil),
	}
}

func archivedCases() []cases.Case {
	archived := panel{44, "archived", "Archived threads"}
	return []cases.Case{
		archived.at("ready", "list", "Unarchive Previous release", nil, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Unarchive Previous release"))
			if button(t, r, "Unarchive Previous release").Disabled || !button(t, r, "Load more").Disabled {
				t.Fatal("last archived page must offer restore but not another page")
			}
		}),
		archived.at("filtered-empty", "filter", "No loaded archived thread matches", nil, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Unarchive Previous release"))
			edit(t, r, "Filter archived threads", "changelog")
			if r.HasLabel("Unarchive Previous release") {
				t.Fatal("filtered-out thread still has a restore action")
			}
		}),
		archived.at("empty", "list", "No archived threads on local.", archivedList(func(context.Context, jsontext.Value) (any, error) {
			return rpc.ThreadListResponse{}, nil
		}), nil),
		archived.at("failed", "reload", "Archived threads did not load: A required service is unreachable", archivedList(unavailable), nil),
		archived.at("loading", "list", "Loading archived threads", archivedList(pending), nil),
		archived.at("offline", "connect", "connect it to list its archived threads", nil, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Unarchive Previous release"))
			offline(t, r)
			if !button(t, r, "Reload").Disabled || button(t, r, "Connect local").Disabled {
				t.Fatal("offline archived list must require a connection before reloading")
			}
		}),
		archived.at("resolved", "unarchive", "Restored 1 thread(s) on local.", restoreThread, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Unarchive Previous release"))
			must(t, r.Click("Unarchive Previous release"))
			must(t, r.Wait("No archived threads on local."))
			if r.HasLabel("Unarchive Previous release") {
				t.Fatal("restored thread still offers unarchive")
			}
		}),
	}
}

func proposeTitle(t *testing.T, r *guitest.Rig) {
	edit(t, r, "New title", proposedTitle)
	if button(t, r, "Rename").Disabled || r.HasLabel("The title is unchanged.") {
		t.Fatal("the changed title did not enable rename")
	}
}

func rejectRename(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodThreadNameSet] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var p rpc.ThreadNameSetParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.ThreadID != guitest.ThreadID || p.Name != proposedTitle {
			return nil, fmt.Errorf("unexpected rename: %+v", p)
		}
		return nil, rpc.NativeKind(rpc.ErrorInvalidParams)
	}
	return nil
}

func sharedBox(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodRemoteStatus] = func(context.Context, jsontext.Value) (any, error) {
		return rpc.RemoteStatusResult{
			LedgerRevision: "ledger-1",
			Bindings: []rpc.RemoteBinding{{
				ThreadID: guitest.ThreadID, RunnerID: "builder", BoxID: "ci-17", State: "bound",
				SharedThreadIDs: []string{"thread-ci-matrix"}, BindingRevision: "map-2",
			}},
		}, nil
	}
	return nil
}

func runningTurn(t *testing.T, r *guitest.Rig) {
	must(t, r.Wait("archiving destroys no workspace"))
	must(t, r.Fixture.Notify("turn/started", rpc.TurnStartedNotification{
		ThreadID: guitest.ThreadID, Turn: rpc.Turn{ID: "turn-2", Status: rpc.StatusInProgress, StartedAt: guitest.BaseUnix},
	}))
	must(t, r.Until("running target turn", func() bool {
		tv, ok := r.View.Thread(state.ThreadKey{Endpoint: guitest.EndpointID, Thread: guitest.ThreadID})
		return ok && tv.ActiveTurn == "turn-2"
	}))
	if !button(t, r, "Archive").Disabled || button(t, r, "Interrupt turn").Disabled {
		t.Fatal("a working turn must permit interruption but block archive")
	}
}

func archivedList(reply func(context.Context, jsontext.Value) (any, error)) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		f.Handlers[rpc.MethodThreadList] = func(ctx context.Context, raw jsontext.Value) (any, error) {
			var p rpc.ThreadListParams
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, err
			}
			if !p.Archived {
				return rpc.ThreadListResponse{Data: f.Threads}, nil
			}
			if p.Limit <= 0 || p.Cursor != "" {
				return nil, fmt.Errorf("invalid first archived page: %+v", p)
			}
			return reply(ctx, raw)
		}
		return nil
	}
}

func restoreThread(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodThreadUnarchive] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var p rpc.ThreadUnarchiveParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.ThreadID != "archived-1" {
			return nil, fmt.Errorf("unexpected restore target %q", p.ThreadID)
		}
		return struct{}{}, nil
	}
	return nil
}
