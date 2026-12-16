//go:build gui

package history

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	resumeTitle = "Open an earlier thread"
	filterLabel = "Filter threads"
	search      = "dalgona/thread/search"
	query       = " index "
	hitTitle    = "Release checklist"
	hitID       = "thread-checklist"
	snippet     = "Rebuild the index before deployment."
)

func resumeCases() []cases.Case {
	all := []cases.Case{
		moreThreads(),
		{Component: 27, Route: "resume", State: "offline", Step: "search", Scene: guitest.Scene{Panel: "resume", Label: filterLabel}, Exercise: offlineSearch},
		{Component: 27, Route: "resume", State: "ready", Step: "open", Scene: guitest.Scene{Panel: "resume", Label: filterLabel}, Exercise: func(t *testing.T, r *guitest.Rig) {
			control(t, r, resumeTitle, platform.RoleDialog)
			field := control(t, r, filterLabel, platform.RoleTextField)
			lane := r.View.Lane(guitest.EndpointID)
			if field.Value != "" || !lane.Loaded || len(lane.Rows) != 3 {
				t.Fatalf("unexpected earlier threads: field %q, lane %+v", field.Value, lane)
			}
			expose(t, r, "Close", lane.Rows[0].Name)
			button(t, r, lane.Rows[0].Name, false)
		}},
		{Component: 27, Route: "resume", State: "filtered", Step: "local-preview", Scene: guitest.Scene{Panel: "resume", Label: filterLabel, Setup: searchSetup("local")}, Exercise: func(t *testing.T, r *guitest.Rig) {
			filter(t, r, "zy")
			require(t, r.Advance(time.Second))
			expose(t, r, "Close", hitTitle)
			button(t, r, hitTitle, false)
			if r.HasLabel("Matches in threads") || r.HasLabel("Searching threads") {
				t.Fatal("short filter entered conversation search")
			}
		}},
	}
	for _, phase := range []string{"loading", "empty", "list-failed", "opening", "open-failed"} {
		all = append(all, laneCase(phase))
	}
	for _, phase := range []string{"searching", "matches", "filtered-empty", "search-failed", "recovered", "success", "draft"} {
		all = append(all, searchCase(phase))
	}
	return all
}

func offlineSearch(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Fixture.Phase(guitest.EndpointID, client.PhaseOffline))
	require(t, r.Until("offline search lane", func() bool {
		v, ok := r.View.Thread(source)
		return ok && v.Offline && r.View.Lane(guitest.EndpointID).Loaded
	}))
	filter(t, r, "chrome")
	require(t, r.Advance(300*time.Millisecond))
	expose(t, r, "Close", r.Fixture.Threads[0].Name)
	reveal(t, r, "Close", "Local is offline. Search will include")
}

func moreThreads() cases.Case {
	return cases.Case{
		Component: 27, Route: "resume", State: "paged", Step: "load-more",
		Scene: guitest.Scene{Panel: "resume", Label: filterLabel, Setup: func(f *guitest.Fixture) error {
			f.Handlers["thread/list"] = func(_ context.Context, p jsontext.Value) (any, error) {
				var req rpc.ThreadListParams
				if err := json.Unmarshal(p, &req); err != nil {
					return nil, err
				}
				switch req.Cursor {
				case "":
					return rpc.ThreadListResponse{Data: f.Threads[:1], NextCursor: "older"}, nil
				case "older":
					return rpc.ThreadListResponse{Data: f.Threads[1:]}, nil
				}
				return nil, failed("unknown page cursor")
			}
			return nil
		}},
		Exercise: func(t *testing.T, r *guitest.Rig) {
			const more = "Load more threads"
			expose(t, r, "Close", more)
			activate(t, r, control(t, r, more, platform.RoleButton))
			require(t, r.Until("next page appended", func() bool {
				lane := r.View.Lane(guitest.EndpointID)
				return !lane.More && !lane.Loading && len(lane.Rows) == 3 && lane.Rows[0].ID == source.Thread
			}))
			name := r.Fixture.Threads[2].Name
			expose(t, r, "Close", name)
			button(t, r, name, false)
		},
	}
}

func filter(t *testing.T, r *guitest.Rig, value string) {
	t.Helper()
	field := control(t, r, filterLabel, platform.RoleTextField)
	if r.Access.Tree.Snapshot().Focus() != field.ID {
		t.Fatal("the resume editor did not receive initial focus")
	}
	require(t, r.Input(key.EditEvent{Text: value}))
	require(t, r.Advance(0))
	if got := control(t, r, filterLabel, platform.RoleTextField).Value; got != value {
		t.Fatalf("edited filter %q, want %q", got, value)
	}
}

func laneSetup(phase string) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		switch phase {
		case "loading":
			f.HoldThreadList(hold)
		case "list-failed":
			f.Handlers["thread/list"] = func(context.Context, jsontext.Value) (any, error) { return nil, failed("List unavailable") }
		case "opening", "open-failed":
			f.Threads = []rpc.Thread{{ID: hitID, Name: hitTitle, UpdatedAt: guitest.BaseUnix}}
			f.Handlers["dalgona/history/open"] = hold
			if phase == "open-failed" {
				f.Handlers["dalgona/history/open"] = func(context.Context, jsontext.Value) (any, error) { return nil, failed("Journal unavailable") }
			}
		}
		return nil
	}
}

func laneCase(phase string) cases.Case {
	sc := guitest.Scene{Panel: "resume", Empty: true, Label: filterLabel, Setup: laneSetup(phase)}
	return cases.Case{
		Component: 27, Route: "resume", State: phase, Step: "list", Scene: sc,
		Exercise: func(t *testing.T, r *guitest.Rig) {
			control(t, r, resumeTitle, platform.RoleDialog)
			require(t, r.Until("lane "+phase, func() bool {
				lane := r.View.Lane(guitest.EndpointID)
				switch phase {
				case "loading":
					return lane.Loading
				case "list-failed":
					return lane.Err != nil
				}
				return lane.Loaded
			}))
			switch phase {
			case "loading":
				reveal(t, r, "Close", "Loading threads")
			case "empty":
				reveal(t, r, "Close", "No threads yet")
			case "list-failed":
				reveal(t, r, "Close", "Unable to list threads")
				expose(t, r, "Close", "Try again")
				button(t, r, "Try again", false)
			case "opening", "open-failed":
				openEarlier(t, r, phase)
			}
		},
	}
}

func openEarlier(t *testing.T, r *guitest.Rig, phase string) {
	t.Helper()
	filter(t, r, "Re")
	expose(t, r, "Close", hitTitle)
	activate(t, r, control(t, r, hitTitle, platform.RoleButton))
	want := state.ThreadKey{Endpoint: guitest.EndpointID, Thread: hitID}
	require(t, r.Until(phase, func() bool {
		v, ok := r.View.Thread(want)
		return ok && r.Shell.Open() == want && (phase == "opening" && v.Opening || phase == "open-failed" && v.Err != nil)
	}))
	control(t, r, resumeTitle, platform.RoleDialog)
	if phase == "opening" {
		reveal(t, r, "Close", "Local · Opening thread")
	} else {
		reveal(t, r, "Close", "Unable to open the thread on Local")
	}
	expose(t, r, "Close", hitTitle)
	button(t, r, hitTitle, phase == "opening")
}

func searchSetup(phase string) func(*guitest.Fixture) error {
	return func(f *guitest.Fixture) error {
		f.Threads = append(f.Threads[:1], rpc.Thread{ID: hitID, Name: hitTitle, Preview: "Analyze the fuzzy ranks", UpdatedAt: guitest.BaseUnix - 1})
		var retried atomic.Bool
		f.Handlers[search] = func(ctx context.Context, p jsontext.Value) (any, error) {
			var req rpc.ThreadSearchParams
			if err := json.Unmarshal(p, &req); err != nil {
				return nil, err
			}
			if req.Query != query {
				return nil, failed("changed query")
			}
			switch phase {
			case "searching":
				return hold(ctx, p)
			case "filtered-empty":
				return rpc.ThreadSearchResponse{}, nil
			case "search-failed", "recovered":
				if !retried.Swap(true) {
					return nil, failed("Journal unavailable")
				}
			}
			return rpc.ThreadSearchResponse{Data: []rpc.ThreadSearchRow{{ThreadID: hitID, Name: hitTitle, Snippet: snippet, Matches: 1}}}, nil
		}
		return nil
	}
}

func searchCase(phase string) cases.Case {
	step := "search"
	switch phase {
	case "recovered":
		step = "retry"
	case "success":
		step = "open-hit"
	case "draft":
		step = "escape"
	}
	return cases.Case{
		Component: 27, Route: "resume", State: phase, Step: step,
		Scene:    guitest.Scene{Panel: "resume", Label: filterLabel, Draft: draft, Setup: searchSetup(phase)},
		Exercise: func(t *testing.T, r *guitest.Rig) { exerciseSearch(t, r, phase) },
	}
}

func awaitSearch(t *testing.T, r *guitest.Rig, want state.CallState, trigger func()) {
	t.Helper()
	var id state.CallID
	r.ObserveCall = func(c state.Call) {
		params, ok := c.Params.(rpc.ThreadSearchParams)
		if ok && c.Method == search && c.Endpoint == guitest.EndpointID && params.Query == query {
			id = c.ID
		}
	}
	defer func() { r.ObserveCall = nil }()
	trigger()
	var settled bool
	require(t, r.Until("current resume search", func() bool {
		if settled || id == "" {
			return settled
		}
		v, ok := r.View.Call(id)
		if !ok || v.State != want {
			return false
		}
		settled = want != state.CallRunning
		return true
	}))
}

func exerciseSearch(t *testing.T, r *guitest.Rig, phase string) {
	t.Helper()
	filter(t, r, query)
	fire := func() { require(t, r.Advance(300*time.Millisecond)) }
	switch phase {
	case "searching":
		awaitSearch(t, r, state.CallRunning, fire)
		reveal(t, r, "Close", "Searching threads")
	case "filtered-empty":
		awaitSearch(t, r, state.CallSucceeded, fire)
		reveal(t, r, "Close", "No threads match this filter")
		reveal(t, r, "Close", "No thread mentions this text")
	case "search-failed", "recovered":
		awaitSearch(t, r, state.CallFailed, fire)
		reveal(t, r, "Close", "Local · Search failed")
		expose(t, r, "Close", "Try again")
		button(t, r, "Try again", false)
		if phase == "recovered" {
			awaitSearch(t, r, state.CallSucceeded, func() {
				activate(t, r, control(t, r, "Try again", platform.RoleButton))
			})
			checkHit(t, r)
		}
	default:
		awaitSearch(t, r, state.CallSucceeded, fire)
		checkHit(t, r)
	}
	if phase == "draft" {
		back(t, r)
	}
	if phase == "success" {
		openHit(t, r)
	}
}

func openHit(t *testing.T, r *guitest.Rig) {
	t.Helper()
	activate(t, r, control(t, r, hitTitle, platform.RoleButton))
	want := state.ThreadKey{Endpoint: guitest.EndpointID, Thread: hitID}
	require(t, r.Until("selected match open", func() bool {
		v, ok := r.View.Thread(want)
		return ok && v.Live && v.HistoryComplete && r.Shell.Open() == want && !modal(r)
	}))
	readyQuestions(t, r, want)
	checkDraft(t, r)
}

func checkHit(t *testing.T, r *guitest.Rig) {
	t.Helper()
	expose(t, r, "Close", hitTitle)
	n := control(t, r, hitTitle, platform.RoleButton)
	if n.Disabled || n.Description != "Local · "+snippet {
		t.Fatalf("wrong conversation hit: %+v", n)
	}
}
