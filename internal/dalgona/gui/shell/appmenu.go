//go:build gui

package shell

import (
	"image"

	"gioui.org/layout"
	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const (
	appMenuLabel      = "Menu"
	settingsRoute     = "settings"
	diagnosticsRoute  = "doctor"
	contextComposer   = "composer"
	contextTranscript = "transcript"
	contextRequest    = "request"
)

const appEntries = len(Commands) + 1

const (
	appNewWindow   = appEntries - 2
	appCloseWindow = appEntries - 1
)

type appMenu struct {
	toggle widget.Clickable
	items  [appEntries]widget.Clickable
	list   layout.List
	ground int
	window image.Point
	at     image.Point
	open   bool
}

func appLabel(entry int) string {
	switch entry {
	case appNewWindow:
		return "New window"
	case appCloseWindow:
		return "Close window"
	}
	return Commands[entry].Label
}

func (s *Shell) appReason(entry int) string {
	if entry >= len(Commands) || Commands[entry].Name == "exit" {
		return ""
	}
	return Commands[entry].Needs.Unmet(s.open != (state.ThreadKey{}), false)
}

func (s *Shell) startRoute(endpoint client.EndpointID) Route {
	return Route{Panel: newRoute, Thread: state.ThreadKey{Endpoint: endpoint}}
}

func (s *Shell) updateAppMenu(gtx layout.Context) {
	if s.apps.toggle.Clicked(gtx) {
		s.apps.open = !s.apps.open
		s.menu.open = false
		if s.apps.open {
			s.apps.list.Position = layout.Position{}
			s.focus.request(&s.apps.items[0])
		}
	}
	for i := range s.apps.items {
		entry := i
		if entry == len(Commands)-1 {
			entry = appNewWindow
		} else if entry == len(Commands) {
			entry = appCloseWindow
		}
		if s.apps.items[i].Clicked(gtx) && s.appReason(entry) == "" {
			s.apps.open = false
			s.runApp(entry)
		}
	}
}

func (s *Shell) runApp(entry int) {
	switch entry {
	case appNewWindow:
		run(s.newWindow)
	case appCloseWindow:
		run(s.closeWindow)
	default:
		if Commands[entry].Name == "run" {
			s.runPaletteCommand("run")
			return
		}
		r := Route{Panel: Commands[entry].Name, Thread: s.open}
		if r.Panel == helpRoute {
			r.Context = s.appContext()
		}
		s.openPanel(r, &s.apps.toggle)
	}
}

func (s *Shell) anchorAppMenu(gtx layout.Context, row image.Point, trailing int) {
	s.apps.at = image.Pt(chrome.Dp(gtx, navInline)+row.X-trailing, s.apps.ground+chrome.Dp(gtx, theme.Space4)+row.Y+chrome.Dp(gtx, theme.Space1))
}

func (s *Shell) appMenuBounds(gtx layout.Context) image.Rectangle {
	margin := chrome.Dp(gtx, theme.Space2)
	return image.Rect(margin-s.apps.at.X, 0, s.apps.window.X-margin-s.apps.at.X, s.apps.window.Y-margin-s.apps.at.Y)
}

func run(action func()) {
	if action != nil {
		action()
	}
}

func (s *Shell) trackContext(gtx layout.Context) {
	switch {
	case s.composerFocused(gtx):
		s.context = contextComposer
	case s.parts.Transcript != nil && gtx.Focused(s.parts.Transcript.FocusTag()):
		s.context = contextTranscript
	}
}

func (s *Shell) appContext() string {
	switch {
	case s.requestShowing():
		return contextRequest
	case s.context != "":
		return s.context
	case s.open.Thread != "":
		return contextTranscript
	}
	return ""
}

func (s *Shell) dismissMenus() {
	if s.menu.open {
		s.menu.open = false
		s.focus.request(&s.menu.toggle)
	}
	if s.apps.open {
		s.apps.open = false
		s.focus.request(&s.apps.toggle)
	}
	if s.band.folderOpen {
		s.band.folderOpen = false
		s.focus.request(&s.band.items[bandFolder])
	}
}

func (s *Shell) appMenuButton(gtx layout.Context, f frame) layout.Dimensions {
	toggle := button{click: &s.apps.toggle, label: appMenuLabel, id: "window-commands", expandable: true, expanded: s.apps.open}
	if !s.apps.open {
		return s.dropdown(gtx, f, toggle, menu{})
	}
	items := make([]button, 0, len(s.apps.items))
	for i := range s.apps.items {
		entry := i
		if entry == len(Commands)-1 {
			entry = appNewWindow
		} else if entry == len(Commands) {
			entry = appCloseWindow
		}
		items = append(items, button{click: &s.apps.items[i], label: appLabel(entry), reason: s.appReason(entry), role: platform.RoleMenuItem})
	}
	return s.dropdown(gtx, f, toggle, menu{items: items, list: &s.apps.list, bounds: s.appMenuBounds(gtx)})
}
