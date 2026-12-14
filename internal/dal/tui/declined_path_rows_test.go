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
		want := make([]string, count)
		for i := range count {
			paths[i] = fmt.Sprintf("file-%d.go", count-i)
			want[i] = "Declined " + paths[i] + ": not requested"
		}
		args, err := json.Marshal(map[string][]string{"paths": paths})
		if err != nil {
			t.Fatal(err)
		}
		item := rpc.Item{Type: rpc.KindFileChange, Status: rpc.StatusDeclined, Arguments: args, Output: "not requested"}
		for _, level := range []string{verbosityMedium, verbosityFull} {
			checkDeclinedRows(t, m.renderItem(item, level), want)
		}
	}
	item := rpc.Item{Type: rpc.KindFileChange, Status: rpc.StatusDeclined, Arguments: jsontext.Value(`{"input":"*** Update File: a.go\n*** Delete File: b.go"}`), Output: "not requested"}
	checkDeclinedRows(t, m.renderItem(item, verbosityMedium), []string{"Declined a.go: not requested", "Declined b.go: not requested"})
}

func checkDeclinedRows(t *testing.T, rows, want []string) {
	t.Helper()
	var got []string
	for _, line := range rows {
		if text := strings.TrimSpace(stripANSI(line)); text != "" {
			got = append(got, text)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("want %d separate decline rows in proposal order, got %q", len(want), got)
	}
}
