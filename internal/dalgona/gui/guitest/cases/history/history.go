//go:build gui

package history

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"image"
	"slices"
	"strings"
	"testing"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	draft      = "Keep these notes for the release."
	treeMethod = "dalgona/thread/tree"
)

var source = state.ThreadKey{Endpoint: guitest.EndpointID, Thread: guitest.ThreadID}

func Cases() []cases.Case {
	all := turnCases()
	all = append(all, resumeCases()...)
	all = append(all, newThreadCases()...)
	for _, a := range workflows {
		all = append(all, a.guardCase())
		if a.route == "compact" {
			all = append(all, a.stoppedCase())
		}
		if a.route != "new" {
			all = append(all, a.missingThreadCase())
		}
		for _, outcome := range []string{"confirmation", "busy", "failed", "success"} {
			all = append(all, a.operationCase(outcome))
		}
	}
	for i := range all {
		if !all[i].Scene.Empty {
			all[i].Scene.Setup = withQuestions(all[i].Scene.Setup)
			exercise := all[i].Exercise
			all[i].Exercise = func(t *testing.T, r *guitest.Rig) {
				readyQuestions(t, r, source)
				exercise(t, r)
			}
		}
	}
	return all
}

func withQuestions(setup func(*guitest.Fixture) error) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		if len(f.Turns) != 2 {
			return fmt.Errorf("history needs two source turns, got %d", len(f.Turns))
		}
		for j, prompt := range []string{"Polish", "Audit"} {
			turn := &f.Turns[j]
			item, err := f.Item("question-"+turn.TurnID, rpc.KindUser, nil, guitest.Field{Name: "text", Data: prompt})
			if err != nil {
				return err
			}
			turn.Items, turn.NextItemIndex = []rpc.ItemHeader{item}, 1
		}
		if setup != nil {
			return setup(f)
		}
		return nil
	}
}

func readyQuestions(t *testing.T, r *guitest.Rig, thread state.ThreadKey) {
	t.Helper()
	v, ok := r.View.Thread(thread)
	if !ok || !v.Live || !v.HistoryComplete {
		t.Fatalf("thread is not ready: %v", thread)
	}
	var want []string
	var reads []state.ReadContent
	for _, turn := range v.Turns {
		for _, item := range turn.Items {
			if item.Header.Type != rpc.KindUser {
				continue
			}
			if len(item.Header.Contents) != 1 || item.Header.Contents[0].Field != "text" {
				t.Fatalf("malformed question: %v", item.Key)
			}
			ref := item.Header.Contents[0]
			want = append(want, string(r.Fixture.Contents[ref.ContentID]))
			reads = append(reads, state.ReadContent{Thread: thread, Item: item.Key, ContentID: ref.ContentID})
		}
	}
	require(t, r.UntilContent("loaded user questions", reads, func() bool {
		return slices.Equal(r.View.Prompts(thread), want)
	}))
}

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func modal(r *guitest.Rig) bool {
	return slices.ContainsFunc(r.Access.Nodes, func(n platform.SemanticNode) bool { return n.Role == platform.RoleDialog })
}

func control(t *testing.T, r *guitest.Rig, label string, role platform.Role) platform.SemanticNode {
	t.Helper()
	n := r.Access.Find(t, label, role)
	if n.Bounds.Empty() || !n.Bounds.In(image.Rectangle{Max: r.Size}) {
		t.Fatalf("%q has unusable bounds %v in %v", label, n.Bounds, r.Size)
	}
	return n
}

func button(t *testing.T, r *guitest.Rig, label string, disabled bool) {
	t.Helper()
	if n := control(t, r, label, platform.RoleButton); n.Disabled != disabled {
		t.Fatalf("%q disabled = %v, want %v", label, n.Disabled, disabled)
	}
}

func expose(t *testing.T, r *guitest.Rig, footer, label string) {
	t.Helper()
	scroll(t, r, footer, label, func(top int) bool {
		for _, n := range r.Access.Nodes {
			if n.Name == label && !n.Bounds.Empty() && n.Bounds.Max.Y <= top {
				return true
			}
		}
		return false
	})
}

func reveal(t *testing.T, r *guitest.Rig, footer, label string) {
	t.Helper()
	scroll(t, r, footer, label, func(top int) bool {
		for _, n := range r.Nodes {
			b := n.Desc.Bounds
			if !strings.HasPrefix(n.Desc.Label, "Errors:") && strings.Contains(n.Desc.Label, label) && b.Min.Y < top-8 && b.Max.Y > 0 {
				return true
			}
		}
		return false
	})
}

func scroll(t *testing.T, r *guitest.Rig, footer, label string, visible func(int) bool) {
	t.Helper()
	for range 24 {
		top := control(t, r, footer, platform.RoleButton).Bounds.Min.Y
		if visible(top) {
			return
		}
		r.Router.Queue(pointer.Event{
			Kind: pointer.Scroll, Source: pointer.Mouse,
			Position: f32.Pt(float32(r.Size.X)/2, float32(top-18)), Scroll: f32.Pt(0, 48),
		})
		require(t, r.Advance(0))
	}
	t.Fatalf("could not reveal %q above %q", label, footer)
}

func activate(t *testing.T, r *guitest.Rig, n platform.SemanticNode) {
	t.Helper()
	if n.Disabled {
		t.Fatalf("cannot activate disabled %q", n.Name)
	}
	r.Access.Request(t, n, platform.ActionActivate)
	require(t, r.Advance(0))
}

func back(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Key(key.NameEscape, 0))
	require(t, r.Until("original thread after Escape", func() bool { return !modal(r) && r.Shell.Open() == source }))
	checkDraft(t, r)
}

func checkDraft(t *testing.T, r *guitest.Rig) {
	t.Helper()
	dk := state.DraftKey{Window: guitest.WindowID, Endpoint: source.Endpoint, Thread: source.Thread}
	if got := r.View.Draft(dk).Text; got != draft {
		t.Fatalf("source draft changed to %q", got)
	}
}

func hold(ctx context.Context, _ jsontext.Value) (any, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (a workflow) guardCase() cases.Case {
	return cases.Case{
		Component: 21, Route: a.route, State: "running-turn", Step: "open",
		Scene: guitest.Scene{Draft: draft},
		Exercise: func(t *testing.T, r *guitest.Rig) {
			require(t, r.Fixture.Notify("turn/started", jsontext.Value(`{"turn":{"id":"turn-live","status":"inProgress"}}`)))
			require(t, r.Until("active turn on source", func() bool {
				v, ok := r.View.Thread(source)
				return ok && v.ActiveTurn == "turn-live"
			}))
			r.Shell.OpenPanel(shell.Route{Panel: a.route, Thread: source})
			require(t, r.Wait("Close"))
			control(t, r, a.title, platform.RoleDialog)
			button(t, r, "Close", false)
			if a.route == "new" {
				button(t, r, a.action, false)
				return
			}
			button(t, r, "Interrupt", false)
			if _, ok := r.Button(a.action); ok || !r.HasLabel("/"+a.route+" is unavailable") {
				t.Fatalf("%s did not refuse entry while turn-live was working", a.route)
			}
		},
	}
}

func (a workflow) stoppedCase() cases.Case {
	c := a.guardCase()
	c.Step = "turn-completed"
	open := c.Exercise
	c.Exercise = func(t *testing.T, r *guitest.Rig) {
		open(t, r)
		require(t, r.Fixture.Notify("turn/completed", jsontext.Value(`{"turn":{"id":"turn-live","status":"completed"}}`)))
		require(t, r.Until("explicit reinvocation after completion", func() bool {
			v, ok := r.View.Thread(source)
			return ok && v.ActiveTurn == "" && r.HasLabel("Choose /compact again")
		}))
		button(t, r, "Close", false)
		if _, ok := r.Button(a.action); ok {
			t.Fatal("guard resumed compaction without a new command")
		}
		checkDraft(t, r)
	}
	return c
}

func (a workflow) missingThreadCase() cases.Case {
	return cases.Case{
		Component: 21, Route: a.route, State: "missing-thread", Step: "open",
		Scene: guitest.Scene{Empty: true, Panel: a.route, Label: "No open thread"},
		Exercise: func(t *testing.T, r *guitest.Rig) {
			control(t, r, a.title, platform.RoleDialog)
			button(t, r, "Close", false)
			if _, ok := r.Button(a.action); ok || r.Shell.Open() != (state.ThreadKey{}) || !r.HasLabel("Open a thread first") {
				t.Fatalf("%s did not require a source thread", a.route)
			}
		},
	}
}

func failed(message string) error {
	return &rpc.RPCError{Code: -32602, Message: message}
}
