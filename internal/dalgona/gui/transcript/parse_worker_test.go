//go:build gui

package transcript

import (
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const parseWait = time.Minute

func largeMarkdown(size int) string {
	var b strings.Builder
	for i := 0; b.Len() < size; i++ {
		b.WriteString("## Section " + strconv.Itoa(i) + "\n\nThe **step** explains [the change](https://example.com) in prose.\n\n")
	}
	return b.String()
}

func largeCode(lines int) string {
	var b strings.Builder
	b.WriteString("Intro\n\n```go\n")
	for i := range lines {
		b.WriteString("line " + strconv.Itoa(i) + "\n")
	}
	return b.String()
}

func parsePane() (*pane, *row) {
	key := state.ThreadKey{Endpoint: "local", Thread: "t1"}
	p := newPane(key)
	return p, p.row(identity(key, "u1", "a1"), synthNone)
}

func showMarkdown(p *pane, r *row, source string, open bool) {
	r.sheet = sheet{format: document.FormatMarkdown, source: source, open: open}
	p.reconcile([]*row{r})
}

func waitParse(t *testing.T, j *document.Job) {
	t.Helper()
	select {
	case <-j.Done():
	case <-time.After(parseWait):
		t.Fatal("the parse did not finish")
	}
}

func settleParse(t *testing.T, p *pane, r *row) {
	t.Helper()
	for r.parse != nil {
		waitParse(t, r.parse)
		p.reconcile([]*row{r})
	}
}

func TestSmallMarkdownParsesInTheFrame(t *testing.T) {
	p, r := parsePane()
	showMarkdown(p, r, "# Title\n\nfirst", true)
	if r.parse != nil || r.doc.Placeholder() || r.doc.Block(0).Kind != document.KindHeading {
		t.Fatalf("small message left the frame: parse %v placeholder %v", r.parse, r.doc.Placeholder())
	}
	showMarkdown(p, r, "# Title\n\nfirst and more", true)
	showMarkdown(p, r, "# Title\n\nfirst and more", false)
	if r.parse != nil || r.doc.Source() != "# Title\n\nfirst and more" || r.doc.Open() || r.doc.Revision() != 3 {
		t.Fatalf("small append and close gave revision %d source %q open %v parse %v", r.doc.Revision(), r.doc.Source(), r.doc.Open(), r.parse)
	}
}

func positionIn(t *testing.T, d *document.Document, needle string, affinity document.Affinity) document.Position {
	t.Helper()
	at, err := d.Position(strings.Index(d.Source(), needle), affinity)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func TestPlaceholderHoldsSelectionAndAnchorUntilTheParseLands(t *testing.T) {
	var woken atomic.Int32
	p, r := parsePane()
	p.wake = func() { woken.Add(1) }
	source := largeMarkdown(64 << 10)
	showMarkdown(p, r, source, false)
	if r.parse == nil || !r.doc.Placeholder() || len(p.order) != 1 || r.doc.Block(0).Projection.Text != source {
		t.Fatalf("large message shows placeholder %v with %d rows in order, want its source as plain rows", r.doc.Placeholder(), len(p.order))
	}
	selection := document.Selection{Anchor: positionIn(t, r.doc, "Section 3", document.After), Focus: positionIn(t, r.doc, "Section 9", document.Before)}
	p.sel.Selection, p.sel.Selected = selection, true
	p.sel.Anchor, p.sel.Anchored = document.Anchor{Position: selection.Focus, Displacement: 4}, true
	redraws := waitRedraws(&woken, 1)
	settleParse(t, p, r)
	if r.doc.Placeholder() || r.doc.Block(0).Kind != document.KindHeading || redraws != 1 || woken.Load() != 1 {
		t.Fatalf("parsed message starts with %v, placeholder %v, after %d redraws", r.doc.Block(0).Kind, r.doc.Placeholder(), woken.Load())
	}
	checkHeld(t, p, selection)
}

func waitRedraws(n *atomic.Int32, want int32) int32 {
	deadline := time.Now().Add(time.Minute)
	for n.Load() < want && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	return n.Load()
}

func checkHeld(t *testing.T, p *pane, want document.Selection) {
	t.Helper()
	got := p.sel.Selection
	if !p.sel.Selected || got.Anchor.Offset != want.Anchor.Offset || got.Focus.Offset != want.Focus.Offset {
		t.Fatalf("selection moved to %+v when the parse landed, want %+v", got, want)
	}
	if !p.sel.Anchored || p.sel.Anchor.Position.Offset != want.Focus.Offset || p.sel.Anchor.Displacement != 4 {
		t.Fatalf("scroll anchor moved to %+v when the parse landed", p.sel.Anchor)
	}
}

func TestStaleParseNeverInstalls(t *testing.T) {
	p, r := parsePane()
	showMarkdown(p, r, largeMarkdown(64<<10), false)
	stale := r.parse
	r.parse = nil
	showMarkdown(p, r, "short reply", false)
	current := r.doc
	r.parse = stale
	waitParse(t, stale)
	p.reconcile([]*row{r})
	if r.doc != current || r.parse != nil || r.doc.Source() != "short reply" {
		t.Fatalf("a parse of an older revision installed %q", r.doc.Source()[:min(len(r.doc.Source()), 40)])
	}
	showMarkdown(p, r, largeMarkdown(64<<10), false)
	preempted := r.parse
	showMarkdown(p, r, "final", false)
	waitParse(t, preempted)
	p.reconcile([]*row{r})
	if r.parse != nil || r.doc.Source() != "final" || r.doc.Placeholder() {
		t.Fatalf("source shown %q after a small reply superseded a running parse", r.doc.Source()[:min(len(r.doc.Source()), 40)])
	}
}

func TestNewerSourceSupersedesTheWaitingSource(t *testing.T) {
	p, r := parsePane()
	first := largeCode(100_000)
	showMarkdown(p, r, first, true)
	running, shown := r.parse, r.doc
	if running == nil || shown.Revision() != 1 {
		t.Fatalf("large stream started at revision %d with parse %v", shown.Revision(), running)
	}
	for _, next := range []string{first + "a\n", first + "a\nb\n"} {
		showMarkdown(p, r, next, true)
		checkWaiting(t, r, running, shown)
	}
	settleParse(t, p, r)
	if r.doc.Source() != first+"a\nb\n" || r.doc.Revision() != 3 {
		t.Fatalf("stream settled at revision %d, want one parse of the first and one of the newest source", r.doc.Revision())
	}
	if last := r.doc.Block(r.doc.Len() - 1); last.Kind != document.KindCode || len(last.Rows) != 100_002 {
		t.Fatalf("streamed code block is a %v block of %d rows", last.Kind, len(last.Rows))
	}
}

func checkWaiting(t *testing.T, r *row, running *document.Job, shown *document.Document) {
	t.Helper()
	if _, done := running.Result(); !done && (r.parse != running || r.doc != shown) {
		t.Fatal("a newer source started a second parse or replaced the shown revision while one ran")
	}
}

func TestClosedTranscriptLeavesNoParse(t *testing.T) {
	before := runtime.NumGoroutine()
	tr := New(Deps{})
	key := state.ThreadKey{Endpoint: "local", Thread: "t1"}
	p := tr.paneFor(key)
	r := p.row(identity(key, "u1", "a1"), synthNone)
	showMarkdown(p, r, largeMarkdown(256<<10), false)
	evicted := p.row(identity(key, "u1", "a2"), synthNone)
	evicted.sheet = sheet{format: document.FormatMarkdown, source: largeMarkdown(256 << 10)}
	p.reconcile([]*row{r, evicted})
	jobs := []*document.Job{r.parse, evicted.parse}
	if jobs[0] == nil || jobs[1] == nil {
		t.Fatal("large messages did not start parses")
	}
	p.discardSource(evicted, tr.loader)
	tr.Close()
	if r.parse != nil || evicted.parse != nil {
		t.Fatal("closing kept a parse on a row")
	}
	for _, j := range jobs {
		waitParse(t, j)
	}
	deadline := time.Now().Add(parseWait)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before {
		t.Fatalf("%d goroutines remain after close, want at most %d", after, before)
	}
}

func placeholderShown(r *row) bool {
	return r.doc != nil && r.doc.Placeholder()
}

func TestPlaceholderShowsFormattingStatus(t *testing.T) {
	withTranscript(t, assistantTurn(largeMarkdown(64<<10)), func(t *testing.T, h *harness) {
		p := h.tr.panes[h.key]
		r := p.rows[identity(h.key, "u1", "a1")]
		if placeholderShown(r) || h.has("Formatting…") {
			t.Fatal("settled message still shows the placeholder")
		}
		p.discardSource(r, h.tr.loader)
		for i := 0; i < 12 && !placeholderShown(r); i++ {
			h.frame()
		}
		if !placeholderShown(r) || !h.has("Formatting…") {
			t.Fatalf("reloaded message shows placeholder %v without the status among %q", placeholderShown(r), h.labels())
		}
		h.frame()
		if placeholderShown(r) || h.has("Formatting…") {
			t.Fatal("the parsed message did not replace the placeholder")
		}
	})
}
