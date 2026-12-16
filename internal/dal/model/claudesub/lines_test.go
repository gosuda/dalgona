package claudesub

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCaptureDeliversEachCompleteLineOnceAcrossOlderReads(t *testing.T) {
	t.Parallel()
	rows := []struct{ raw, emitted string }{
		{"  one\r\n", "one"},
		{"\n", ""},
		{"한글\n", "한글"},
		{"two\n", "two"},
		{"  three\n", "three"},
		{"unfinished", ""},
	}
	var got []string
	capture := browserCapture{
		sink:  filepath.Join(t.TempDir(), "lines"),
		onURL: func(line string) { got = append(got, line) },
	}
	flush := func(prefix []byte) {
		t.Helper()
		if err := os.WriteFile(capture.sink, prefix, 0o600); err != nil {
			t.Fatal(err)
		}
		capture.flush()
	}
	var want []string
	var stream []byte
	for _, row := range rows {
		start := len(stream)
		stream = append(stream, row.raw...)
		for i := start; i < len(stream); i++ {
			if i+1 == len(stream) && row.emitted != "" {
				want = append(want, row.emitted)
			}
			flush(stream[:i+1])
			flush(stream[:i])
			if !slices.Equal(got, want) {
				t.Fatalf("through byte %d, delivered %q, want %q", i, got, want)
			}
		}
	}
	stream = append(stream, " line\n\nlast\nheld"...)
	flush(stream)
	flush(stream)
	want = append(want, "unfinished line", "last")
	if !slices.Equal(got, want) {
		t.Fatalf("after a repeated multi-line read, delivered %q, want %q", got, want)
	}
}
