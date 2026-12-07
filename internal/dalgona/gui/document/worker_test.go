package document

import (
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const workerWait = time.Minute

func waitJob(t *testing.T, j *Job) Parsed {
	t.Helper()
	select {
	case <-j.Done():
	case <-time.After(workerWait):
		t.Fatal("the parse job did not finish")
	}
	res, ok := j.Result()
	if !ok || res.Err != nil {
		t.Fatalf("parse job result ok=%v err=%v", ok, res.Err)
	}
	return res
}

func workerParsed(t *testing.T, item, source string) *Document {
	t.Helper()
	placeholder, job, err := Build(Header{Identity: committed(t, item), Format: FormatMarkdown}, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	if job == nil || !placeholder.Placeholder() {
		t.Fatalf("a %d byte message parsed in the frame, want a placeholder and a worker parse", len(source))
	}
	return waitJob(t, job).Doc
}

func waitWoken(t *testing.T, n *atomic.Int32, want int32) int32 {
	t.Helper()
	deadline := time.Now().Add(workerWait)
	for n.Load() < want && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	return n.Load()
}

func countingWake() (func(), *atomic.Int32) {
	var n atomic.Int32
	return func() { n.Add(1) }, &n
}

func remapped(t *testing.T, res Parsed, p Position) int {
	t.Helper()
	moved, err := res.Doc.Remap(res.Change, p)
	if err != nil {
		t.Fatal(err)
	}
	return moved.Offset
}

func holdAllWorkers(t *testing.T) func() {
	t.Helper()
	for range parseWorkers {
		parseSlots <- struct{}{}
	}
	released := false
	release := func() {
		if !released {
			released = true
			for range parseWorkers {
				<-parseSlots
			}
		}
	}
	t.Cleanup(release)
	return release
}

func waitGoroutines(t *testing.T, limit int) {
	t.Helper()
	deadline := time.Now().Add(workerWait)
	for runtime.NumGoroutine() > limit && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > limit {
		t.Fatalf("%d goroutines remain, want at most %d", n, limit)
	}
}

func TestBuildSmallMessageParsesInTheFrame(t *testing.T) {
	d, job, err := Build(Header{Identity: committed(t, "small"), Format: FormatMarkdown, Open: true}, "# Title\n\nbody\n", nil)
	if err != nil || job != nil || d.Placeholder() || d.Len() != 2 || d.Block(0).Kind != KindHeading {
		t.Fatalf("small message built job %v err %v placeholder %v, want an in-frame parse", job, err, d != nil && d.Placeholder())
	}
}

func TestSmallAppendStaysInTheFrame(t *testing.T) {
	d, err := New(Header{Identity: committed(t, "small"), Format: FormatMarkdown, Open: true}, "# Title\n\nbody\n")
	if err != nil {
		t.Fatal(err)
	}
	wake, woken := countingWake()
	res, job := d.Advance(d.Source()+"more text\n", true, wake)
	if job != nil || res.Err != nil || res.Doc.Source() != d.Source()+"more text\n" || !res.Change.Appended || woken.Load() != 0 {
		t.Fatalf("small append did not finish in the frame: job=%v result=%+v redraws=%d", job, res, woken.Load())
	}
}

func TestInFrameBoundsParseInputAndCopiedBlocks(t *testing.T) {
	id := committed(t, "bounds")
	large := markdownMessage(512 << 10)
	open, err := New(Header{Identity: id, Format: FormatMarkdown, Open: true}, large)
	if err != nil {
		t.Fatal(err)
	}
	code, err := New(Header{Identity: id, Format: FormatMarkdown, Open: true}, codeLines(4_000))
	if err != nil {
		t.Fatal(err)
	}
	many, err := New(Header{Identity: id, Format: FormatMarkdown, Open: true}, strings.Repeat("p\n\n", frameCopyBlocks+1))
	if err != nil {
		t.Fatal(err)
	}
	notice, err := New(Header{Identity: id, Format: FormatNotice}, "x")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		doc    *Document
		source string
		open   bool
		want   bool
	}{
		{"small tail of a large message", open, large + "word ", true, true},
		{"appended text above the frame bound", open, large + strings.Repeat("w", frameParseBytes+1), true, false},
		{"append inside a long code block", code, code.Source() + "next\n", true, false},
		{"append that copies more blocks than the frame bound", many, many.Source() + "q", true, false},
		{"close that copies more blocks than the frame bound", many, many.Source(), false, false},
		{"close of a large message under the block bound", open, large, false, true},
		{"replace of a message above the frame bound", open, large[1:], true, false},
		{"replace of a small message", open, "short", true, true},
		{"literal formats never parse Markdown", notice, strings.Repeat("y", 1<<20), false, true},
	}
	for _, c := range cases {
		if got := c.doc.InFrame(c.source, c.open); got != c.want {
			t.Errorf("%s: in frame %v, want %v", c.name, got, c.want)
		}
	}
}

func checkPlaceholder(t *testing.T, d *Document, source string) {
	t.Helper()
	rows := strings.Count(source, "\n") + 1
	if !d.Placeholder() || d.Len() != 1 || d.Block(0).Projection.Text != source || len(d.Block(0).Rows) != rows {
		t.Fatalf("placeholder %v has %d blocks, want the source as one plain block of %d rows", d.Placeholder(), d.Len(), rows)
	}
}

func checkParsed(t *testing.T, d *Document, source string, open bool) {
	t.Helper()
	if d.Placeholder() || d.Block(0).Kind != KindHeading || d.Source() != source || d.Open() != open {
		t.Fatalf("parsed revision starts with %v, placeholder %v, open %v", d.Block(0).Kind, d.Placeholder(), d.Open())
	}
}

func TestPlaceholderShowsSourceUntilTheWorkerReplacesIt(t *testing.T) {
	source := markdownMessage(256 << 10)
	wake, woken := countingWake()
	placeholder, job, err := Build(Header{Identity: committed(t, "pending"), Format: FormatMarkdown}, source, wake)
	if err != nil {
		t.Fatal(err)
	}
	checkPlaceholder(t, placeholder, source)
	at := positionAt(t, placeholder, "step 40", 0, After)
	res := waitJob(t, job)
	checkParsed(t, res.Doc, source, false)
	if redraws := waitWoken(t, woken, 1); job.Base() != placeholder || redraws != 1 {
		t.Fatalf("worker started from %p, not the placeholder %p, and asked for %d redraws", job.Base(), placeholder, redraws)
	}
	if got := remapped(t, res, at); got != at.Offset {
		t.Fatalf("anchor at byte %d moved to %d", at.Offset, got)
	}
	sameBlocks(t, markdown(t, "pending", source), res.Doc)
}

func sameBlocks(t *testing.T, want, got *Document) {
	t.Helper()
	if want.Len() != got.Len() {
		t.Fatalf("worker parse has %d blocks, an in-frame parse has %d", got.Len(), want.Len())
	}
	for i := range want.Len() {
		if want.Block(i).Key != got.Block(i).Key {
			t.Fatalf("block %d key %+v differs from the in-frame parse %+v", i, got.Block(i).Key, want.Block(i).Key)
		}
	}
}

func TestStoppedJobLeavesNoGoroutineAndNoRedraw(t *testing.T) {
	release := holdAllWorkers(t)
	before := runtime.NumGoroutine()
	wake, woken := countingWake()
	placeholder, job, err := Build(Header{Identity: committed(t, "closed"), Format: FormatMarkdown}, markdownMessage(64<<10), wake)
	if err != nil || job == nil {
		t.Fatalf("job %v err %v", job, err)
	}
	if _, done := job.Result(); done {
		t.Fatal("job finished while every parse worker was busy")
	}
	job.Stop()
	job.Stop()
	select {
	case <-job.Done():
	case <-time.After(workerWait):
		t.Fatal("a stopped job kept its goroutine")
	}
	release()
	if res, _ := job.Result(); res.Doc != nil || woken.Load() != 0 || !placeholder.Placeholder() {
		t.Fatalf("stopped job produced %v and %d redraws", res.Doc, woken.Load())
	}
	waitGoroutines(t, before)
}

func TestWorkerAppendLeavesTheInstalledRevision(t *testing.T) {
	base, err := New(Header{Identity: committed(t, "race"), Format: FormatMarkdown, Open: true}, codeLines(8_000))
	if err != nil {
		t.Fatal(err)
	}
	now, job := base.Advance(base.Source()+"worker line\n", true, nil)
	if now.Doc != nil || job == nil {
		t.Fatalf("an append inside a long code block parsed in the frame: %+v", now)
	}
	frame, _, err := base.Append("frame line\n")
	if err != nil {
		t.Fatal(err)
	}
	res := waitJob(t, job)
	if !strings.HasSuffix(res.Doc.Source(), "worker line\n") || !strings.HasSuffix(frame.Source(), "frame line\n") || base.Source() != codeLines(8_000) {
		t.Fatal("concurrent appends to one revision mixed their text or changed the installed revision")
	}
}

func TestWorkerReplaceKeepsThePreviousContent(t *testing.T) {
	before := markdownMessage(64 << 10)
	d := markdown(t, "replace", before)
	after := "# New title\n\n" + before
	offset := strings.Index(before, "step 30")
	at := positionAt(t, d, "step 30", 0, After)
	now, job := d.Advance(after, false, nil)
	if now.Err != nil || now.Doc != nil || job == nil || job.Base() != d {
		t.Fatalf("replace above the bound returned %+v and job %v, want the parsed revision to stay", now, job)
	}
	res := waitJob(t, job)
	if res.Doc.Block(0).Kind != KindHeading || res.Doc.Source() != after {
		t.Fatalf("worker parse starts with %v", res.Doc.Block(0).Kind)
	}
	if got := remapped(t, res, at); got != offset+len("# New title\n\n") {
		t.Fatalf("anchor moved to byte %d, want it to follow its text", got)
	}
}

func TestEmptyDocumentShowsPlaceholderWhileParsing(t *testing.T) {
	empty, err := New(Header{Identity: committed(t, "fill"), Format: FormatMarkdown, Open: true}, "")
	if err != nil {
		t.Fatal(err)
	}
	source := markdownMessage(64 << 10)
	now, job := empty.Advance(source, true, nil)
	if now.Err != nil || job == nil || now.Doc == nil || job.Base() != now.Doc {
		t.Fatalf("first text above the bound returned %+v and job %v, want a placeholder and its parse", now, job)
	}
	checkPlaceholder(t, now.Doc, source)
	if now.Change.From != empty.Identity() || now.Change.Revision != now.Doc.Revision() {
		t.Fatalf("placeholder change %+v does not lead from the empty revision", now.Change)
	}
	checkParsed(t, waitJob(t, job).Doc, source, true)
}
