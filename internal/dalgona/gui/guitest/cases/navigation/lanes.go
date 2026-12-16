//go:build gui

package navigation

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func emptyLane(t *testing.T, r *guitest.Rig) {
	showThreads(t, r)
	require(t, r.Wait("No threads yet"))
	lane := r.View.Lane(guitest.EndpointID)
	if !lane.Loaded || lane.Loading || lane.Err != nil || len(lane.Rows) != 0 || !r.View.Endpoints()[0].Live {
		t.Fatalf("empty lane: %+v", lane)
	}
	visible(t, r, "Start thread", platform.RoleButton)
}

func holdPage(ctx context.Context, _ jsontext.Value) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	<-ctx.Done()
	return nil, ctx.Err()
}

func loadingThreads(f *guitest.Fixture) error {
	f.HoldThreadList(holdPage)
	return nil
}

func loadingLane(t *testing.T, r *guitest.Rig) {
	showThreads(t, r)
	require(t, r.Wait("Loading threads…"))
	lane := r.View.Lane(guitest.EndpointID)
	if !lane.Loading || lane.Loaded || lane.Err != nil || r.HasLabel("No threads yet") {
		t.Fatalf("first page in flight: %+v", lane)
	}
}

const nextPage = "more-discussions"

var errPageUnavailable = errors.New("thread page unavailable")

func busyPage(f *guitest.Fixture) error {
	return pages(f, holdPage)
}

func failedPage(f *guitest.Fixture) error {
	failed := false
	return pages(f, func(context.Context, jsontext.Value) (any, error) {
		if !failed {
			failed = true
			return nil, errPageUnavailable
		}
		return rpc.ThreadListResponse{Data: []rpc.Thread{{ID: "release", Name: "Publish notes"}}}, nil
	})
}

func pages(f *guitest.Fixture, next func(context.Context, jsontext.Value) (any, error)) error {
	f.Handlers["thread/list"] = func(ctx context.Context, raw jsontext.Value) (any, error) {
		var req rpc.ThreadListParams
		if err := json.Unmarshal(raw, &req, json.RejectUnknownMembers(true)); err != nil {
			return nil, err
		}
		if req.Archived || req.Limit != 100 {
			return nil, fmt.Errorf("unexpected page parameters: %s", raw)
		}
		switch req.Cursor {
		case "":
			return rpc.ThreadListResponse{Data: []rpc.Thread{{ID: "plan", Name: "Plan"}}, NextCursor: nextPage}, nil
		case nextPage:
			return next(ctx, raw)
		default:
			return nil, fmt.Errorf("wrong thread cursor: %q", req.Cursor)
		}
	}
	return nil
}

func revealPageButton(t *testing.T, r *guitest.Rig, label string) platform.SemanticNode {
	t.Helper()
	n := r.Access.Find(t, label, platform.RoleButton)
	r.Access.Request(t, n, platform.ActionScrollIntoView)
	require(t, r.Advance(0))
	return visible(t, r, label, platform.RoleButton)
}

func loadMore(t *testing.T, r *guitest.Rig) {
	t.Helper()
	showThreads(t, r)
	require(t, r.Wait("Load more threads"))
	checkRows(t, r, "Plan")
	r.Access.Request(t, revealPageButton(t, r, "Load more threads"), platform.ActionActivate)
	require(t, r.Advance(0))
}

func loadingMore(t *testing.T, r *guitest.Rig) {
	loadMore(t, r)
	require(t, r.Until("next page in flight", func() bool { return r.View.Lane(guitest.EndpointID).Loading }))
	button, ok := r.Button("Load more threads")
	if !ok || !button.Desc.Disabled || button.Desc.Description != "Loading" {
		t.Fatalf("load more not busy: %+v", button.Desc)
	}
	checkRows(t, r, "Plan")
}

func failedMore(t *testing.T, r *guitest.Rig) {
	loadMore(t, r)
	require(t, r.Wait("Retry"))
	lane := r.View.Lane(guitest.EndpointID)
	if !errors.Is(lane.Err, errPageUnavailable) || !lane.More || lane.Loading || len(lane.Rows) != 1 || lane.Rows[0].ID != "plan" {
		t.Fatalf("failed page lost its cause, cursor or prior rows: %+v", lane)
	}
	if revealPageButton(t, r, "Retry").Disabled {
		t.Fatal("failed page cannot be retried")
	}
}

func retryMore(t *testing.T, r *guitest.Rig) {
	failedMore(t, r)
	r.Access.Request(t, r.Access.Find(t, "Retry", platform.RoleButton), platform.ActionActivate)
	require(t, r.Advance(0))
	require(t, r.Until("reconciled the retried page", func() bool {
		lane := r.View.Lane(guitest.EndpointID)
		return !lane.Loading && !lane.More && lane.Err == nil && len(lane.Rows) == 2
	}))
	rows := r.View.Lane(guitest.EndpointID).Rows
	if rows[0].ID != "plan" || rows[1].ID != "release" || r.HasLabel("Retry") || r.HasLabel(errPageUnavailable.Error()) {
		t.Fatalf("retry reordered the lane or retained the error: %+v", rows)
	}
	checkRows(t, r, "Plan", "Publish notes")
}

type endpointPhase struct {
	phase client.Phase
	word  string
}

func twoLanes(f *guitest.Fixture) error {
	f.Turns = nil
	f.Statuses = append(f.Statuses, client.EndpointStatus{ID: "studio", Label: "Studio", Kind: client.EndpointDaemon})
	return nil
}

func (p endpointPhase) show(t *testing.T, r *guitest.Rig) {
	require(t, r.Until("Local model, settings and lane", func() bool {
		eps := r.View.Endpoints()
		if len(eps) != 2 || eps[0].ID != guitest.EndpointID {
			return false
		}
		ep := eps[0]
		return ep.Config.Model != "" && len(ep.Models) > 0 && ep.Settings != nil && ep.SettingsErr == nil && connectedLane(r, ep.Link)
	}))
	showThreads(t, r)
	previous := r.View.Endpoints()[0].Link.Generation
	require(t, r.Fixture.Phase(guitest.EndpointID, p.phase))
	p.wait(t, r, previous)
	p.checkLane(t, r)
}

func (p endpointPhase) wait(t *testing.T, r *guitest.Rig, previous client.Generation) {
	t.Helper()
	require(t, r.Until("Local: "+p.word, func() bool {
		eps := r.View.Endpoints()
		if len(eps) != 2 || eps[0].ID != guitest.EndpointID || eps[0].Phase != p.phase ||
			eps[1].ID != "studio" || eps[1].Phase != client.PhaseIdle || eps[1].Live {
			return false
		}
		if p.phase != client.PhaseConnected {
			return !eps[0].Live
		}
		return eps[0].Link.Generation > previous && connectedLane(r, eps[0].Link)
	}))
}

func connectedLane(r *guitest.Rig, link client.Link) bool {
	v, ok := r.View.Thread(r.Shell.Open())
	lane := r.View.Lane(guitest.EndpointID)
	return ok && v.Live && v.Link == link && v.Thread.ID == guitest.ThreadID && v.HistoryComplete &&
		lane.Loaded && !lane.Loading && lane.Err == nil
}

func (p endpointPhase) checkLane(t *testing.T, r *guitest.Rig) {
	t.Helper()
	header := visible(t, r, "Local", platform.RoleHeading)
	lane := r.View.Lane(guitest.EndpointID)
	if header.Description != p.word || len(lane.Rows) != 3 || lane.Rows[0].ID != guitest.ThreadID {
		t.Fatalf("phase %v showed %q with %d rows", p.phase, header.Description, len(lane.Rows))
	}
	lost := p.phase == client.PhaseOffline || p.phase == client.PhaseFailed || p.phase == client.PhaseIncompatible
	if r.HasLabel("Threads unavailable") != lost || r.HasLabel("No threads yet") {
		t.Fatalf("incorrect availability for %s", p.word)
	}
}

func reconnect(t *testing.T, r *guitest.Rig) {
	endpointPhase{client.PhaseOffline, "Offline"}.show(t, r)
	previous := r.View.Endpoints()[0].Link.Generation
	require(t, r.Click("Connect"))
	endpointPhase{client.PhaseConnected, "Connected"}.wait(t, r, previous)
	if visible(t, r, "Local", platform.RoleHeading).Description != "Connected" || r.HasLabel("Threads unavailable") {
		t.Fatal("reconnecting left the local lane unavailable")
	}
}
