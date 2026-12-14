//go:build gui

package shell

import (
	"gioui.org/layout"
	"gioui.org/text"

	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

type Env struct {
	Theme            theme.Name
	Shaper           *text.Shaper
	View             *state.View
	Submit           func(state.Intent)
	Window           state.WindowID
	Thread           state.ThreadKey
	Navigate         func(state.ThreadKey)
	Open             func(Route)
	Close            func()
	CloseWindow      func()
	Quote            func(string)
	Announce         func(platform.Announcement)
	Clipboard        func() platform.ClipboardReader
	Wake             func()
	Still            bool
	Opaque           bool
	Inactive         bool
	Modal            bool
	Docked           bool
	Deciding         bool
	TextInputFocused bool
	FindRequested    bool
}

type FindOpener interface {
	OpenFind()
}

type TextInputOwner interface {
	TextInputFocused(gtx layout.Context) bool
}

type ModalOwner interface {
	ModalActive() bool
}

type SessionIndicator interface {
	ActiveSession() bool
}

type LeaveGuard interface {
	RequestLeave(next Route) bool
}

type Quoter interface {
	InsertQuote(snippet string)
}

type Route struct {
	Panel   string
	Thread  state.ThreadKey
	Turn    string
	Context string
}
