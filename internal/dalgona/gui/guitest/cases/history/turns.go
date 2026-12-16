//go:build gui

package history

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

const (
	firstTurn = "Audit Active"
	lastTurn  = "Polish Active"
	otherTurn = "Untitled turn"
)

func branches(_ context.Context, params jsontext.Value) (any, error) {
	var req rpc.ThreadTreeParams
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}
	if req.ThreadID != guitest.ThreadID {
		return nil, failed("wrong source thread")
	}
	return rpc.ThreadTreeResponse{Turns: []rpc.TreeTurn{
		{TurnID: "turn-0", Preview: "Audit", Active: true},
		{TurnID: "turn-1", ParentTurnID: "turn-0", Preview: "Polish", Active: true},
		{TurnID: "turn-alt", ParentTurnID: "turn-0"},
	}}, nil
}

func chosen(t *testing.T, r *guitest.Rig, name string) {
	t.Helper()
	if n := control(t, r, name, platform.RoleRadioButton); !n.Checked || n.Disabled {
		t.Fatalf("%q was not selected: %+v", name, n)
	}
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleRadioButton && n.Name != name && n.Checked {
			t.Fatalf("selected both %q and %q", name, n.Name)
		}
	}
}

func turnCases() []cases.Case {
	sc := guitest.Scene{Panel: "fork", Label: "Fork here", Draft: draft, Setup: func(f *guitest.Fixture) error {
		f.Handlers[treeMethod] = branches
		return nil
	}}
	all := []cases.Case{
		{Component: 22, Route: "turns", State: "selected", Step: "arrow-down", Scene: sc, Exercise: func(t *testing.T, r *guitest.Rig) {
			expose(t, r, "Fork here", firstTurn)
			button(t, r, "Fork here", true)
			activate(t, r, control(t, r, firstTurn, platform.RoleRadioButton))
			chosen(t, r, firstTurn)
			require(t, r.Key(key.NameDownArrow, 0))
			expose(t, r, "Fork here", lastTurn)
			chosen(t, r, lastTurn)
			button(t, r, "Fork here", false)
		}},
		{Component: 22, Route: "turns", State: "ready", Step: "read-order", Scene: sc, Exercise: func(t *testing.T, r *guitest.Rig) {
			for _, name := range []string{firstTurn, lastTurn, otherTurn} {
				expose(t, r, "Fork here", name)
				if n := control(t, r, name, platform.RoleRadioButton); n.Checked || n.Disabled {
					t.Fatalf("unexpected initial choice %+v", n)
				}
			}
			button(t, r, "Fork here", true)
		}},
		{Component: 32, Route: "revert", State: "stale-target", Step: "open", Scene: guitest.Scene{Setup: sc.Setup}, Exercise: func(t *testing.T, r *guitest.Rig) {
			r.Shell.OpenPanel(shell.Route{Thread: source, Panel: "revert", Turn: "turn-alt"})
			require(t, r.Wait(firstTurn))
			control(t, r, "Rewind to a turn", platform.RoleDialog)
			button(t, r, "Rewind", true)
			button(t, r, "Keep", false)
			if r.HasLabel(otherTurn) || r.HasLabel("Rewind to before:") {
				t.Fatal("an off-path turn remained a rewind target")
			}
		}},
		{Component: 31, Route: "tree", State: "ready", Step: "current-leaf", Scene: guitest.Scene{Panel: "tree", Label: "Switch branch", Setup: sc.Setup}, Exercise: func(t *testing.T, r *guitest.Rig) {
			expose(t, r, "Switch branch", lastTurn)
			chosen(t, r, lastTurn)
			reveal(t, r, "Switch branch", "Follows Audit · Current leaf")
			button(t, r, "Switch branch", false)
		}},
	}
	for _, a := range workflows {
		if a.selection == "" {
			continue
		}
		for _, phase := range []string{"loading", "empty", "read-failed"} {
			all = append(all, a.turnSourceCase(phase))
		}
	}
	return all
}

func (a workflow) turnSourceCase(phase string) cases.Case {
	component, route := a.component, a.route
	if route == "fork" {
		component, route = 22, "turns"
	}
	sc := guitest.Scene{Panel: a.route, Label: a.action, Setup: func(f *guitest.Fixture) error {
		f.Handlers[treeMethod] = func(ctx context.Context, p jsontext.Value) (any, error) {
			switch phase {
			case "loading":
				return hold(ctx, p)
			case "read-failed":
				return nil, failed("The turn index is unavailable")
			}
			return rpc.ThreadTreeResponse{}, nil
		}
		return nil
	}}
	return cases.Case{
		Component: component, Route: route, State: phase, Step: "load", Scene: sc,
		Exercise: func(t *testing.T, r *guitest.Rig) {
			control(t, r, a.title, platform.RoleDialog)
			switch phase {
			case "loading":
				reveal(t, r, a.action, "Loading turns")
			case "read-failed":
				reveal(t, r, a.action, "Unable to load the turns")
				expose(t, r, a.action, "Try again")
				button(t, r, "Try again", false)
			case "empty":
				text := map[string]string{"fork": "no turns to fork from", "tree": "no branches yet", "revert": "No turn on the active path"}
				reveal(t, r, a.action, text[a.route])
			}
			button(t, r, a.action, true)
		},
	}
}
