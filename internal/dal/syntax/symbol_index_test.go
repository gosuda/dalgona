package syntax

import (
	"testing"
	"time"
)

func TestSymbolIndexReusesOnlyCompleteUnchangedFiles(t *testing.T) {
	t.Parallel()
	lang, ok := ForPath("one.go")
	if !ok {
		t.Fatal("Go grammar unavailable")
	}
	parser := lang.NewParser()
	index := symbolIndex{files: make(map[symbolContentKey]symbolFileResult)}
	job := workspaceJob{rel: "one.go", lang: lang, data: []byte("package p\nfunc First() {}\n")}
	check := func(want string) {
		t.Helper()
		got, err := index.lookup(t.Context(), parser, job)
		if err != nil {
			t.Fatal(err)
		}
		if want == "" && len(got.symbols) == 0 {
			return
		}
		if len(got.symbols) != 1 || got.symbols[0].Name != want {
			t.Fatalf("symbols = %+v, want %q", got.symbols, want)
		}
	}
	check("First")
	parser.timeout = time.Nanosecond
	check("First")
	job.data = []byte("package p\nfunc Other() {}\n")
	check("")
	parser.timeout = parseTimeout
	check("Other")
}
