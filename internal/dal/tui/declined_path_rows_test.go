package tui

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestDeclinedEditDoesNotJoinPathSubjects(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.screen.width = 100
	for _, count := range []int{1, 2, 40} {
		paths := make([]string, count)
		for i := range count {
			paths[i] = fmt.Sprintf("file-%d.go", count-i)
		}
		args, err := json.Marshal(map[string][]string{"paths": paths})
		if err != nil {
			t.Fatal(err)
		}
		checkDeclinedRows(t, &m, args, paths)
	}
	patch := jsontext.Value(`{"input":"*** Update File: a.go\n*** Delete File: b.go"}`)
	checkDeclinedRows(t, &m, patch, []string{"a.go", "b.go"})
}

func checkDeclinedRows(t *testing.T, m *model, args jsontext.Value, paths []string) {
	t.Helper()
	item := rpc.Item{Type: rpc.KindFileChange, Status: rpc.StatusDeclined, Arguments: args, Output: "not requested"}
	subject := paths[0]
	if len(paths) > 1 {
		subject = fmt.Sprintf("%d files · %s", len(paths), subject)
	}
	closed := "- Declined " + subject + " · not requested"
	if rows := m.renderItem(item, verbosityMedium); len(rows) != 2 || stripANSI(rows[0]) != closed || rows[1] != "" {
		t.Errorf("want one closed row %q and a blank line, got %q", closed, rows)
	}

	want := make([]string, len(paths))
	for i, path := range paths {
		want[i] = "- Declined " + path + ": not requested"
	}
	got := make([]string, 0, len(paths))
	for _, line := range m.renderItem(item, verbosityFull) {
		if text := strings.TrimSpace(stripANSI(line)); text != "" {
			got = append(got, text)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("want separate decline rows in proposal order %q, got %q", want, got)
	}
}
