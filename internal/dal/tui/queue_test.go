package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func queued(texts ...string) []followup {
	items := make([]followup, len(texts))
	for i, text := range texts {
		items[i] = followup{text: text}
	}
	return items
}

func TestQueueCountIsFixedField(t *testing.T) {
	t.Parallel()
	m := newModel(new(fakeCaller), Options{}, nil)
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m.thread.id = "t1"
	m.thread.state = stateRunning
	m.notice = "free text"
	column := func(m model) int {
		row := ansi.Strip(m.liveRow())
		before, _, ok := strings.Cut(row, "free text")
		if !ok {
			t.Fatalf("live row %q has no free text", row)
		}
		return ansi.StringWidth(before)
	}
	m.queue = queued("one")
	one := column(m)
	m.queue = append(m.queue, queued("two")...)
	if two := column(m); two != one {
		t.Fatalf("free text starts at column %d with two queued, want %d as with one", two, one)
	}
	m.queue = make([]followup, 12)
	if twelve := column(m); twelve != one {
		t.Fatalf("free text starts at column %d with twelve queued, want %d as with one", twelve, one)
	}
	if band := ansi.Strip(m.bandRow()); !strings.Contains(band, "+12 queued") {
		t.Fatalf("band %q does not show the queue count 12", band)
	}
}

func TestQueuePanelListsTexts(t *testing.T) {
	t.Parallel()
	m := newModel(new(fakeCaller), Options{}, nil)
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m.thread.id = "t1"
	m.thread.state = stateRunning
	m.queue = queued("first line\nsecond line", "second")
	m, _ = drive(t, m, press('q', tea.ModAlt, ""))
	view := ansi.Strip(strings.Join(m.dockLines(), "\n"))
	for _, want := range []string{"1. first line", "2. second"} {
		if !strings.Contains(view, want) {
			t.Fatalf("queue panel %q does not list %q", view, want)
		}
	}
	if rows := len(m.dockLines()); rows != 16 {
		t.Fatalf("dock has %d rows, want 16: hairline, input, 12 panel rows, live row and status band", rows)
	}
}

func TestAltUpDequeues(t *testing.T) {
	t.Parallel()
	m := newModel(new(fakeCaller), Options{}, nil)
	m.queue = queued("a", "b")
	m, _ = drive(t, m, press(tea.KeyUp, tea.ModAlt, ""))
	if got := m.input.composer.Value(); got != "b" || !slices.Equal(queuedTexts(m.queue), []string{"a"}) {
		t.Fatalf("alt+up moved %q into the composer and left queue %q; want b and [a]", got, queuedTexts(m.queue))
	}
	m, _ = drive(t, m, press(tea.KeyUp, tea.ModAlt, ""))
	if !slices.Equal(queuedTexts(m.queue), []string{"a"}) {
		t.Fatalf("alt+up with a non-empty composer changed the queue to %q", queuedTexts(m.queue))
	}
	m.input.composer.SetValue("")
	m, _ = drive(t, m, press(tea.KeyUp, tea.ModAlt, ""))
	if got := m.input.composer.Value(); got != "a" || len(m.queue) != 0 {
		t.Fatalf("second alt+up moved %q; queue %q; want a and empty", got, queuedTexts(m.queue))
	}
}

func queuedTexts(queue []followup) []string {
	texts := make([]string, len(queue))
	for i, item := range queue {
		texts[i] = item.text
	}
	return texts
}

func TestAltEnterRefusesADraftThatHoldsAnImage(t *testing.T) {
	t.Parallel()
	const want = "a follow-up cannot hold an image; press Enter to send the draft or remove the image"
	tests := []struct {
		name, typed, state string
	}{
		{"text and image while a turn runs", "note ", stateRunning},
		{"image only while idle", "", stateIdle},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := imageDraftModel(t, tt.typed)
			m.thread.state = tt.state
			draft := m.input.composer.Value()
			m, _ = drive(t, m, press(tea.KeyEnter, tea.ModAlt, ""))
			if len(m.queue) != 0 {
				t.Fatalf("queue = %q, want no follow-up from a draft that holds an image", queuedTexts(m.queue))
			}
			if got := m.input.composer.Value(); got != draft || len(m.input.composer.images()) != 1 {
				t.Fatalf("draft = %q with %d images, want %q with 1 image", got, len(m.input.composer.images()), draft)
			}
			if m.notice != want {
				t.Fatalf("notice = %q, want %q", m.notice, want)
			}
			if m.thread.state != tt.state {
				t.Fatalf("state = %q, want %q", m.thread.state, tt.state)
			}
		})
	}
}

func TestFailedFollowupReturnsToQueueHead(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newModel(caller, Options{}, nil)
	m.thread.id = "t1"
	m.thread.state = stateIdle
	m.queue = []followup{{text: "/first", verbatim: true}, {text: "second"}}
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if m.thread.state != stateRunning || !slices.Equal(m.queue, []followup{{text: "second"}}) {
		t.Fatalf("Enter on an empty composer left state %q and queue %+v, want running and [second]", m.thread.state, m.queue)
	}
	m, _ = drive(t, m, resultMsg{op: "followup", text: "/first", verbatim: true, err: &rpc.RPCError{Code: -32000, Message: "refused"}})
	want := []followup{{text: "/first", verbatim: true}, {text: "second"}}
	if !slices.Equal(m.queue, want) || m.thread.state != stateFailed {
		t.Fatalf("queue %+v and state %q after the failed follow-up, want %+v and %q", m.queue, m.thread.state, want, stateFailed)
	}
	if got := m.input.composer.Value(); got != "" {
		t.Fatalf("composer after the failed follow-up = %q, want it empty", got)
	}
	if !m.noticeError || !strings.Contains(m.notice, "Follow-up failed: ") || !strings.Contains(m.notice, "refused") {
		t.Fatalf("notice = %q (error %t), want the follow-up failure with its cause", m.notice, m.noticeError)
	}
}
