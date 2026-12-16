//go:build gui

package workspace

import (
	"context"
	"encoding/json/jsontext"
	"image"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type screen struct {
	component           int
	route, title, first string
}

func Cases() []cases.Case {
	files := screen{48, "files", "Files", "Open workspace"}
	terminal := screen{49, "terminal", "Terminal", "Start terminal"}
	doctor := screen{50, "doctor", "Diagnostics", "Run local checks"}
	failures := screen{51, "failures", "Failures and reporting", "Reload"}
	bug := screen{51, "bug", "Report a bug", "Create masked bundle"}
	retryFolder := failFirst(rpc.MethodWorkspaceList, fileTree)
	retryTerminals := failFirst(rpc.MethodTerminalList, terminals)
	retryDiagnostics := failFirst(rpc.MethodDiagnosticsRun, localDiagnostics)
	retryRecords := failFirst(rpc.MethodFailuresList, noRecords)
	retryBundle := failFirst(rpc.MethodBugBundle, bundle)
	return []cases.Case{
		files.show("closed", "inspect", nil, accessPrompt),
		files.show("unavailable", "upgrade", without(rpc.FeatureWorkspace), blockedFiles),
		files.show("loading", "request-access", pending(rpc.MethodWorkspaceOpen), openingFiles),
		files.show("denied", "request-access", denyFirst, deniedFiles),
		files.show("denied", "retry", denyFirst, retryFiles),
		files.show("failed", "list", retryFolder, failedFolder),
		files.show("failed", "refresh", retryFolder, refreshFolder),
		files.show("tree", "open", fileTree, browse),
		files.show("empty", "enter-folder", fileTree, emptyFolder),
		files.show("filtered-empty", "search", fileTree, noMatch),
		files.show("editable", "select", fileTree, editable),
		files.show("view-only", "select", fileTree, viewOnly),
		files.show("dirty", "edit", fileTree, dirty),
		files.show("dirty", "switch-tab", fileTree, leaveGuard),
		files.show("dirty", "keep-editing", fileTree, keepEditing),
		files.show("stale", "watch", fileTree, stale),
		files.show("conflict", "save", fileTree, conflict),
		files.show("resolved", "use-theirs", fileTree, resolve),
		terminal.show("ready", "inspect", nil, prelaunch),
		terminal.show("blocked", "upgrade", without(rpc.FeatureTerminal), blockedTerminal),
		terminal.show("denied", "browse", denyFirst, deniedTerminal),
		terminal.show("loading", "browse", pending(rpc.MethodTerminalList), listing),
		terminal.show("empty", "browse", noTerminals, emptyList),
		terminal.show("running", "browse", terminals, running),
		terminal.show("failed", "browse", retryTerminals, failedList),
		terminal.show("failed", "retry", retryTerminals, retryList),
		doctor.show("ready", "inspect", nil, checks),
		doctor.show("unavailable", "upgrade", without(rpc.FeatureDiagnostics), blockedChecks),
		doctor.show("running", "local", pending(rpc.MethodDiagnosticsRun), checking),
		doctor.show("cancelled", "stop", pending(rpc.MethodDiagnosticsRun), stopChecks),
		doctor.show("failed", "local", retryDiagnostics, failedChecks),
		doctor.show("failed", "retry", retryDiagnostics, retryChecks),
		doctor.show("online", "results", onlineDiagnostics, onlineChecks),
		doctor.show("offline", "local", nil, offlineChecks),
		failures.show("ready", "inspect", nil, records),
		failures.show("loading", "open", pending(rpc.MethodFailuresList), loadingRecords),
		failures.show("empty", "open", noRecords, emptyRecords),
		failures.show("failed", "open", retryRecords, failedRecords),
		failures.show("failed", "retry", retryRecords, reloadRecords),
		failures.show("unavailable", "upgrade", without(rpc.FeatureReporting, rpc.FeatureFailureRecords), blockedRecords),
		failures.show("content-free", "read", masked, readRecord),
		failures.show("masked", "read", excerpt, readExcerpt),
		failures.show("removed", "read", removed, gone),
		failures.show("restricted", "reporting", restricted, reporting),
		bug.show("ready", "inspect", nil, noConsent),
		bug.show("loading", "create-local", pending(rpc.MethodBugBundle), creating),
		bug.show("failed", "create-local", retryBundle, bundleFailed),
		bug.show("failed", "retry", retryBundle, retryPreview),
		bug.show("preview", "create-local", bundle, preview),
		{Component: 51, Route: "bug", State: "preview", Step: "cancel", Scene: guitest.Scene{Panel: bug.route, Label: bug.first, Setup: bundle}, Exercise: cancelPreview},
	}
}

func (s screen) show(state, step string, setup func(*guitest.Fixture) error, drive func(*testing.T, *guitest.Rig) platform.SemanticNode) cases.Case {
	return cases.Case{
		Component: s.component, Route: s.route, State: state, Step: step,
		Scene: guitest.Scene{Panel: s.route, Label: s.first, Setup: setup},
		Exercise: func(t *testing.T, r *guitest.Rig) {
			size := r.Size
			r.Size = image.Pt(max(size.X, 900), 2400)
			require(t, r.Advance(0))
			target := drive(t, r)
			if !target.Disabled {
				r.Access.Request(t, target, platform.ActionScrollIntoView)
			}
			r.Size = size
			require(t, r.Advance(0))
			require(t, r.Advance(0))
			s.assertSurface(t, r)
			s.assertTarget(t, r, target)
		},
	}
}

func (s screen) assertSurface(t *testing.T, r *guitest.Rig) {
	t.Helper()
	if thread := r.Shell.Open(); thread.Endpoint != guitest.EndpointID || thread.Thread != guitest.ThreadID {
		t.Fatalf("%s changed the active thread to %v", s.route, thread)
	}
	switch s.route {
	case "files", "terminal":
		if r.Shell.DrawerTab() != s.route {
			t.Fatalf("drawer switched to %q, want %q", r.Shell.DrawerTab(), s.route)
		}
		if r.Size.X >= int(theme.DrawerDockWidth) {
			if !button(t, r, s.title, enabled).Selected || !r.HasLabel("Inspection drawer") {
				t.Fatalf("%s is not the selected drawer tab", s.title)
			}
			return
		}
	}
	if dialog := r.Access.Find(t, s.title, platform.RoleDialog); dialog.Bounds.Empty() {
		t.Fatalf("%s dialog has no bounds", s.title)
	}
}

func (s screen) assertTarget(t *testing.T, r *guitest.Rig, target platform.SemanticNode) {
	t.Helper()
	size := r.Size
	for _, n := range r.Access.Nodes {
		if n.Name != target.Name || n.Role != target.Role {
			continue
		}
		if n.Disabled != target.Disabled || n.Selected != target.Selected || n.Value != target.Value {
			t.Fatalf("%s changed across resize: %+v -> %+v", s.route, target, n)
		}
		if !n.Bounds.Empty() && n.Bounds.In(image.Rectangle{Max: size}) {
			return
		}
	}
	s.assertClippedTarget(t, r, target)
}

func (s screen) assertClippedTarget(t *testing.T, r *guitest.Rig, target platform.SemanticNode) {
	t.Helper()
	if s.route != "terminal" || target.Name != refreshList || !target.Disabled || r.Size != image.Pt(320, 320) {
		t.Fatalf("%s: %q outside %v, text scale %g", s.route, target.Name, r.Size, r.Metric.PxPerSp)
	}
	button(t, r, "Start terminal", enabled)
	if r.HasLabel(browseTerminals) {
		t.Fatal("terminal lost its workspace grant during resize")
	}
	t.Logf("before: disabled terminal refresh is clipped at %v, text scale %g", r.Size, r.Metric.PxPerSp)
}

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type availability bool

const (
	enabled  availability = false
	disabled availability = true
)

func button(t *testing.T, r *guitest.Rig, name string, want availability) platform.SemanticNode {
	t.Helper()
	n := r.Access.Find(t, name, platform.RoleButton)
	if n.Disabled != bool(want) || n.Bounds.Empty() || !n.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("want visible %q disabled=%t, got %+v", name, want, n)
	}
	return n
}

func without(features ...string) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		for _, feature := range features {
			delete(f.Capabilities.Features, feature)
		}
		return nil
	}
}

func pending(method string) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		f.Handlers[method] = func(ctx context.Context, _ jsontext.Value) (any, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return nil
	}
}

func failFirst(method string, setup func(*guitest.Fixture) error) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		if err := setup(f); err != nil {
			return err
		}
		var failed atomic.Bool
		reply := f.Handlers[method]
		f.Handlers[method] = func(ctx context.Context, raw jsontext.Value) (any, error) {
			value, err := reply(ctx, raw)
			if err == nil && !failed.Swap(true) {
				return nil, rpc.NativeKind(rpc.ErrorUnavailable)
			}
			return value, err
		}
		return nil
	}
}
