package tui

import (
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestParseDiffNumbersLinesFromHunkHeaders(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		diff string
		want []diffRow
	}{
		{
			name: "multiple hunks",
			diff: "--- a/a.go\n+++ b/a.go\n@@ -8,3 +8,3 @@ func A()\n keep\n-old\n+new\n tail\n@@ -20,2 +20,3 @@\n x\n+y\n z\n",
			want: []diffRow{
				{kind: diffMeta, text: "--- a/a.go"},
				{kind: diffMeta, text: "+++ b/a.go"},
				{kind: diffHunk, text: "@@ -8,3 +8,3 @@ func A()"},
				{kind: diffContext, old: 8, new: 8, text: " keep"},
				{kind: diffRemoved, old: 9, text: "-old"},
				{kind: diffAdded, new: 9, text: "+new"},
				{kind: diffContext, old: 10, new: 10, text: " tail"},
				{kind: diffHunk, text: "@@ -20,2 +20,3 @@"},
				{kind: diffContext, old: 20, new: 20, text: " x"},
				{kind: diffAdded, new: 21, text: "+y"},
				{kind: diffContext, old: 21, new: 22, text: " z"},
			},
		},
		{
			name: "no newline at end of file",
			diff: "@@ -1 +1 @@\n-old\n\\ No newline at end of file\n+new\n\\ No newline at end of file\n",
			want: []diffRow{
				{kind: diffHunk, text: "@@ -1 +1 @@"},
				{kind: diffRemoved, old: 1, text: "-old"},
				{kind: diffNote, text: "\\ No newline at end of file"},
				{kind: diffAdded, new: 1, text: "+new"},
				{kind: diffNote, text: "\\ No newline at end of file"},
			},
		},
		{
			name: "added file",
			diff: "--- /dev/null\n+++ b/n.txt\n@@ -0,0 +1,2 @@\n+one\n+two\n",
			want: []diffRow{
				{kind: diffMeta, text: "--- /dev/null"},
				{kind: diffMeta, text: "+++ b/n.txt"},
				{kind: diffHunk, text: "@@ -0,0 +1,2 @@"},
				{kind: diffAdded, new: 1, text: "+one"},
				{kind: diffAdded, new: 2, text: "+two"},
			},
		},
		{
			name: "deleted file",
			diff: "@@ -1,2 +0,0 @@\n-one\n-two\n",
			want: []diffRow{
				{kind: diffHunk, text: "@@ -1,2 +0,0 @@"},
				{kind: diffRemoved, old: 1, text: "-one"},
				{kind: diffRemoved, old: 2, text: "-two"},
			},
		},
		{
			name: "lines after the counted body are not hunk lines",
			diff: "@@ -1 +1 @@\n-a\n+b\n--- a/next\n+++ b/next\n",
			want: []diffRow{
				{kind: diffHunk, text: "@@ -1 +1 @@"},
				{kind: diffRemoved, old: 1, text: "-a"},
				{kind: diffAdded, new: 1, text: "+b"},
				{kind: diffMeta, text: "--- a/next"},
				{kind: diffMeta, text: "+++ b/next"},
			},
		},
		{
			name: "empty context line",
			diff: "@@ -4,2 +4,2 @@\n\n-x\n+y\n",
			want: []diffRow{
				{kind: diffHunk, text: "@@ -4,2 +4,2 @@"},
				{kind: diffContext, old: 4, new: 4, text: ""},
				{kind: diffRemoved, old: 5, text: "-x"},
				{kind: diffAdded, new: 5, text: "+y"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := parseDiff(tc.diff); !slices.Equal(got, tc.want) {
				t.Fatalf("parseDiff(%q)\n got %+v\nwant %+v", tc.diff, got, tc.want)
			}
		})
	}
}

func TestParseDiffKeepsSignsWithoutNumbersUnderAMalformedHeader(t *testing.T) {
	t.Parallel()
	for _, header := range []string{"@@", "@@ -1 +1", "@@ -x +1 @@", "@@ -1,+2 +1 @@", "@@ -+1 +1 @@", "@@ -1, +1 @@", "@@ -0,1 +1 @@", "@@ -1 +9223372036854775807,2 @@", "@@@ -1 -1 +1 @@@"} {
		rows := parseDiff(header + "\n ctx\n-old\n+new\n")
		want := []diffRow{{kind: diffHunk, text: header}, {kind: diffContext, text: " ctx"}, {kind: diffRemoved, text: "-old"}, {kind: diffAdded, text: "+new"}}
		if !slices.Equal(rows, want) {
			t.Errorf("header %q gave %+v, want %+v", header, rows, want)
		}
		if w := numberWidth(rows); w != 0 {
			t.Errorf("header %q gave number width %d, want 0", header, w)
		}
	}
}

func TestDiffRowsShowOldNewAndSignColumns(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	diff := "--- a/a.go\n+++ b/a.go\n@@ -8,3 +8,3 @@\n keep\n-old\n+new\n tail\n\\ No newline at end of file\n"
	got := stripANSI(strings.Join(m.diffBody(diff, verbosityHigh), "\n"))
	want := strings.Join([]string{
		"--- a/a.go",
		"+++ b/a.go",
		"@@ -8,3 +8,3 @@",
		" 8  8  keep",
		" 9    -old",
		"    9 +new",
		"10 10  tail",
		"      \\ No newline at end of file",
	}, "\n")
	if got != want {
		t.Fatalf("diff body\n%s\nwant\n%s", got, want)
	}
}

func TestDiffWithoutReadableHeaderShowsNoNumberColumns(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	got := stripANSI(strings.Join(m.diffBody("@@\n-old\n+new", verbosityHigh), "\n"))
	if want := "@@\n-old\n+new"; got != want {
		t.Fatalf("diff body %q, want %q", got, want)
	}
}

func TestDiffNumberColumnFitsTheLargestNumberOfTheFile(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	m.screen.width = 100
	diff := "@@ -1 +1 @@\n-a\n+b\n@@ -99998,2 +99998,3 @@\n x\n+y\n z\n"
	got := stripANSI(strings.Join(m.diffBody(diff, verbosityHigh), "\n"))
	assertContains(t, got, "     1        -a", "            1 +b", "99999 100000  z")
}

func TestFileApprovalDiffShowsNumberColumnsFromTheFirstHunk(t *testing.T) {
	t.Parallel()
	m := newModel(nil, Options{}, nil)
	lines := m.approvalChangeLines(rpc.FileChange{Path: "a.go", Kind: "update", Diff: "--- a/a.go\n+++ b/a.go\n@@ -3 +3 @@\n-old\n+new\n", Additions: 1, Deletions: 1})
	got := stripANSI(strings.Join(lines, "\n"))
	if want := "Edited a.go +1 −1\n@@ -3 +3 @@\n3   -old\n  3 +new"; got != want {
		t.Fatalf("approval lines %q, want %q", got, want)
	}
}

func FuzzParseDiff(f *testing.F) {
	for _, seed := range []string{"", "@@ -1 +1 @@\n-a\n+b\n", "@@ -0,0 +1,2 @@\n+a\n+b\n\\ No newline at end of file\n", "@@\n-a\n", "--- a\n+++ b\n@@ -3,2 +3,2 @@\n a\n-b\n+c\n@@ -9 +9,0 @@\n-d\n"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, diff string) {
		rows := parseDiff(diff)
		lines := textLines(diff)
		if len(rows) != len(lines) {
			t.Fatalf("parseDiff gave %d rows for %d lines", len(rows), len(lines))
		}
		for i, r := range rows {
			if r.text != lines[i] {
				t.Fatalf("row %d text %q, want %q", i, r.text, lines[i])
			}
		}
		checkDiffNumbers(t, rows)
	})
}

func checkDiffNumbers(t *testing.T, rows []diffRow) {
	t.Helper()
	lastOld, lastNew := 0, 0
	for i, r := range rows {
		if r.kind == diffHunk {
			lastOld, lastNew = 0, 0
		}
		if !numberSides(r) {
			t.Fatalf("row %d %+v has a number on the wrong side", i, r)
		}
		if !follows(r.old, lastOld) || !follows(r.new, lastNew) {
			t.Fatalf("row %d %+v does not follow old %d and new %d", i, r, lastOld, lastNew)
		}
		lastOld, lastNew = max(lastOld, r.old), max(lastNew, r.new)
	}
}

func numberSides(r diffRow) bool {
	switch r.kind {
	case diffAdded:
		return r.old == 0 && r.new >= 0
	case diffRemoved:
		return r.new == 0 && r.old >= 0
	case diffContext:
		return r.old >= 0 && r.new >= 0
	case diffMeta, diffHunk, diffNote:
	}
	return r.old == 0 && r.new == 0
}

func follows(n, last int) bool {
	return n == 0 || n > last
}
