//go:build gui

package management

import (
	"context"
	"encoding/json/jsontext"
	"image"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func Cases() []cases.Case {
	all := renameCases()
	all = append(all, archiveCases()...)
	all = append(all, archivedCases()...)
	all = append(all, endpointCases()...)
	all = append(all, runnerCases()...)
	return append(all, serverCases()...)
}

type panel struct {
	component int
	route     string
	title     string
}

func (p panel) at(state, step, marker string, setup func(*guitest.Fixture) error, drive func(*testing.T, *guitest.Rig)) cases.Case {
	return cases.Case{
		Component: p.component, Route: p.route, State: state, Step: step,
		Scene: guitest.Scene{Panel: p.route, Label: p.title, Setup: setup},
		Exercise: func(t *testing.T, r *guitest.Rig) {
			size, metric := r.Size, r.Metric
			r.Size, r.Metric.PxPerSp = image.Pt(1280, 1400), metric.PxPerDp
			must(t, r.Wait(p.title))
			if drive != nil {
				drive(t, r)
			}
			must(t, r.Wait(marker))
			r.Size, r.Metric = size, metric
			must(t, r.Wait(p.title))
			dialog := r.Access.Find(t, p.title, platform.RoleDialog)
			if dialog.Bounds != (image.Rectangle{Max: size}) {
				t.Fatalf("%s dialog bounds %v in %v", p.route, dialog.Bounds, size)
			}
			for _, n := range r.Nodes {
				if strings.Contains(n.Desc.Label, marker) && n.Desc.Bounds.Overlaps(dialog.Bounds) {
					t.Attr("management-marker-bounds", n.Desc.Bounds.String())
					return
				}
			}
			if size.X >= 1280 && metric.PxPerSp == metric.PxPerDp {
				t.Fatalf("%s: %q missing at %v", p.route, marker, size)
			}
			t.Attr("management-marker-bounds", "hidden")
		},
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func button(t *testing.T, r *guitest.Rig, label string) platform.SemanticNode {
	t.Helper()
	n := r.Access.Find(t, label, platform.RoleButton)
	if n.Bounds.Empty() || !n.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("want %q in %v, got %+v", label, r.Size, n)
	}
	return n
}

func edit(t *testing.T, r *guitest.Rig, label, value string) {
	t.Helper()
	n := r.Access.Find(t, label, platform.RoleTextField)
	if n.Disabled || n.Bounds.Empty() {
		t.Fatalf("cannot edit %q: %+v", label, n)
	}
	must(t, r.Access.Tree.Request(platform.AccessibilityIntent{
		Node: n.ID, Revision: r.Access.Tree.Snapshot().Revision(), Action: platform.ActionSetValue, Value: value,
	}))
	must(t, r.Advance(0))
	if got := r.Access.Find(t, label, platform.RoleTextField).Value; got != value {
		t.Fatalf("%s = %q, want %q", label, got, value)
	}
}

func offline(t *testing.T, r *guitest.Rig) {
	must(t, r.Fixture.Disconnect(guitest.EndpointID))
	must(t, r.Until("local endpoint offline", func() bool {
		for _, ep := range r.View.Endpoints() {
			if ep.ID == guitest.EndpointID {
				return ep.Phase == client.PhaseOffline && !ep.Live
			}
		}
		return false
	}))
}

func without(feature string) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		delete(f.Capabilities.Features, feature)
		return nil
	}
}

func pending(ctx context.Context, _ jsontext.Value) (any, error) {
	<-ctx.Done()
	return nil, rpc.NativeKind(rpc.ErrorCancelled)
}

func unavailable(context.Context, jsontext.Value) (any, error) {
	return nil, rpc.NativeKind(rpc.ErrorUnavailable)
}
