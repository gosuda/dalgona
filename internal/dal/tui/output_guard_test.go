package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

type testMachineCatalog struct {
	localCatalog
	endpoints []Machine
}

func (c testMachineCatalog) Endpoints() []Machine {
	return c.endpoints
}

func TestGuardInlineOutputKeepsStyledFramesWithoutAllocating(t *testing.T) {
	frame := strings.Repeat("\x1b[1;31mWorker 한글\x1b[0m \x1b[2;70Hrunning\n", 16)
	allocs := testing.AllocsPerRun(100, func() {
		if guardInlineOutput(frame) != frame {
			t.Fatal("guard changed a permitted frame")
		}
	})
	if allocs != 0 {
		t.Fatalf("guard allocated %.0f times for a permitted frame", allocs)
	}
}

func TestGuardInlineOutputStripsClearsAndKeepsSGRAndMarks(t *testing.T) {
	t.Parallel()
	in := "\x1b[1;31mok\x1b[0m\x1b[2J\x1b[3J\x1bc\x1b[H\x1b[0H\x1b[0;0H\x1b[0;1H\x1b[1;0H\x1b[0;H\x1b[;0H\x1b[1;1H\x1b[0;0f\x1b[1;1f\x1b[?1049h\x1b[?1049l\x1b]8;;https://example.com\x07link\x1b]8;;\x07\x1b[s\x1b[2;70H\x1b[1;2H\x1b[10;1H\x1b[u"
	got := guardInlineOutput(in)
	for _, bad := range []string{"\x1b[2J", "\x1b[3J", "\x1bc", "\x1b[H", "\x1b[0H", "\x1b[0;0H", "\x1b[0;1H", "\x1b[1;0H", "\x1b[0;H", "\x1b[;0H", "\x1b[1;1H", "\x1b[0;0f", "\x1b[1;1f", "\x1b[?1049h", "\x1b[?1049l"} {
		if strings.Contains(got, bad) {
			t.Fatalf("guardInlineOutput kept %q in %q", bad, got)
		}
	}
	for _, keep := range []string{"\x1b[1;31mok\x1b[0m", "\x1b]8;;https://example.com\x07link\x1b]8;;\x07", "\x1b[s\x1b[2;70H\x1b[1;2H\x1b[10;1H\x1b[u"} {
		if !strings.Contains(got, keep) {
			t.Fatalf("guardInlineOutput dropped %q from %q", keep, got)
		}
	}
}

func TestResizeDuringPrintPreservesFrameGuards(t *testing.T) {
	t.Parallel()
	t.Run("before first print keeps empty frozen frame", func(t *testing.T) {
		t.Parallel()
		m := newTestModel(nil, Options{})
		m.out.started = false
		m.out.printing = true
		m.out.frozen = tea.NewView("")
		m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 90, Height: 24})
		if m.out.frozen.Content != "" {
			t.Fatalf("resize before start populated frozen content %q", m.out.frozen.Content)
		}
	})
	t.Run("altscreen review keeps altscreen while printing", func(t *testing.T) {
		t.Parallel()
		m := reviewModel(t, 80, 3)
		m, _ = drive(t, m, press('o', tea.ModCtrl, ""))
		m.out.printing = true
		m.out.frozen = m.rawFrame()
		m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
		if !m.out.frozen.AltScreen {
			t.Fatal("resize during print dropped AltScreen from frozen review frame")
		}
	})
	t.Run("leaving keeps idle leaving view while printing", func(t *testing.T) {
		t.Parallel()
		m := newTestModel(nil, Options{})
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
		m.out.started = true
		m.leaving = true
		m.out.printing = true
		m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 90, Height: 24})
		if m.out.frozen.ProgramStatus == nil || m.out.frozen.ProgramStatus.State != tea.ProgramStateIdle {
			t.Fatalf("resize while leaving lost ProgramStateIdle on frozen frame: %#v", m.out.frozen)
		}
	})
	t.Run("caret landing preserved on frozen frame resize", func(t *testing.T) {
		t.Parallel()
		m := newTestModel(nil, Options{})
		m.out.started = true
		m.out.printing = true
		m.out.anchor = &dockAnchor{landing: true}
		m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
		if m.out.frozen.Cursor != nil {
			t.Fatalf("caret landing must stay hidden on frozen resize, got %#v", m.out.frozen.Cursor)
		}
	})
}

func TestFinishedRowsStayImmutableAfterEndedTurn(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m, _ = drive(t, m, newNotification("thread/started", []byte(`{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"idle"},"turns":[]}}`)))
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	m, _ = drive(t, m, newNotification("item/started", []byte(`{"threadId":"t1","turnId":"turn-1","startedAtMs":1,"item":{"type":"agentMessage","id":"a1","text":""}}`)))
	m, _ = drive(t, m, newNotification("item/completed", []byte(`{"threadId":"t1","turnId":"turn-1","completedAtMs":2,"item":{"type":"agentMessage","id":"a1","text":"final answer"}}`)))
	m, _ = drive(t, m, newNotification("turn/completed", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"completed"}}`)))
	snapshot := slices.Clone(m.out.entries)

	late := []notificationMsg{
		newNotification("item/started", []byte(`{"threadId":"t1","turnId":"turn-1","startedAtMs":3,"item":{"type":"commandExecution","id":"c9","command":"ls","commandActions":[],"cwd":"/work","status":"inProgress","aggregatedOutput":null}}`)),
		newNotification("item/agentMessage/delta", []byte(`{"threadId":"t1","turnId":"turn-1","itemId":"a1","delta":"mutated"}`)),
		newNotification("item/completed", []byte(`{"threadId":"t1","turnId":"turn-1","completedAtMs":4,"item":{"type":"commandExecution","id":"c9","command":"ls","commandActions":[],"cwd":"/work","status":"completed","aggregatedOutput":"row","exitCode":0}}`)),
		newNotification("turn/plan/updated", []byte(`{"threadId":"t1","turnId":"turn-1","plan":[{"step":"late","status":"pending"}]}`)),
	}
	for _, msg := range late {
		m, _ = drive(t, m, msg)
	}
	if m.notice != "" {
		t.Fatalf("late ended-turn messages raised unexpected notice: %q", m.notice)
	}
	if !slices.Equal(snapshot, m.out.entries) || len(m.live.items) != 0 || m.live.plan != nil {
		t.Fatalf("ended-turn messages mutated committed rows or live state: entries %d->%d, live %d", len(snapshot), len(m.out.entries), len(m.live.items))
	}
}

func TestGuardCommitClonesAndDeduplicatesRows(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	callerSlice := []string{"row \x1b[2Jclean\nmore"}
	m.guardCommit("alias:1", callerSlice)
	callerSlice[0] = "corrupted"
	lastPending := m.out.pending[len(m.out.pending)-1].text
	if lastPending != "row clean more" {
		t.Fatalf("committed row mutated or unguarded: %q", lastPending)
	}
	count := len(m.out.entries)
	m.guardCommit("alias:1", []string{"replacement"})
	if len(m.out.entries) != count {
		t.Fatalf("duplicate key overwrote committed entries: %d -> %d", count, len(m.out.entries))
	}
}

func TestDockHeightFixedAcrossTicksAndMachineSwitchBannerGuarded(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m, _ = drive(t, m, newNotification("thread/started", []byte(`{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"idle"},"turns":[]}}`)))
	m, _ = drive(t, m, newNotification("turn/started", []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)))
	wantRows := len(strings.Split(m.View().Content, "\n"))
	for range 4 {
		m, _ = drive(t, m, m.screen.spin.Tick())
		m, _ = drive(t, m, newNotification("turn/plan/updated", []byte(`{"threadId":"t1","turnId":"turn-1","plan":[{"step":"s1\x1b[2J\nnext","status":"inProgress"}]}`)))
		if got := len(strings.Split(m.View().Content, "\n")); got != wantRows {
			t.Fatalf("dock height drifted from %d to %d", wantRows, got)
		}
	}

	first := Machine{ID: "m1", Label: "box1"}
	second := Machine{ID: "m2", Label: "evil\x1b[2J\x1b[H\nbox2"}
	mm, err := newMachineModel(testMachineCatalog{endpoints: []Machine{first, second}}, Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	mm.selectMachine(second)
	pending := strings.Join(pendingText(mm.active.model.out.pending), "\n")
	if strings.Contains(pending, "\x1b[2J") || strings.Contains(pending, "\x1b[H") || strings.Count(pending, "\n") != 0 {
		t.Fatalf("machine switch banner leaked unsafe escapes or newline: %q", pending)
	}
}
