package document

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	benchViewport = 900
	benchWheel    = 120
)

func benchDocument(b *testing.B, item string, format Format, source string) *Document {
	b.Helper()
	id, err := Committed("local", "thread-1", "turn-1", item)
	if err != nil {
		b.Fatal(err)
	}
	d, err := New(Header{Identity: id, Format: format}, source)
	if err != nil {
		b.Fatal(err)
	}
	return d
}

func reportHeap(b *testing.B) {
	b.Helper()
	var m runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m)
	b.ReportMetric(float64(m.HeapAlloc), "heap-bytes")
}

func benchScroll(b *testing.B, scope *Scope) {
	b.Helper()
	v := NewViewport()
	v.Sync(scope, fixedRows)
	v.Resize(benchViewport)
	cache := NewCache[struct{}](GeometryBudget)
	var frames []time.Duration
	b.ReportAllocs()
	for b.Loop() {
		start := time.Now()
		if v.Offset()+benchViewport >= v.Total() {
			v.ScrollBy(-v.Total())
		} else {
			v.ScrollBy(benchWheel)
		}
		first, last := v.Window()
		for row := first; row < last; row++ {
			ref := v.Row(row)
			doc, ok := scope.Loaded(ref.Entry)
			if !ok {
				continue
			}
			key := NewGeometryKey(doc, ref.Block, ref.Row)
			if _, ok := cache.Get(key); !ok {
				cache.Put(key, struct{}{}, stressRowCost)
			}
		}
		frames = append(frames, time.Since(start))
	}
	slices.Sort(frames)
	b.ReportMetric(float64(frames[min(len(frames)-1, len(frames)*95/100)]), "p95-ns/frame")
	b.ReportMetric(float64(frames[min(len(frames)-1, len(frames)*99/100)]), "p99-ns/frame")
	b.ReportMetric(float64(v.Rows()), "rows")
	if cache.Used() > GeometryBudget {
		b.Fatalf("resident geometry %d bytes, above the %d byte budget", cache.Used(), GeometryBudget)
	}
	reportHeap(b)
	runtime.KeepAlive(scope)
}

func benchMessage(i int) string {
	var s strings.Builder
	fmt.Fprintf(&s, "Message %d explains the change in prose.\n\nIt continues with a second paragraph.\n\n", i)
	fmt.Fprintf(&s, "```go\nfmt.Println(%d)\nreturn nil\n```\n\n```\n", i)
	for line := range 12 {
		fmt.Fprintf(&s, "tool output %d\n", line)
	}
	s.WriteString("```\n")
	return s.String()
}

func BenchmarkScrollTranscript(b *testing.B) {
	scope := NewScope("local", "thread-1")
	blocks := 0
	for i := range 25_000 {
		d := benchDocument(b, fmt.Sprintf("item-%d", i), FormatMarkdown, benchMessage(i))
		if _, err := scope.Put(d); err != nil {
			b.Fatal(err)
		}
		folds := d.Folds()
		if len(folds) != 1 {
			b.Fatalf("message %d has %d foldable blocks, want the tool output alone", i, len(folds))
		}
		scope.toggleFold(folds[0].Key)
		blocks += d.Len()
	}
	if blocks != 100_000 {
		b.Fatalf("fixture has %d blocks, want 100000", blocks)
	}
	benchScroll(b, scope)
}

func markdownMessage(size int) string {
	var s strings.Builder
	for i := 0; s.Len() < size; i++ {
		fmt.Fprintf(&s, "## Section %d\n\nThe *change* in **step %d** updates [the guide](https://example.com/%d) and calls `run(%d)` before it returns.\n\n", i, i, i, i)
		fmt.Fprintf(&s, "- first item %d with _emphasis_\n- second item with `code`\n  - nested item\n\n", i)
		fmt.Fprintf(&s, "| a | b |\n|---|--:|\n| %d | value |\n\n", i)
		fmt.Fprintf(&s, "```go\nfunc f%d() error {\n\treturn nil\n}\n```\n\n> quoted line %d\n\n", i, i)
	}
	return s.String()[:size]
}

func BenchmarkMarkdownFrameAtBound(b *testing.B) {
	source := markdownMessage(MaxMarkdownBytes - 64)
	id, err := Committed("local", "thread-1", "turn-1", "bound")
	if err != nil {
		b.Fatal(err)
	}
	b.Run("parse", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			d, err := New(Header{Identity: id, Format: FormatMarkdown}, source)
			if err != nil || len(d.Diagnostics()) != 0 {
				b.Fatalf("parse at the bound: %v, diagnostics %+v", err, d.Diagnostics())
			}
		}
	})
	b.Run("append", func(b *testing.B) {
		open, err := New(Header{Identity: id, Format: FormatMarkdown, Open: true}, source)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			if _, _, err := open.Append("and the stream continues "); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkInspectDiff(b *testing.B) {
	scope := NewScope("local", "thread-1")
	d := benchDocument(b, "patch", FormatPatch, stressPatch(50_000))
	if _, err := scope.Put(d); err != nil {
		b.Fatal(err)
	}
	if rows := len(d.Block(0).Rows); d.Len() != 1 || rows != 100_003 {
		b.Fatalf("fixture has %d blocks and %d rows, want one block of 100003 rows", d.Len(), rows)
	}
	benchScroll(b, scope)
}
