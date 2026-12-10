package search

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestScanFileFindsHitsAcrossEndings(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	writeSearchFixture(t, root, "f.txt", "miss\r\nhit\r\nhit\n\ntail")

	gotHit := runMain(t, `{"mode":"grep","pattern":"^hit$"}`).Text
	wantHit := "f.txt:1- miss\nf.txt:2: hit\nf.txt:3: hit\nf.txt:4- \nf.txt:5- tail"
	if gotHit != wantHit {
		t.Fatalf("grep ^hit$ = %q, want %q", gotHit, wantHit)
	}

	gotTail := runMain(t, `{"mode":"grep","pattern":"^tail$"}`).Text
	wantTail := "f.txt:1- miss\nf.txt:2- hit\nf.txt:3- hit\nf.txt:4- \nf.txt:5: tail"
	if gotTail != wantTail {
		t.Fatalf("grep ^tail$ = %q, want %q", gotTail, wantTail)
	}
}

func TestScanFileEmptyHasNoLines(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	writeSearchFixture(t, root, "empty.txt", "")
	if got := runMain(t, `{"mode":"grep","pattern":"^$","path":"empty.txt"}`).Text; got != "No matches for ^$" {
		t.Fatalf("empty file grep ^$ = %q, want %q", got, "No matches for ^$")
	}
	writeSearchFixture(t, root, "blank.txt", "\n")
	if got := runMain(t, `{"mode":"grep","pattern":"^$","path":"blank.txt"}`).Text; got != "blank.txt:1: " {
		t.Fatalf("single blank line grep ^$ = %q, want %q", got, "blank.txt:1: ")
	}
}

func BenchmarkScanFileLarge(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "large.txt")
	body := largeBody()
	if err := os.WriteFile(path, body, 0o644); err != nil {
		b.Fatal(err)
	}
	entry := fileEntry{absolute: path, display: "large.txt", searchRel: "large.txt"}
	matcher := regexp.MustCompile("hit")
	b.ResetTimer()
	for b.Loop() {
		file, matched := scanFile(entry, matcher)
		if len(matched) != 4000 || len(file.starts) != 200000 {
			b.Fatalf("matched = %d starts = %d", len(matched), len(file.starts))
		}
	}
}

func largeBody() []byte {
	body := make([]byte, 0, 8<<20)
	for i := range 200000 {
		body = append(body, "line content with filler words to widen rows"...)
		if i%50 == 0 {
			body = append(body, " hit"...)
		}
		body = append(body, '\n')
	}
	return body
}

func BenchmarkSplitWholeCopy(b *testing.B) {
	data := largeBody()
	b.ResetTimer()
	for b.Loop() {
		lines := strings.Split(string(data), "\n")
		if len(lines) != 200001 {
			b.Fatalf("parts = %d", len(lines))
		}
	}
}

func BenchmarkSplitStarts(b *testing.B) {
	data := largeBody()
	b.ResetTimer()
	for b.Loop() {
		starts := splitStarts(data)
		if len(starts) != 200000 {
			b.Fatalf("starts = %d", len(starts))
		}
	}
}
