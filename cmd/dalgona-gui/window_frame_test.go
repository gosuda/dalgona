//go:build gui

package main

import (
	"testing"

	"gioui.org/app"

	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestShellFrameMarksAnUnfocusedWindowInactive(t *testing.T) {
	a := &application{theme: &preference{}}
	for _, focused := range []bool{true, false} {
		win := &window{app: a, id: "window-1", w: new(app.Window), focused: focused, frame: shell.New(shell.Config{Window: "window-1"})}
		if fr := win.shellFrame(&state.View{}, look{}); fr.Inactive == focused {
			t.Fatalf("a window with focus %v drew a shell frame with Inactive %v", focused, fr.Inactive)
		}
	}
}
