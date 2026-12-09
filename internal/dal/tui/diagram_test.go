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
	"time"

	tea "charm.land/bubbletea/v2"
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

	m = rawUpdate(t, m, press('m', 0, "m"))
	imgView := m.View().Content
	if lineCount(imgView) != boxRows {
		t.Fatalf("image mode changed row count from %d to %d", boxRows, lineCount(imgView))
	}
	if !strings.Contains(imgView, "a=T,U=1,f=100,q=2,i=10000") || !strings.ContainsRune(imgView, kitty.Placeholder) {
		t.Fatalf("kitty image mode missing U=1 upload or placeholders:\n%q", imgView[:min(len(imgView), 200)])
	}

	m = rawUpdate(t, m, press('m', 0, "m"))
	requireReviewMode(t, m.View().Content, boxRows, "graph LR", "· source")

	m = rawUpdate(t, m, press('m', 0, "m"))
	requireReviewMode(t, m.View().Content, boxRows, "· box")

	m.quit()
	checkQuitEmitsKittyTeardown(t, &m)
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
	m := setupReviewDiagramModel(t, "iterm", block{text: "x -> y\n", diagram: "d2"})

	boxRows := lineCount(m.View().Content)
	m = rawUpdate(t, m, press('m', 0, "m"))
	imgView := m.View().Content
	if lineCount(imgView) != boxRows {
		t.Fatalf("iterm image mode changed row count from %d to %d", boxRows, lineCount(imgView))
	}
	if !strings.Contains(imgView, "\x1b]1337;File=name=") || !strings.Contains(imgView, ";inline=1;") {
		t.Fatalf("iterm image mode missing OSC 1337 inline sequence")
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
