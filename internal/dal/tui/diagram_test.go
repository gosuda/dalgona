package tui

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"

	"github.com/gosuda/dalgona/internal/dal/diagram"
)

var (
	diagramMu            sync.Mutex
	defaultDiagramBudget = diagramBudget
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == diagram.WorkerArgument {
		os.Exit(diagram.WorkerMain(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	diagramBudget = 30 * time.Second
	os.Exit(m.Run())
}

func TestDiagramBudgetIsTwoSeconds(t *testing.T) {
	t.Parallel()
	if defaultDiagramBudget != 2*time.Second {
		t.Fatalf("the render limit is %v, want 2s", defaultDiagramBudget)
	}
}

func renderTestBoxArt(t *testing.T, kind, source string) (string, error) {
	t.Helper()
	r := diagram.NewRenderer(diagram.Options{Timeout: diagramBudget})
	res, err := r.Render(context.Background(), diagram.Request{
		Kind:    diagram.Kind(kind),
		Source:  source,
		MaxCols: 78,
	})
	if err != nil {
		return "", err
	}
	if res.BoxErr != "" {
		return "", fmt.Errorf("%s", res.BoxErr)
	}
	return res.BoxArt, nil
}

func TestRenderDiagramMermaid(t *testing.T) {
	diagramMu.Lock()
	defer diagramMu.Unlock()
	art, err := renderTestBoxArt(t, "mermaid", "graph LR\n  a --> b\n")
	if err != nil {
		t.Fatalf("mermaid render: %v", err)
	}
	if !strings.Contains(art, "a") || !strings.Contains(art, "b") {
		t.Fatalf("mermaid art missing nodes: %q", art)
	}
}

func TestRenderDiagramD2(t *testing.T) {
	diagramMu.Lock()
	defer diagramMu.Unlock()
	art, err := renderTestBoxArt(t, "d2", "x -> y\n")
	if err != nil {
		t.Fatalf("d2 render: %v", err)
	}
	if !strings.Contains(art, "x") || !strings.Contains(art, "y") {
		t.Fatalf("d2 art missing nodes: %q", art)
	}
}

func diagramBlockMsg(t *testing.T, proto string, b block) renderedMsg {
	t.Helper()
	m := newTestModel(new(fakeCaller), Options{})
	m.screen.width, m.screen.height = 80, 24
	m.screen.imgProto = proto
	msg, ok := m.renderDiagramBlock("block:t1:a1:0", b)().(renderedMsg)
	if !ok || msg.key != "block:t1:a1:0" {
		t.Fatalf("diagram command returned %#v", msg)
	}
	return msg
}

func TestRenderDiagramBlockHeader(t *testing.T) {
	diagramMu.Lock()
	defer diagramMu.Unlock()
	lines := diagramBlockMsg(t, "", block{text: "x -> y\n", diagram: "d2"}).lines
	if len(lines) < 2 || !strings.HasPrefix(lines[0], "  diagram d2 · ") || !strings.HasSuffix(lines[0], " rows") {
		t.Fatalf("diagram header: %#v", lines[:1])
	}
}

func TestRenderDiagramBlockFailure(t *testing.T) {
	diagramMu.Lock()
	defer diagramMu.Unlock()
	lines := diagramBlockMsg(t, "", block{text: "<svg/>", diagram: "svg"}).lines
	if !strings.HasPrefix(lines[0], "  diagram svg: render failed") || !strings.HasSuffix(lines[0], "source shown") {
		t.Fatalf("failure header: %#v", lines[:1])
	}
	if lines[1] != "  <svg/>" {
		t.Fatalf("failure must show source: %#v", lines)
	}
}

func captureTerminal(t *testing.T, run func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	stdout, stderr := os.Stdout, os.Stderr
	t.Cleanup(func() {
		os.Stdout, os.Stderr = stdout, stderr
	})
	captured := make(chan string)
	go func() {
		data, _ := io.ReadAll(reader)
		captured <- string(data)
	}()
	os.Stdout, os.Stderr = writer, writer
	run()
	os.Stdout, os.Stderr = stdout, stderr
	if err := writer.Close(); err != nil {
		t.Fatalf("close pipe: %v", err)
	}
	out := <-captured
	if err := reader.Close(); err != nil {
		t.Fatalf("close reader: %v", err)
	}
	return out
}

func requireSilentRender(t *testing.T, kind, source string, fails bool) {
	t.Helper()
	var err error
	out := captureTerminal(t, func() {
		_, err = renderTestBoxArt(t, kind, source)
	})
	if (err != nil) != fails {
		t.Fatalf("%s render error = %v, want failure %v", kind, err, fails)
	}
	if out != "" {
		t.Fatalf("%s render wrote %d bytes to the terminal:\n%s", kind, len(out), out)
	}
}

func TestD2RenderWritesNothingToStdout(t *testing.T) {
	diagramMu.Lock()
	defer diagramMu.Unlock()
	var chain strings.Builder
	for i := range 10 {
		fmt.Fprintf(&chain, "n%d -> n%d: hop\n", i, i+1)
	}
	cases := []struct {
		name   string
		source string
		fails  bool
	}{
		{"small", "x -> y: hello\ny -> z: world\n", false},
		{"chain", chain.String(), false},
		{"parse error", "x -> {\n", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			requireSilentRender(t, "d2", c.source, c.fails)
		})
	}
}

func TestMermaidRenderWritesNothingToTerminal(t *testing.T) {
	diagramMu.Lock()
	defer diagramMu.Unlock()
	requireSilentRender(t, "mermaid", "graph LR\n  a --> b\n", false)
}

func setupReviewDiagramModel(t *testing.T, proto string, b block) model {
	t.Helper()
	m := newTestModel(new(fakeCaller), Options{})
	m = rawUpdate(t, m, tea.WindowSizeMsg{Width: 80, Height: 24})
	m.screen.imgProto = proto
	m.commitDiagram("diag:1", b)
	cmd := m.takeRenderCommands()
	if cmd == nil {
		t.Fatal("commitDiagram produced no command")
	}
	msg := collectRenderedMsg(cmd)
	m = rawUpdate(t, m, msg)
	m = settleFrames(m)
	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	if m.review == nil {
		t.Fatal("review did not open")
	}
	return m
}

func collectRenderedMsg(cmd tea.Cmd) renderedMsg {
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, sub := range batch {
			if got := collectRenderedMsg(sub); got.key != "" {
				return got
			}
		}
		return renderedMsg{}
	}
	r, _ := msg.(renderedMsg)
	return r
}

func requireReviewMode(t *testing.T, view string, wantRows int, markers ...string) {
	t.Helper()
	if lineCount(view) != wantRows {
		t.Fatalf("review mode changed row count from %d to %d", wantRows, lineCount(view))
	}
	plain := stripANSI(view)
	for _, want := range markers {
		if !strings.Contains(plain, want) {
			t.Fatalf("review missing %q:\n%s", want, plain)
		}
	}
}

func TestReviewCyclesDiagramModesKittyWithoutLayoutChurn(t *testing.T) {
	diagramMu.Lock()
	defer diagramMu.Unlock()
	m := setupReviewDiagramModel(t, "kitty", block{text: "graph LR\n  a --> b\n", diagram: "mermaid"})

	boxView := m.View().Content
	boxRows := lineCount(boxView)
	requireReviewMode(t, boxView, boxRows, "· box", "m mode")

	var cmd tea.Cmd
	m, cmd = updateWithCommand(t, m, press('m', 0, "m"))
	imgView := m.View().Content
	if lineCount(imgView) != boxRows {
		t.Fatalf("image mode changed row count from %d to %d", boxRows, lineCount(imgView))
	}
	if strings.Contains(imgView, "\x1b_G") {
		t.Fatalf("kitty upload leaked into View().Content:\n%q", imgView[:min(len(imgView), 200)])
	}
	if !strings.ContainsRune(imgView, kitty.Placeholder) {
		t.Fatalf("kitty image mode missing placeholders:\n%q", imgView[:min(len(imgView), 200)])
	}
	if count := kittyRawUploads(commandMsgs(cmd), "a=T,U=1,f=100,q=2,i=10000"); count != 1 {
		t.Fatalf("first image mode emitted %d kitty tea.Raw uploads, want 1", count)
	}
	for _, msg := range []tea.Msg{
		press('j', 0, "j"),
		press('k', 0, "k"),
		tea.MouseWheelMsg{Button: tea.MouseWheelDown},
		tea.MouseWheelMsg{Button: tea.MouseWheelUp},
	} {
		m, cmd = updateWithCommand(t, m, msg)
		if count := kittyRawUploads(commandMsgs(cmd), "a=T,U=1"); count != 0 {
			t.Fatalf("scroll %T re-emitted %d kitty uploads, want 0", msg, count)
		}
	}

	m = rawUpdate(t, m, press('m', 0, "m"))
	requireReviewMode(t, m.View().Content, boxRows, "graph LR", "· source")

	m = rawUpdate(t, m, press('m', 0, "m"))
	requireReviewMode(t, m.View().Content, boxRows, "· box")

	m, cmd = updateWithCommand(t, m, press('m', 0, "m"))
	if count := kittyRawUploads(commandMsgs(cmd), "a=T,U=1"); count != 0 {
		t.Fatalf("re-entering same kitty image gen emitted %d uploads, want 0", count)
	}

	m.quit()
	checkQuitEmitsKittyTeardown(t, &m)
}

func kittyRawUploads(msgs []tea.Msg, needle string) int {
	n := 0
	for _, msg := range msgs {
		if raw, ok := msg.(tea.RawMsg); ok && strings.Contains(fmt.Sprint(raw.Msg), needle) {
			n++
		}
	}
	return n
}

func TestDiagramRequestPassesConcreteDesignPalette(t *testing.T) {
	t.Parallel()
	b := block{text: "a -> b\n", diagram: "d2"}
	for _, tc := range []struct {
		setting string
		dark    bool
		want    string
	}{
		{"night", true, "night"},
		{"soft-night", true, "soft-night"},
		{"day", false, "day"},
		{"soft-day", false, "soft-day"},
		{"auto-soft", true, "soft-night"},
		{"auto-soft", false, "soft-day"},
	} {
		m := newTestModel(nil, Options{})
		m.screen.themeSetting = tc.setting
		m.screen.dark = tc.dark
		m.screen.hasDark = true
		m.screen.setTheme()
		req := m.diagramRequest(b)
		if req.Palette != tc.want {
			t.Errorf("setting %q dark=%v: Palette = %q, want %q", tc.setting, tc.dark, req.Palette, tc.want)
		}
	}
}

func checkQuitEmitsKittyTeardown(t *testing.T, m *model) {
	t.Helper()
	var emitted []string
	for len(m.out.pending) > 0 {
		chunk, ok := m.nextChunk(10)
		if !ok {
			break
		}
		emitted = append(emitted, chunk)
	}
	all := strings.Join(emitted, "\n")
	if !strings.Contains(all, "\x1b_Ga=d,d=i,i=10000,q=2\x1b\\") {
		t.Fatalf("quit output missing kitty d=i cleanup: %q", all)
	}
}

func TestReviewCyclesDiagramModesItermWithoutLayoutChurn(t *testing.T) {
	diagramMu.Lock()
	defer diagramMu.Unlock()
	rendered := diagramBlockMsg(t, "iterm", block{text: "x -> y\n", diagram: "d2"})
	if rendered.diagram == nil || !strings.Contains(rendered.diagram.itermSeq, "\x1b]1337;File=name=") {
		t.Fatalf("iterm render produced no OSC 1337 sequence: %#v", rendered.diagram)
	}
	synctest.Test(t, func(t *testing.T) {
		out := new(recordedOutput)
		run := startRecorded(80, 24, out)
		defer run.stop()
		seedItermReviewProgram(t, run, rendered)
		verifyItermWireLifecycle(t, run, out)
	})
}

func seedItermReviewProgram(t *testing.T, run *emulatedRun, rendered renderedMsg) {
	t.Helper()
	run.send(commandDone("seq 3"))
	waitModel(t, run, "initial row settled", func(m model) bool {
		return m.out.started && !m.out.settling && !m.out.printing && len(m.out.pending) == 0
	})
	run.send(func(m *model) {
		m.screen.imgProto = "iterm"
		e := newEntry(rendered.key, rendered.lines)
		e.diagram = rendered.diagram
		m.out.entries = append(m.out.entries, e)
	})
	run.send(press('o', tea.ModCtrl, ""))
	waitModel(t, run, "review opened", func(m model) bool { return m.review != nil })
	waitItermSettle()
}

func waitItermSettle() {
	time.Sleep(2 * settleDelay)
	synctest.Wait()
}

func assertItermWireCount(t *testing.T, step string, out *recordedOutput, want int) string {
	t.Helper()
	wire := out.String()
	if got := strings.Count(wire, "\x1b]1337;File="); got != want {
		t.Fatalf("%s: wire OSC 1337 count = %d, want %d", step, got, want)
	}
	return wire
}

func verifyItermWireLifecycle(t *testing.T, run *emulatedRun, out *recordedOutput) {
	t.Helper()
	boxView := run.read(func(m model) any { return m.View().Content }).(string)
	boxRows := lineCount(boxView)
	requireReviewMode(t, boxView, boxRows, "· box", "m mode")
	assertItermWireCount(t, "initial box mode", out, 0)

	run.send(press('m', 0, "m"))
	waitItermSettle()
	imgView := run.read(func(m model) any { return m.View().Content }).(string)
	if lineCount(imgView) != boxRows {
		t.Fatalf("iterm image mode changed row count from %d to %d", boxRows, lineCount(imgView))
	}
	if strings.Contains(imgView, "\x1b]1337;") {
		t.Fatalf("iterm OSC 1337 must not be embedded in View().Content")
	}
	wire := assertItermWireCount(t, "cycle to image", out, 1)
	assertItermSequencePlacedAfterFrame(t, wire)

	run.send(press('m', 0, "m"))
	waitItermSettle()
	srcView := run.read(func(m model) any { return m.View().Content }).(string)
	requireReviewMode(t, srcView, boxRows, "x -> y", "· source")
	assertItermWireCount(t, "cycle to source", out, 1)

	run.send(press('m', 0, "m"))
	waitItermSettle()
	assertItermWireCount(t, "cycle to box", out, 1)

	run.send(press('m', 0, "m"))
	waitItermSettle()
	assertItermWireCount(t, "cycle back to image", out, 2)

	verifyItermTransitions(t, run, out)
}

func verifyItermTransitions(t *testing.T, run *emulatedRun, out *recordedOutput) {
	t.Helper()
	run.send(tea.WindowSizeMsg{Width: 40, Height: 12})
	waitItermSettle()
	assertItermWireCount(t, "resize in image mode", out, 3)

	run.send(press('[', 0, "["))
	waitItermSettle()
	assertItermWireCount(t, "switch away from image entry", out, 3)

	run.send(press(']', 0, "]"))
	waitItermSettle()
	assertItermWireCount(t, "switch back to image entry", out, 4)

	run.send(press(tea.KeyEscape, 0, ""))
	waitModel(t, run, "review closed", func(m model) bool { return m.review == nil })
	waitItermSettle()
	assertItermWireCount(t, "close review", out, 4)

	run.send(press('o', tea.ModCtrl, ""))
	waitModel(t, run, "review reopened", func(m model) bool { return m.review != nil })
	waitItermSettle()
	wire := assertItermWireCount(t, "reopen review directly in image mode", out, 5)
	run.send(press(tea.KeyEscape, 0, ""))
	waitModel(t, run, "review closed again", func(m model) bool { return m.review == nil })
	waitItermSettle()
	run.stop()
	assertNoItermOutsideAltScreen(t, wire)
}

func assertItermSequencePlacedAfterFrame(t *testing.T, wire string) {
	t.Helper()
	enterIdx := strings.Index(wire, "\x1b[?1049h")
	placed := ansi.SaveCursor + "\x1b[2;1H\x1b]1337;File="
	oscIdx := strings.Index(wire, placed)
	if enterIdx < 0 || oscIdx < 0 || oscIdx < enterIdx {
		t.Fatalf("OSC 1337 not placed inside alt screen: enter=%d osc=%d", enterIdx, oscIdx)
	}
	if !strings.Contains(wire[oscIdx:], ";inline=1;") || !strings.HasSuffix(wire, "\a"+ansi.RestoreCursor) {
		t.Fatalf("OSC 1337 tail missing inline flag or overwritten after paint: tail=%q", wire[max(0, len(wire)-40):])
	}
}

func assertNoItermOutsideAltScreen(t *testing.T, wire string) {
	t.Helper()
	rest := wire
	for {
		before, afterEnter, found := strings.Cut(rest, "\x1b[?1049h")
		if strings.Contains(before, "\x1b]1337;") {
			t.Fatalf("OSC 1337 emitted outside alternate screen")
		}
		if !found {
			return
		}
		_, afterLeave, closed := strings.Cut(afterEnter, "\x1b[?1049l")
		if !closed {
			return
		}
		rest = afterLeave
	}
}

func TestReviewItermRapidModeLeaveEmitsNothing(t *testing.T) {
	diagramMu.Lock()
	defer diagramMu.Unlock()
	rendered := diagramBlockMsg(t, "iterm", block{text: "x -> y\n", diagram: "d2"})
	synctest.Test(t, func(t *testing.T) {
		out := new(recordedOutput)
		run := startRecorded(80, 24, out)
		defer run.stop()
		seedItermReviewProgram(t, run, rendered)
		run.send(press('m', 0, "m"))
		run.send(press('m', 0, "m"))
		waitItermSettle()
		assertItermWireCount(t, "rapid image->source leave", out, 0)
	})
}

func TestMachineModelForwardsItermRawMsgUnscoped(t *testing.T) {
	diagramMu.Lock()
	defer diagramMu.Unlock()
	rendered := diagramBlockMsg(t, "iterm", block{text: "x -> y\n", diagram: "d2"})
	set := testMachineCatalog{endpoints: []Machine{{ID: "local", Label: "Local", Kind: "local", Phase: "connected"}}}
	mm, err := newMachineModel(set, Options{}, nil)
	if err != nil {
		t.Fatalf("newMachineModel: %v", err)
	}
	mm.active.model.out.started = true
	mm.active.model.screen.width, mm.active.model.screen.height = 80, 24
	mm.active.model.screen.imgProto = "iterm"
	e := newEntry(rendered.key, rendered.lines)
	e.diagram = rendered.diagram
	mm.active.model.out.entries = append(mm.active.model.out.entries, e)
	_, _ = mm.Update(press('o', tea.ModCtrl, ""))
	_, _ = mm.Update(press('m', 0, "m"))
	gen := mm.active.model.review.itermGen
	_, cmd := mm.Update(reviewImageMsg{gen: gen})
	if !hasItermRawMsg(commandMsgs(cmd)) {
		t.Fatalf("machineModel did not emit unscoped tea.RawMsg with OSC 1337")
	}
}

func hasItermRawMsg(msgs []tea.Msg) bool {
	for _, msg := range msgs {
		if raw, ok := msg.(tea.RawMsg); ok && strings.Contains(fmt.Sprint(raw.Msg), "\x1b]1337;File=") {
			return true
		}
	}
	return false
}

func TestFitAndPositionReviewIterm(t *testing.T) {
	t.Parallel()
	seq := "\x1b]1337;File=name=ZGlhZ3JhbS5wbmc=;size=4;inline=1;preserveAspectRatio=1;width=60;height=20:AAAA\a"
	if got := fitItermSequence(seq, 80, 24); got != seq {
		t.Fatalf("fitItermSequence altered fitting sequence: %q", got)
	}
	clamped := fitItermSequence(seq, 40, 9)
	if !strings.Contains(clamped, ";width=40;height=9:AAAA\a") {
		t.Fatalf("fitItermSequence did not clamp dimensions: %q", clamped)
	}
	if got := positionReviewIterm(clamped, 24); !strings.HasPrefix(got, ansi.SaveCursor+"\x1b[2;1H") {
		t.Fatalf("headed review should place at row 2: %q", got)
	}
	if got := positionReviewIterm(clamped, 2); !strings.HasPrefix(got, ansi.SaveCursor+"\x1b[1;1H") {
		t.Fatalf("headless review should place at row 1: %q", got)
	}
}

func TestDiagramCacheHitsOnRepeatedFence(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	m := newTestModel(new(fakeCaller), Options{})
	m.screen.width, m.screen.height = 80, 24
	m.out.draw = func(_ context.Context, _, source string) (string, error) {
		calls.Add(1)
		return "CACHED-" + strings.TrimSpace(source), nil
	}
	b := block{text: "x -> y\n", diagram: "d2"}
	_ = m.renderDiagramBlock("k1", b)()
	_ = m.renderDiagramBlock("k2", b)()
	if got := calls.Load(); got != 1 {
		t.Fatalf("identical diagram fence ran renderer %d times, want 1 (LRU cache hit)", got)
	}
}
