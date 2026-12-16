package tui

import (
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
)

func motionTickAfter(t *testing.T, cmd tea.Cmd, delay time.Duration) spinner.TickMsg {
	t.Helper()
	start := time.Now()
	var tick spinner.TickMsg
	count := 0
	for _, msg := range commandMsgs(cmd) {
		if frame, ok := msg.(spinner.TickMsg); ok {
			tick = frame
			count++
		}
	}
	if elapsed := time.Since(start); count != 1 || elapsed != delay {
		t.Fatalf("got %d clock ticks after %v, want one after %v", count, elapsed, delay)
	}
	return tick
}

func TestMotionWorkingClockChangesOnlyWithVisibleFrames(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := runningModel(nil)
		m.applyEnvMsg(tea.EnvMsg{"NO_MOTION=", "DAL_NO_MOTION="})
		m.applySettings(&settingsReply{Settings: []settingValue{{Key: "icons", Value: "ascii"}}})
		first := motionTickAfter(t, m.scheduleTick(), 500*time.Millisecond)
		next := m.updateTick(first)
		if m.updateTick(first) != nil {
			t.Fatal("replaying the initial tick started a second chain")
		}
		assertContains(t, stripANSI(m.liveRow()), "o Working")
		m.applyEnvMsg(tea.EnvMsg{"TERM=linux", "NO_COLOR=1"})
		m.applySettings(&settingsReply{Settings: []settingValue{{Key: "icons", Value: "nerd"}}})
		if m.scheduleTick() != nil || m.screen.spin.View() != "o" {
			t.Fatal("a masked profile change restarted the ASCII phase")
		}
		next = m.updateTick(motionTickAfter(t, next, 500*time.Millisecond))
		assertContains(t, stripANSI(m.liveRow()), "* Working")
		m.applyEnvMsg(tea.EnvMsg{"LANG=C.UTF-8"})
		replacement := m.scheduleTick()
		if m.updateTick(motionTickAfter(t, next, 500*time.Millisecond)) != nil {
			t.Fatal("old ASCII clock survived the profile change")
		}
		assertContains(t, stripANSI(m.liveRow()), "▪ Working")
		m.updateTick(motionTickAfter(t, replacement, 0))
		assertContains(t, stripANSI(m.liveRow()), "▫ Working")
	})
}

func TestMotionLivePreviewReplacesClockAndEscRestoresIt(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := openSettingsPanel(t, newTestModel(new(fakeCaller), Options{}), "auto")
		m = focusSettingRow(t, m, "reduce_motion")
		m.thread.id, m.thread.state = "t1", stateRunning
		old := m.scheduleTick()
		m, preview := drive(t, m, press(tea.KeySpace, 0, " "))
		stale := motionTickAfter(t, old, 500*time.Millisecond)
		if m.updateTick(stale) != nil {
			t.Fatal("old working clock survived Reduce motion preview")
		}
		next := m.updateTick(motionTickAfter(t, preview, 500*time.Millisecond))
		assertContains(t, stripANSI(m.liveRow()), "▪ Working")
		m = pressKeys(t, m, press(tea.KeyEscape, 0, ""))
		if m.updateTick(motionTickAfter(t, next, time.Second)) != nil || !m.screen.motion {
			t.Fatal("Esc kept the preview clock")
		}
		assertContains(t, stripANSI(m.liveRow()), "▪ Working")
	})
}

func TestMotionSettingsRoundTripFromLegacyList(t *testing.T) {
	t.Parallel()
	for _, product := range []string{"dal", "dalgona"} {
		t.Run(product, func(t *testing.T) {
			t.Parallel()
			caller := new(settingsReadsCaller)
			caller.version = "first"
			caller.values = []settingValue{{Key: "notifications", Value: false}}
			m := newTestModel(caller, Options{})
			m.conn.product = product
			m = openSettingsPanel(t, m, "auto")
			m = previewQuietASCII(t, m)
			m, save := drive(t, m, press(tea.KeyEnter, 0, ""))
			m = runPickCommand(t, m, save)
			want := []settingEdit{
				{KeyPath: "icons", Value: "ascii", MergeStrategy: "replace"},
				{KeyPath: "reduce_motion", Value: true, MergeStrategy: "replace"},
			}
			edits := batchEdits(&caller.fakeCaller)
			if m.settings != nil || caller.version != "first+" || !reflect.DeepEqual(edits, want) {
				t.Fatalf("save at %q: got %#v, want %#v", caller.version, edits, want)
			}
			for _, edit := range edits {
				caller.values = append(caller.values, settingValue{Key: edit.KeyPath, Value: edit.Value})
			}
			fresh := newTestModel(caller, Options{})
			fresh.conn.product = product
			read := fresh.readSettings()
			fresh = runPickCommand(t, fresh, read)
			if fresh.screen.motion || fresh.screen.notifications || fresh.screen.spin.View() != "*" {
				t.Fatalf("saved settings lost on startup: %v", fresh.savedSettings())
			}
		})
	}
}

func previewQuietASCII(t *testing.T, m model) model {
	t.Helper()
	m = focusSettingRow(t, m, "icons")
	m = pressKeys(t, m, press(tea.KeyLeft, 0, ""))
	if m.screen.spin.View() != "*" || !m.screen.motion {
		t.Fatal("choosing ASCII must change the mark, not the motion preference")
	}
	m = focusSettingRow(t, m, "notifications")
	m = pressKeys(t, m, press(tea.KeyDown, 0, ""), press(tea.KeyDown, 0, ""))
	if m.focusedRow().key != "reduce_motion" || m.settings.preview["reduce_motion"] != "off" {
		t.Fatalf("last row after Notifications: %q, want Reduce motion off", m.focusedRow().key)
	}
	m = pressKeys(t, m, press(tea.KeySpace, 0, " "))
	if m.screen.motion || len(m.panelLines()) != 17 {
		t.Fatal("motion preview did not apply in the fixed settings viewport")
	}
	assertContains(t, dockText(m), "Notifications", "Reduce motion*", "on", "Esc close")
	return m
}

func TestMotionConflictPreservesPreviewUntilCancel(t *testing.T) {
	t.Parallel()
	for _, product := range []string{"dal", "dalgona"} {
		caller := &versionedSettingsCaller{version: "first"}
		m := newTestModel(caller, Options{})
		m.conn.product = product
		m = previewQuietASCII(t, openSettingsPanel(t, m, "auto"))
		caller.version = "second"
		caller.values = []settingValue{{Key: "reduce_motion", Value: false}, {Key: "icons", Value: "nerd"}, {Key: "notifications", Value: false}}
		m, save := drive(t, m, press(tea.KeyEnter, 0, ""))
		m = runPickCommand(t, m, save)
		if m.screen.motion || m.screen.spin.View() != "*" || m.screen.notifications {
			t.Fatalf("%s conflict lost the local preview or ignored the remote notification change", product)
		}
		assertContains(t, stripANSI(m.liveText()), "Review your edits")
		m = pressKeys(t, m, press(tea.KeyEscape, 0, ""))
		if !m.screen.motion || !m.iconSet().nerd || m.screen.spin.View() != "▪" || saveCalls(&caller.fakeCaller) != 1 {
			t.Fatalf("%s Esc did not restore the new remote state without resubmitting", product)
		}
	}
}

func TestMotionSettingsLegendFitsAndHonoursASCII(t *testing.T) {
	t.Parallel()
	for _, width := range []int{40, 60, 80, 120} {
		m := openSettingsPanel(t, newTestModel(new(fakeCaller), Options{}), "auto")
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: 24})
		m = focusSettingRow(t, m, "icons")
		assertFrame(t, m.dockLines(), width, 24)
		assertContains(t, dockText(m), "Unicode", "Nerd", "ASCII", "⣀ ⣤ ⣶ ⣿", "\ue391 25%", "1 2 3 4", "? A !", "R W X")
		m = pressKeys(t, m, press(tea.KeyLeft, 0, ""))
		assertASCIILegend(t, m)
		m, _ = drive(t, m, tea.EnvMsg{"LC_ALL=C"})
		m = pressKeys(t, m, press(tea.KeyLeft, 0, ""))
		assertASCIILegend(t, m)
		m, _ = drive(t, m, tea.WindowSizeMsg{Width: width, Height: 12})
		m = focusSettingRow(t, m, "reduce_motion")
		assertContains(t, dockText(m), "Notifications", "Reduce motion", "Esc close")
	}
}

func assertASCIILegend(t *testing.T, m model) {
	t.Helper()
	lines := m.panelLines()
	assertFrame(t, lines, m.screen.width, m.screen.height)
	text := stripANSI(strings.Join(lines, "\n"))
	assertContains(t, text, "ASCII", "1 2 3 4", "? A !", "R W X", "+N", "25%")
	if utf8.RuneCountInString(text) != len(text) || strings.Contains(text, "Unicode") || strings.Contains(text, "Nerd") {
		t.Fatalf("non-ASCII examples or chrome at %d columns:\n%s", m.screen.width, text)
	}
}

func TestMotionMachineSwitchKeepsLocalChoicesAndSharedOverrides(t *testing.T) {
	t.Parallel()
	first, second := Machine{ID: "first"}, Machine{ID: "second"}
	mm, err := newMachineModel(testMachineCatalog{endpoints: []Machine{first, second}}, Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	from := &mm.active.model
	from.applySettings(&settingsReply{Settings: []settingValue{{Key: "reduce_motion", Value: true}, {Key: "icons", Value: "ascii"}}})
	to := &mm.session(second).model
	to.thread.state = stateRunning
	to.applySettings(&settingsReply{Settings: []settingValue{{Key: "reduce_motion", Value: false}, {Key: "icons", Value: "nerd"}}})
	mm.selectMachine(second)
	if !to.screen.motion || to.screen.spin.View() != "▪" || !to.iconSet().nerd {
		t.Fatal("the first machine's preferences replaced the second machine's")
	}
	to.applyEnvMsg(tea.EnvMsg{"TERM=linux", "NO_MOTION=1"})
	copyTerminal(from, to)
	from.applySettings(&settingsReply{Settings: []settingValue{{Key: "reduce_motion", Value: false}, {Key: "icons", Value: "unicode"}}})
	if from.screen.motion || from.screen.spin.View() != "*" {
		t.Fatal("machine change lost terminal overrides")
	}
	from.applyEnvMsg(tea.EnvMsg{"TERM=xterm", "LANG=C.UTF-8"})
	if !from.screen.motion || from.screen.spin.View() != "▪" {
		t.Fatal("clearing overrides did not restore the machine's preferences")
	}
}

func TestMotionQueuedDeadlineTicksWithoutStartingOrAnsweringTurn(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := newTestModel(nil, Options{})
		answer := make(chan requestAnswer, 1)
		m.approvals = []approval{{threadID: "other"}, {threadID: "queued", answer: answer, deadline: time.Now().Add(2 * time.Second)}}
		cmd := m.scheduleTick()
		for range 2 {
			cmd = m.updateTick(motionTickAfter(t, cmd, time.Second))
		}
		if cmd != nil || m.scheduleTick() != nil || m.turnLive() || len(m.approvals) != 2 || len(answer) != 0 {
			t.Fatal("an expired queued offer kept ticking, changed the turn or caused a decision")
		}
		m.approvals[1].deadline = time.Now().Add(time.Minute)
		old := m.scheduleTick()
		m.approvals = m.approvals[:1]
		if m.scheduleTick() != nil || m.updateTick(motionTickAfter(t, old, time.Second)) != nil {
			t.Fatal("a resolved offer left an orphan clock")
		}
	})
}

func TestMotionLegacyReadStartsEligibleAutoProbe(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	env := m.applyEnvMsg(tea.EnvMsg{"KITTY_WINDOW_ID=1"})
	legacy := m.applySettings(&settingsReply{Settings: []settingValue{{Key: "approval", Value: "ask"}}})
	if kittyQueryCount(env, legacy) != 1 || !m.screen.motion {
		t.Fatal("legacy settings did not use auto icons and full motion")
	}
}

func TestMotionSettingOverrideNeverChangesSavedValue(t *testing.T) {
	t.Parallel()
	caller := &versionedSettingsCaller{version: "before", values: []settingValue{{Key: "reduce_motion", Value: true}}}
	m := newTestModel(caller, Options{})
	m.applyEnvMsg(tea.EnvMsg{"NO_MOTION=1"})
	m = focusSettingRow(t, openSettingsPanel(t, m, "auto"), "reduce_motion")
	m = pressKeys(t, m, press(tea.KeyLeft, 0, ""))
	if m.screen.motion || m.settings.preview["reduce_motion"] != "off" {
		t.Fatal("environment override leaked into the preview or was ignored")
	}
	m, save := drive(t, m, press(tea.KeyEnter, 0, ""))
	m = runPickCommand(t, m, save)
	want := []settingEdit{{KeyPath: "reduce_motion", Value: false, MergeStrategy: "replace"}}
	if got := batchEdits(&caller.fakeCaller); !reflect.DeepEqual(got, want) || m.screen.motion {
		t.Fatalf("environment changed the saved setting: %#v", got)
	}
	m.applyEnvMsg(tea.EnvMsg{})
	if !m.screen.motion {
		t.Fatal("the saved off value was lost under the environment override")
	}
}

func TestMotionASCIIChromePreservesAuthoredText(t *testing.T) {
	t.Parallel()
	const authored = "a · 文↑"
	m := newTestModel(new(fakeCaller), Options{})
	m.applyEnvMsg(tea.EnvMsg{"TERM=dumb"})
	m.conn.product, m.conn.version, m.conn.opts.Cwd = "dal", "1", "/work"
	m.thread.title, m.thread.id = authored, "t1"
	m.thread.cwd = "/work"
	assertContains(t, stripANSI(m.welcomeLines(authored)[0]), "1 : "+authored+" : /work")
	assertContains(t, m.threadSeparator(), "-- "+authored+" --")
	assertContains(t, m.exitLine(), authored+" saved : resume with dal --resume t1")
	m = focusSettingRow(t, openSettingsPanel(t, m, "auto"), sandboxRootsKey)
	m, _ = drive(t, m, tea.PasteMsg{Content: authored + "\n/b"})
	roots := m.writableRootsValue()
	if !strings.Contains(roots, authored) || !strings.Contains(roots, "/b") {
		t.Fatalf("root text changed: %q", roots)
	}
	rest := strings.Replace(roots, authored, "", 1)
	if utf8.RuneCountInString(rest) != len(rest) {
		t.Fatalf("non-ASCII field chrome: %q", rest)
	}
}
