//go:build gui

package management

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func runnerCases() []cases.Case {
	runner := panel{46, "runner", "Runner"}
	return []cases.Case{
		runner.at("local", "inventory", "Local execution: tools run on the host of local.", nil, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Workspace root: /workspace/dalgona", "builder · e2b · available"))
			if r.HasLabel("Pull files") || button(t, r, "Reload").Disabled {
				t.Fatal("unbound thread offered pull or prevented refresh")
			}
		}),
		runner.at("remote-daemon", "workspace", "Remote daemon: the daemon on lab owns this thread.", labDaemon, remoteThread),
		runner.at("bound", "workspace", "Remote archive execution: tools run in box ci-17 on runner builder.", boundRunner, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("mapped to /workspace in box ci-17", "Pull files"))
			if button(t, r, "Pull files").Disabled || r.HasLabel("Local execution:") {
				t.Fatal("bound thread lost its remote workspace")
			}
		}),
		runner.at("destroyed", "unavailable", "The box of runner builder was destroyed", destroyedRunner, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("unavailable: its service cannot be built"))
			if r.HasLabel("Pull files") {
				t.Fatal("a destroyed box offered pull")
			}
		}),
		runner.at("loading", "inventory", "Loading runner status from local", func(f *guitest.Fixture) error {
			f.Handlers[rpc.MethodRemoteStatus] = pending
			return nil
		}, disabledReload),
		runner.at("failed", "retry", "Runner status did not load: A required service is unreachable", failedStatus, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Runner status did not load"))
			if button(t, r, "Reload").Disabled {
				t.Fatal("failed runner status prevented retry")
			}
		}),
		runner.at("offline", "disconnect", "local is Offline; connect it to runner management", nil, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Local execution:"))
			offline(t, r)
			disabledReload(t, r)
		}),
		runner.at("upgrade", "inventory", "upgrade that daemon to runner management", without(rpc.FeatureRunnerManagement), disabledReload),
		runner.at("busy", "pull", "Pull: merging, 1 of 3", runningPull, startPull),
		runner.at("cancelled", "stop-pull", "The request stopped before anything changed", runningPull, cancelPull),
		runner.at("conflict", "pull", "Conflicts left in the workspace", conflictedPull, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Wait("Pull files"))
			must(t, r.Click("Pull files"))
			must(t, r.Wait("1 changed paths, 1 conflicted paths", "Changed:\nmain.go", "resolve them by hand:\ngo.mod"))
		}),
		runner.at("confirm", "preview-removal", "Remove 1 boxes on local", stalePreview, previewRemoval),
		runner.at("stale", "confirm-removal", "The box ledger changed since the preview", stalePreview, confirmStaleRemoval),
	}
}

func cancelPull(t *testing.T, r *guitest.Rig) {
	startPull(t, r)
	must(t, r.Click("Stop pull"))
	must(t, r.Wait("The request stopped before anything changed"))
	if button(t, r, "Pull files").Disabled || r.HasLabel("Stop pull") {
		t.Fatal("stopped pull still appears to be running")
	}
}

func confirmStaleRemoval(t *testing.T, r *guitest.Rig) {
	previewRemoval(t, r)
	must(t, r.Click("Remove 1 boxes on local"))
	must(t, r.Wait("The box ledger changed since the preview"))
	if r.HasLabel("Remove 1 boxes on local") || button(t, r, "Preview removable boxes").Disabled {
		t.Fatal("stale ledger must force a fresh preview")
	}
}

func remoteThread(t *testing.T, r *guitest.Rig) {
	must(t, r.Wait("Local execution: tools run on the host of local."))
	must(t, r.Click("Close"))
	key := state.ThreadKey{Endpoint: "lab", Thread: guitest.ThreadID}
	r.Owner.Submit(state.Connect{Endpoint: key.Endpoint})
	r.Owner.Submit(state.OpenView{Window: guitest.WindowID, Thread: key})
	r.Shell.Adopt(key)
	must(t, r.Until("lab thread and transcript content", func() bool {
		tv, ok := r.View.Thread(key)
		return ok && tv.Live && tv.HistoryComplete && r.View.Lane(key.Endpoint).Loaded &&
			r.ContentReadsSettled(tv) && !r.HasLabel("Loading content") && !r.HasLabel("Formatting…")
	}))
	r.Shell.OpenPanel(shell.Route{Panel: "runner", Thread: key})
	must(t, r.Wait("Local execution: tools run on the host of lab.", "Runners on lab"))
	if r.HasLabel("Runners on local") || r.HasLabel("Remote archive execution:") {
		t.Fatal("runner mixed an equal thread on local with the remote daemon")
	}
}

func disabledReload(t *testing.T, r *guitest.Rig) {
	if !button(t, r, "Reload").Disabled {
		t.Fatal("reload enabled while the inventory cannot be requested")
	}
}

func failedStatus(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodRemoteStatus] = unavailable
	return nil
}

func boundRunner(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodRemoteStatus] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var p rpc.RemoteStatusParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.ThreadID != guitest.ThreadID {
			return nil, fmt.Errorf("wrong binding target: %q", p.ThreadID)
		}
		return rpc.RemoteStatusResult{
			LedgerRevision: "ledger-1",
			Runners:        []rpc.RemoteRunner{{Name: "builder", Service: "e2b", Available: true, Capabilities: []string{"pull"}}},
			Bindings:       []rpc.RemoteBinding{{ThreadID: guitest.ThreadID, RunnerID: "builder", BoxID: "ci-17", State: "bound", BindingRevision: "map-2"}},
		}, nil
	}
	return nil
}

func destroyedRunner(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodRemoteStatus] = func(context.Context, jsontext.Value) (any, error) {
		return rpc.RemoteStatusResult{
			LedgerRevision: "ledger-2",
			Runners:        []rpc.RemoteRunner{{Name: "builder", Service: "e2b"}},
			Bindings:       []rpc.RemoteBinding{{ThreadID: guitest.ThreadID, RunnerID: "builder", State: "destroyed", BindingRevision: "map-3"}},
		}, nil
	}
	return nil
}

func runningPull(f *guitest.Fixture) error {
	var id string
	f.ObserveOperation = func(link client.Link, op rpc.Operation) {
		if op.Method == rpc.MethodRemotePull && link.Endpoint == guitest.EndpointID {
			id = op.OperationID
		}
	}
	f.Handlers[rpc.MethodRemotePull] = func(ctx context.Context, raw jsontext.Value) (any, error) {
		var p rpc.RemotePullParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if id == "" || p.ThreadID != guitest.ThreadID {
			return nil, fmt.Errorf("pull has no matching local operation for %q", p.ThreadID)
		}
		if err := f.Notify(rpc.MethodRemoteProgress, rpc.RemoteProgressNotification{OperationID: id, Phase: "merging", Completed: "1", Total: "3"}); err != nil {
			return nil, err
		}
		return pending(ctx, raw)
	}
	return boundRunner(f)
}

func startPull(t *testing.T, r *guitest.Rig) {
	must(t, r.Wait("Pull files"))
	must(t, r.Click("Pull files"))
	must(t, r.Wait("Pull: merging, 1 of 3"))
	if !button(t, r, "Pull files").Disabled || button(t, r, "Stop pull").Disabled {
		t.Fatal("a running pull must prevent duplicate requests and allow cancellation")
	}
}

func conflictedPull(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodRemotePull] = func(context.Context, jsontext.Value) (any, error) {
		return rpc.RemotePullResult{ExitCode: 1, ChangedPaths: []string{"main.go"}, ConflictPaths: []string{"go.mod"}, BindingRevision: "map-2"}, nil
	}
	return boundRunner(f)
}

func stalePreview(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodRemoteGC] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var p rpc.RemoteGCParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if !p.Yes && p.PreviewRevision == "" {
			return rpc.RemoteGCResult{PreviewRevision: "ledger-1", Candidates: []rpc.RemoteGCCandidate{{BoxID: "ci-12", Service: "e2b", Reason: "orphaned"}}}, nil
		}
		if p.Yes && p.PreviewRevision == "ledger-1" {
			return nil, rpc.NativeKind(rpc.ErrorStaleRevision)
		}
		return nil, fmt.Errorf("invalid removal preview: %+v", p)
	}
	return nil
}

func previewRemoval(t *testing.T, r *guitest.Rig) {
	must(t, r.Wait("Preview removable boxes"))
	must(t, r.Click("Preview removable boxes"))
	must(t, r.Wait("ci-12 on runner service e2b", "Remove 1 boxes on local"))
}
