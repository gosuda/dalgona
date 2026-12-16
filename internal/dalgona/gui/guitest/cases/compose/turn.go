//go:build gui

package compose

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

const (
	turnID = "palette-check"
	first  = "Check both themes"
	latest = "Compare the labels\nInclude the footer"
)

func started() rpc.TurnStartedNotification {
	return rpc.TurnStartedNotification{ThreadID: guitest.ThreadID, Turn: rpc.Turn{ID: turnID, Status: "inProgress", StartedAt: guitest.BaseUnix - 4}}
}

func sendTurn(f *guitest.Fixture) error {
	f.Handlers["turn/start"] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var p rpc.TurnStartParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.ThreadID != guitest.ThreadID || len(p.Input) != 1 || p.Input[0].Type != "text" || p.Input[0].Text != typed {
			return nil, fmt.Errorf("unexpected send: %s", raw)
		}
		n := started()
		return n, f.Notify("turn/started", n)
	}
	return conversation(f)
}

func stopTurn(f *guitest.Fixture) error {
	f.Handlers["turn/interrupt"] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var p rpc.TurnInterruptParams
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.ThreadID != guitest.ThreadID || p.TurnID != turnID {
			return nil, fmt.Errorf("unexpected interrupt: %s", raw)
		}
		n := started()
		n.Turn.Status, n.Turn.CompletedAt, n.Turn.DurationMs = "interrupted", guitest.BaseUnix, 4000
		return struct{}{}, f.Notify("turn/completed", n)
	}
	return conversation(f)
}

func running(t *testing.T, r *guitest.Rig) {
	t.Helper()
	check(t, r.Until("active turn and consumed draft", func() bool {
		v, ok := r.View.Thread(thread)
		return ok && v.Live && v.ActiveTurn == turnID && len(r.View.Mutations()) == 0 && r.View.Draft(draft).Text == ""
	}))
	editor(t, r, "", textinput.Range{})
	button(t, r, "Interrupt")
}

func send(t *testing.T, r *guitest.Rig) {
	typeDraft(t, r)
	check(t, r.Key(key.NameReturn, 0))
	running(t, r)
}

func beginTurn(t *testing.T, r *guitest.Rig) {
	t.Helper()
	focus(t, r)
	check(t, r.Fixture.Notify("turn/started", started()))
	running(t, r)
}

func steer(t *testing.T, r *guitest.Rig) {
	beginTurn(t, r)
	stop := button(t, r, "Interrupt")
	enterText(t, r, "Focus on contrast")
	if steer := button(t, r, "Steer"); steer.ID != stop.ID {
		t.Fatal("the primary action changed identity when switching from Interrupt to Steer")
	}
	button(t, r, "Queue follow-up")
}

func arm(t *testing.T, r *guitest.Rig) {
	beginTurn(t, r)
	check(t, r.Key(key.NameEscape, 0))
	field := r.Access.Find(t, "Message", platform.RoleTextField)
	v, ok := r.View.Thread(thread)
	if field.Description != "Esc again to interrupt" || !ok || v.ActiveTurn != turnID || len(r.View.Mutations()) != 0 {
		t.Fatalf("first Escape must arm the guard without interrupting: %+v", field)
	}
}

func interrupt(t *testing.T, r *guitest.Rig) {
	arm(t, r)
	check(t, r.Key(key.NameEscape, 0))
	check(t, r.Until("interrupted turn", func() bool {
		v, ok := r.View.Thread(thread)
		if !ok || len(v.Turns) != 2 || v.ActiveTurn != "" || len(r.View.Mutations()) != 0 {
			return false
		}
		return v.Turns[1].ID == turnID && v.Turns[1].Status == "interrupted"
	}))
	button(t, r, "Send")
}

func queued(t *testing.T, r *guitest.Rig) {
	beginTurn(t, r)
	for i, text := range []string{first, latest} {
		enterText(t, r, text)
		check(t, r.Key(key.NameReturn, key.ModAlt))
		check(t, r.Until("queued follow-up "+text, func() bool {
			q := r.View.FollowUps(draft)
			return len(q) == i+1 && q[i].Text == text && r.View.Draft(draft).Text == ""
		}))
	}
	editor(t, r, "", textinput.Range{})
	q := r.View.FollowUps(draft)
	if q[0].Text != first || q[0].ID == q[1].ID || len(r.View.Mutations()) != 0 {
		t.Fatalf("lost queue order or dispatched a queued item: %+v", q)
	}
	for _, label := range []string{"Edit", "Remove", "Steer now"} {
		if n := button(t, r, label); n.Description != first {
			t.Fatalf("%q not attached to the first follow-up: %+v", label, n)
		}
	}
}

func held(t *testing.T, r *guitest.Rig) {
	queued(t, r)
	check(t, r.Fixture.Phase(guitest.EndpointID, client.PhaseReconnecting))
	check(t, r.Until("reconnecting with both follow-ups held", func() bool {
		v, ok := r.View.Thread(thread)
		return ok && !v.Live && v.Phase == client.PhaseReconnecting
	}))
	q := r.View.FollowUps(draft)
	if len(q) != 2 || q[0].Text != first || q[1].Text != latest || len(r.View.Mutations()) != 0 {
		t.Fatalf("reconnect changed or sent the queue: %+v", q)
	}
}

func editLatest(t *testing.T, r *guitest.Rig) {
	queued(t, r)
	check(t, r.Key(key.NameUpArrow, key.ModShortcut))
	check(t, r.Until("latest follow-up restored for correction", func() bool {
		q := r.View.FollowUps(draft)
		return len(q) == 1 && q[0].Text == first && r.View.Draft(draft).Text == latest
	}))
	editor(t, r, latest, textinput.Range{Start: len(latest), End: len(latest)})
}

func removeFirst(t *testing.T, r *guitest.Rig) {
	queued(t, r)
	r.Access.Request(t, button(t, r, "Remove"), platform.ActionActivate)
	check(t, r.Until("only second follow-up retained", func() bool {
		q := r.View.FollowUps(draft)
		return len(q) == 1 && q[0].Text == latest && r.View.Draft(draft).Text == ""
	}))
	if button(t, r, "Remove").Description != "Compare the labels" {
		t.Fatal("the remaining action must describe the first line of the second follow-up")
	}
}
