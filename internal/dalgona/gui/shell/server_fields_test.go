//go:build gui

package shell

import (
	"image"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func assertServerField(t *testing.T, h *harness, want string) {
	t.Helper()
	found := false
	for _, n := range h.nodes {
		for _, text := range []string{n.Desc.Label, n.Desc.Description} {
			if strings.ContainsRune(text, '\u202e') {
				t.Fatalf("raw override in %.36q", text)
			}
			found = found || strings.Contains(text, want)
		}
	}
	if !found {
		t.Fatal("missing escaped field with intact joiner and long suffix")
	}
}

func hostileFieldShell(t *testing.T, field, source string) *harness {
	t.Helper()
	h := newHarness(t)
	row := summary("thread", "Title", "")
	switch field {
	case "title", "header":
		row.Name = source
	case "path":
		row.Cwd = "/work/" + source
	case "model":
		row.Model = source
	}
	snap := connectedView(row)
	if field == "endpoint" {
		snap.Endpoints[0].Label = source
	}
	if field == "notice" {
		snap.Notices = []state.Notice{{ID: 1, Endpoint: local, Text: source, Tone: state.NoticeStatus}}
	}
	if field == "header" {
		key := state.ThreadKey{Endpoint: local, Thread: "thread"}
		snap.Threads = []*state.ThreadView{openThread(key, source)}
		h.shell.Adopt(key)
	}
	h.settle(snap.View())
	return h
}

func TestServerFieldsExposeOverridesWithoutBreakingJoiners(t *testing.T) {
	tail := "א\u200dב" + strings.Repeat("x", 10000)
	source := "start\u202e" + tail
	for _, field := range []string{"title", "endpoint", "notice", "path", "model", "header"} {
		t.Run(field, func(t *testing.T) {
			h := hostileFieldShell(t, field, source)
			assertServerField(t, h, "start<U+202E>"+tail)
		})
	}
	for _, field := range []string{"bandModel", "bandPath"} {
		t.Run(field, func(t *testing.T) {
			snap, _ := bandSnapshot(nil, nil, nil)
			if field == "bandModel" {
				snap.Threads[0].Model = source
			} else {
				snap.Threads[0].Thread.Cwd = "/work/" + source
			}
			h, _ := openBand(t, snap, image.Pt(1600, 800))
			assertServerField(t, h, "start<U+202E>"+tail)
		})
	}
}
