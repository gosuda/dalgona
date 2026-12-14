//go:build gui && guiintegration

package desktop

import (
	"os"
	"testing"

	"gioui.org/app"
	"gioui.org/io/system"
)

func TestMain(m *testing.M) {
	go func() { os.Exit(m.Run()) }()
	app.Main()
}

func (h *dialogWindow) closeOwner() {
	view, ok := h.view.(app.AppKitViewEvent)
	if !ok {
		h.window.Perform(system.ActionClose)
		return
	}
	h.window.Run(func() { closeSheetOwner(view.View) })
}
