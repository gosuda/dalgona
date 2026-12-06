package document

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

const (
	stressViewport   = 200
	stressWindowRows = 31
	stressRowCost    = 1 << 10
	stressLead       = 40
	stressReflowed   = 35
)

type stressFixture struct {
	doc    *Document
	rows   int
	cached int
	texts  map[int]string
	anchor int
}

func stressRowText(t *testing.T, scope *Scope, v *Viewport, row int) string {
	t.Helper()
	ref := v.Row(row)
	doc, ok := scope.Loaded(ref.Entry)
	if !ok {
		t.Fatalf("row %d belongs to an unloaded document", row)
	}
	b := doc.Block(ref.Block)
	return b.Projection.Text[b.Rows[ref.Row].Start:b.Rows[ref.Row].End]
}

func stressViewportOf(t *testing.T, scope *Scope, rows int) *Viewport {
	t.Helper()
	v := NewViewport()
	v.Sync(scope, fixedRows)
	v.Resize(stressViewport)
	if v.Rows() != rows || v.Total() != float64(rows)*rowHeight {
		t.Fatalf("viewport holds %d rows over %v pixels, want %d rows over %v", v.Rows(), v.Total(), rows, float64(rows)*rowHeight)
	}
	return v
}

func checkStressWindows(t *testing.T, v *Viewport, f stressFixture) {
	t.Helper()
	cache := NewCache[struct{}](GeometryBudget)
	next := 0
	for top := 0.0; top < v.Total(); top += stressViewport {
		v.ScrollBy(top - v.Offset())
		first, last := v.Window()
		if last-first > stressWindowRows {
			t.Fatalf("window at %v lays out rows %d to %d, above %d rows", top, first, last, stressWindowRows)
		}
		if first > next {
			t.Fatalf("window at %v starts at row %d and skips row %d", top, first, next)
		}
		next = cacheStressWindow(t, v, f, cache, next)
		if cache.Used() > GeometryBudget {
			t.Fatalf("resident geometry %d bytes after row %d, above the %d byte budget", cache.Used(), next, GeometryBudget)
		}
	}
	if next != f.rows {
		t.Fatalf("scrolling reached row %d of %d", next, f.rows)
	}
	if cache.Len() != f.cached || cache.Used() != f.cached*stressRowCost {
		t.Fatalf("resident geometry holds %d rows in %d bytes, want %d rows in %d bytes", cache.Len(), cache.Used(), f.cached, f.cached*stressRowCost)
	}
}

func cacheStressWindow(t *testing.T, v *Viewport, f stressFixture, cache *Cache[struct{}], next int) int {
	t.Helper()
	_, last := v.Window()
	for row := next; row < last; row++ {
		ref := v.Row(row)
		if !cache.Put(GeometryKey{Block: f.doc.Block(ref.Block).Key, Row: ref.Row}, struct{}{}, stressRowCost) {
			t.Fatalf("row %d geometry was refused", row)
		}
	}
	return max(next, last)
}

func checkStressAnchor(t *testing.T, scope *Scope, v *Viewport, anchor Anchor, row int) {
	t.Helper()
	located, ok := v.Locate(scope, anchor.Position)
	if !ok || located != row {
		t.Fatalf("anchor located at row %d (%v), want row %d", located, ok, row)
	}
	if got := v.RowTop(located) - v.Offset(); got != stressLead {
		t.Fatalf("anchor sits %v pixels below the viewport top, want %d", got, stressLead)
	}
}

func checkStressReflow(t *testing.T, scope *Scope, v *Viewport, f stressFixture) {
	t.Helper()
	v.ScrollBy(float64(f.anchor)*rowHeight - stressLead - v.Offset())
	if v.Following() {
		t.Fatal("a reader in the middle of the fixture follows the end")
	}
	anchor := v.Capture(f.anchor, rowStart(t, scope, v.Row(f.anchor)), 0)
	if anchor.Displacement != stressLead {
		t.Fatalf("captured displacement %v, want %d", anchor.Displacement, stressLead)
	}
	checkStressAnchor(t, scope, v, anchor, f.anchor)
	for row := f.anchor - 1000; row < f.anchor+1000; row++ {
		v.Measure(row, stressReflowed)
	}
	v.Restore(scope, anchor, atRowTop)
	checkStressAnchor(t, scope, v, anchor, f.anchor)
	v.Sync(scope, fixedRows)
	v.Restore(scope, anchor, atRowTop)
	checkStressAnchor(t, scope, v, anchor, f.anchor)
	if got, want := v.Total(), float64(f.rows)*rowHeight+2000*(stressReflowed-rowHeight); got != want {
		t.Fatalf("reflowed height %v, want %v", got, want)
	}
}

func checkStressFixture(t *testing.T, f stressFixture) {
	t.Helper()
	scope := NewScope("local", "thread-1")
	if _, err := scope.Put(f.doc); err != nil {
		t.Fatal(err)
	}
	if f.doc.Len() != 1 || len(f.doc.Diagnostics()) != 0 {
		t.Fatalf("fixture parsed into %d blocks with diagnostics %+v, want one block and none", f.doc.Len(), f.doc.Diagnostics())
	}
	v := stressViewportOf(t, scope, f.rows)
	for row, want := range f.texts {
		if got := stressRowText(t, scope, v, row); got != want {
			t.Fatalf("row %d reads %q, want %q", row, got, want)
		}
	}
	checkStressWindows(t, v, f)
	checkStressReflow(t, scope, v, f)
}

func TestStressHundredThousandLineCodeBlock(t *testing.T) {
	checkStressFixture(t, stressFixture{
		doc:    workerParsed(t, "code", codeLines(100_000)),
		rows:   100_000,
		cached: 65_536,
		texts:  map[int]string{0: "line 0\n", 50_002: "line 50002\n", 99_999: "line 99999\n"},
		anchor: 50_002,
	})
}

func stressTable(rows int) string {
	var b strings.Builder
	b.WriteString("| n | v |\n|---|---|\n")
	for i := range rows {
		fmt.Fprintf(&b, "| %d | v%d |\n", i, i)
	}
	return b.String()
}

func TestStressTwentyThousandRowTable(t *testing.T) {
	checkStressFixture(t, stressFixture{
		doc:    workerParsed(t, "table", stressTable(20_000)),
		rows:   20_001,
		cached: 20_001,
		texts:  map[int]string{0: "n\tv\n", 1: "0\tv0\n", 10_001: "10000\tv10000\n", 20_000: "19999\tv19999"},
		anchor: 10_001,
	})
}

func stressPatch(pairs int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/big.txt\n+++ b/big.txt\n@@ -1,%d +1,%d @@\n", pairs, pairs)
	for i := range pairs {
		fmt.Fprintf(&b, "-old %d\n", i)
	}
	for i := range pairs {
		fmt.Fprintf(&b, "+new %d\n", i)
	}
	return b.String()
}

func TestStressHundredThousandLineDiff(t *testing.T) {
	checkStressFixture(t, stressFixture{
		doc:    patchDocument(t, "patch", stressPatch(50_000), false),
		rows:   100_003,
		cached: 65_536,
		texts:  map[int]string{2: "@@ -1,50000 +1,50000 @@\n", 3: "-old 0\n", 50_003: "+new 0\n", 60_000: "+new 9997\n", 100_002: "+new 49999\n"},
		anchor: 60_000,
	})
}

const (
	stressMessages     = 10_000
	stressMessageBytes = 4096
	stressLoaded       = 8192
	stressEvicted      = 1808
	stressReader       = 9000
)

func stressMessage(i int) string {
	return fmt.Sprintf("message %05d\n\n```\n", i) + strings.Repeat("abcdefg ", 509) + "\n```\n"
}

func stressItem(i int) string { return fmt.Sprintf("item-%05d", i) }

func checkStressResident(t *testing.T, scope *Scope, loaded int) {
	t.Helper()
	count, bytes := 0, 0
	for i := range scope.Len() {
		if doc, ok := scope.Loaded(i); ok {
			count++
			bytes += len(doc.Source())
		}
	}
	if count != loaded || bytes != loaded*stressMessageBytes || scope.Resident() != bytes {
		t.Fatalf("%d documents hold %d resident bytes (scope reports %d), want %d documents and %d bytes", count, bytes, scope.Resident(), loaded, loaded*stressMessageBytes)
	}
	if bytes > ResidentSourceBudget {
		t.Fatalf("resident source %d bytes, above the %d byte budget", bytes, ResidentSourceBudget)
	}
}

func TestStressTenThousandMessages(t *testing.T) {
	scope := stressScope(t)
	if scope.Resident() != 40_960_000 {
		t.Fatalf("resident source %d bytes before eviction, want 40960000", scope.Resident())
	}
	v := stressViewportOf(t, scope, 2*stressMessages)
	reader := 2 * stressReader
	if got := stressRowText(t, scope, v, reader); got != "message 09000" {
		t.Fatalf("row %d reads %q, want message 09000", reader, got)
	}
	v.ScrollBy(float64(reader)*rowHeight - stressLead)
	anchor := v.Capture(reader, rowStart(t, scope, v.Row(reader)), 0)
	checkStressAnchor(t, scope, v, anchor, reader)

	first, last := v.Window()
	pinned := map[Identity]bool{}
	for row := first; row < last; row++ {
		pinned[scope.Ref(v.Row(row).Entry).Header.Identity] = true
	}
	scope.Evict(ResidentSourceBudget, func(id Identity) bool { return pinned[id] })
	checkStressResident(t, scope, stressLoaded)
	if _, ok := scope.Loaded(stressEvicted - 1); ok {
		t.Fatalf("message %d stayed resident", stressEvicted-1)
	}
	if _, ok := scope.Loaded(stressEvicted); !ok {
		t.Fatalf("message %d was evicted before an older one", stressEvicted)
	}
	v.Sync(scope, fixedRows)
	v.Restore(scope, anchor, atRowTop)
	reader = stressEvicted + 2*(stressReader-stressEvicted)
	if v.Rows() != stressEvicted+2*stressLoaded {
		t.Fatalf("viewport holds %d rows after eviction, want %d", v.Rows(), stressEvicted+2*stressLoaded)
	}
	checkStressAnchor(t, scope, v, anchor, reader)

	older := make([]Ref, 100)
	for i := range older {
		older[i] = Ref{Header: Header{Identity: committed(t, fmt.Sprintf("older-%03d", i)), Format: FormatMarkdown}, Revision: 1, Length: stressMessageBytes}
	}
	if err := scope.Prepend(older...); err != nil {
		t.Fatal(err)
	}
	v.Sync(scope, fixedRows)
	v.Restore(scope, anchor, atRowTop)
	checkStressAnchor(t, scope, v, anchor, reader+100)

	checkStressPageIn(t, scope, pinned)
	v.Sync(scope, fixedRows)
	v.Restore(scope, anchor, atRowTop)
	checkStressAnchor(t, scope, v, anchor, reader+100)
}

func stressScope(t *testing.T) *Scope {
	t.Helper()
	scope := NewScope("local", "thread-1")
	for i := range stressMessages {
		source := stressMessage(i)
		if len(source) != stressMessageBytes {
			t.Fatalf("message %d has %d bytes, want %d", i, len(source), stressMessageBytes)
		}
		if _, err := scope.Put(markdown(t, stressItem(i), source)); err != nil {
			t.Fatal(err)
		}
	}
	return scope
}

func checkStressPageIn(t *testing.T, scope *Scope, pinned map[Identity]bool) {
	t.Helper()
	entry := 100
	pager := &pages{sources: map[Identity]string{committed(t, stressItem(0)): stressMessage(0)}, size: PageBytes}
	doc, err := scope.Load(t.Context(), entry, pager)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Source() != stressMessage(0) || pager.reads != 1 {
		t.Fatalf("paged message has %d bytes after %d reads, want the original %d bytes after one read", len(doc.Source()), pager.reads, stressMessageBytes)
	}
	if _, err := scope.Put(doc); err != nil {
		t.Fatal(err)
	}
	scope.Evict(ResidentSourceBudget, func(id Identity) bool { return pinned[id] || id == doc.Identity() })
	checkStressResident(t, scope, stressLoaded)
	if _, ok := scope.Loaded(entry); !ok {
		t.Fatal("the paged message was evicted while pinned")
	}
	if _, ok := scope.Loaded(100 + stressEvicted); ok {
		t.Fatalf("message %d stayed resident after message 0 was paged in", stressEvicted)
	}
}

type stressOutput struct {
	page  string
	reads int
}

func (o *stressOutput) Page(_ context.Context, _ Ref, offset, limit int) (string, error) {
	if offset != o.reads*PageBytes || limit != PageBytes {
		return "", fmt.Errorf("read %d asks for %d bytes at %d", o.reads, limit, offset)
	}
	o.reads++
	return o.page, nil
}

type stressSink struct{ bytes int }

func (s *stressSink) Write(p []byte) (int, error) {
	s.bytes += len(p)
	return len(p), nil
}

func (s *stressSink) WriteString(p string) (int, error) {
	s.bytes += len(p)
	return len(p), nil
}

func TestStressGibibyteOutputExportsByPagesWithoutResidentSource(t *testing.T) {
	scope := NewScope("local", "thread-1")
	if err := scope.Prepend(Ref{Header: Header{Identity: committed(t, "output"), Format: FormatCode}, Revision: 1, Length: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	all, err := scope.All()
	if err != nil {
		t.Fatal(err)
	}
	pager := &stressOutput{page: strings.Repeat("0123456789abcde\n", 65_536)}
	var sink stressSink
	if err := scope.WriteMarkdown(t.Context(), all, pager, &sink); err != nil {
		t.Fatal(err)
	}
	if sink.bytes != 1_073_741_824 || pager.reads != 1024 {
		t.Fatalf("export wrote %d bytes in %d reads, want 1073741824 bytes in 1024 reads", sink.bytes, pager.reads)
	}
	if _, loaded := scope.Loaded(0); loaded || scope.Resident() != 0 {
		t.Fatalf("export left %d resident source bytes", scope.Resident())
	}
}
