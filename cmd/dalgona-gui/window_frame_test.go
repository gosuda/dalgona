//go:build gui

package main

import (
	"context"
	"image"
	"testing"

	"gioui.org/app"

	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/manage"
	"github.com/gosuda/dalgona/internal/dalgona/gui/panel"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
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

func TestSanitizeWindowFrameClampsMultiDisplayAndInvalidBounds(t *testing.T) {
	primary := image.Rect(0, 0, 1920, 1080)
	secondary := image.Rect(1920, 0, 3840, 1080)
	left := image.Rect(-1920, 0, 0, 1080)
	small := image.Rect(0, 0, 1024, 768)

	cases := []struct {
		name     string
		in       state.WindowFrame
		displays []image.Rectangle
		want     state.WindowFrame
	}{
		{
			name: "zero defaults",
			want: state.WindowFrame{Width: int(theme.WindowDefaultWidth), Height: int(theme.WindowDefaultHeight)},
		},
		{
			name: "below minimum",
			in:   state.WindowFrame{Width: 319, Height: 319},
			want: state.WindowFrame{Width: int(theme.WindowMinWidth), Height: int(theme.WindowMinHeight)},
		},
		{
			name: "exact minimum",
			in:   state.WindowFrame{Width: 320, Height: 320},
			want: state.WindowFrame{Width: 320, Height: 320},
		},
		{
			name: "max extent preserved",
			in:   state.WindowFrame{Width: maxFrameExtent, Height: maxFrameExtent, X: -maxFrameExtent, Y: maxFrameExtent, Placed: true},
			want: state.WindowFrame{Width: maxFrameExtent, Height: maxFrameExtent, X: -maxFrameExtent, Y: maxFrameExtent, Placed: true},
		},
		{
			name: "out of range size and coords reset",
			in:   state.WindowFrame{Width: maxFrameExtent + 1, Height: maxFrameExtent + 1, X: 99999, Y: -99999, Placed: true},
			want: state.WindowFrame{Width: int(theme.WindowDefaultWidth), Height: int(theme.WindowDefaultHeight)},
		},
		{
			name:     "exact right edge stays unclipped",
			in:       state.WindowFrame{Width: 1280, Height: 800, X: 640, Y: 280, Placed: true},
			displays: []image.Rectangle{primary},
			want:     state.WindowFrame{Width: 1280, Height: 800, X: 640, Y: 280, Placed: true},
		},
		{
			name:     "one px past right edge clamps back",
			in:       state.WindowFrame{Width: 1280, Height: 800, X: 641, Y: 281, Placed: true},
			displays: []image.Rectangle{primary},
			want:     state.WindowFrame{Width: 1280, Height: 800, X: 640, Y: 280, Placed: true},
		},
		{
			name:     "valid secondary monitor kept",
			in:       state.WindowFrame{Width: 900, Height: 700, X: 2100, Y: 100, Placed: true},
			displays: []image.Rectangle{primary, secondary},
			want:     state.WindowFrame{Width: 900, Height: 700, X: 2100, Y: 100, Placed: true},
		},
		{
			name:     "detached secondary clamps into primary",
			in:       state.WindowFrame{Width: 1280, Height: 800, X: 2500, Y: 120, Placed: true},
			displays: []image.Rectangle{primary},
			want:     state.WindowFrame{Width: 1280, Height: 800, X: 640, Y: 120, Placed: true},
		},
		{
			name:     "negative left monitor preserved",
			in:       state.WindowFrame{Width: 800, Height: 600, X: -1200, Y: 80, Placed: true},
			displays: []image.Rectangle{primary, left},
			want:     state.WindowFrame{Width: 800, Height: 600, X: -1200, Y: 80, Placed: true},
		},
		{
			name:     "oversized clamps to display",
			in:       state.WindowFrame{Width: 2560, Height: 1440, X: -50, Y: -20, Placed: true},
			displays: []image.Rectangle{small},
			want:     state.WindowFrame{Width: 1024, Height: 768, X: 0, Y: 0, Placed: true},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeWindowFrame(tc.in, tc.displays); got != tc.want {
				t.Fatalf("sanitizeWindowFrame(%+v) = %+v, want %+v", tc.in, got, tc.want)
			}
		})
	}
}

func startStateOwner(t *testing.T, dir string) (*lifecycleApp, context.CancelFunc, <-chan struct{}) {
	t.Helper()
	l := &lifecycleApp{port: &recordingPort{}, changed: make(chan struct{}, 1)}
	owner := state.New(func() {
		select {
		case l.changed <- struct{}{}:
		default:
		}
	}, dir)
	l.application = &application{
		ctx: t.Context(), open: map[state.WindowID]*window{}, presence: map[state.WindowID]presence{},
		owner: owner, observer: &observer{Owner: owner}, theme: loadPreference(dir, themeFile),
	}
	l.attachHub(manage.NewHub(t.Context(), manage.Deps{}))
	ctx, stop := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = owner.Run(ctx, l.port)
	}()
	return l, stop, stopped
}

func TestWindowFramePersistsAndRestoresAcrossSessions(t *testing.T) {
	dir := t.TempDir()
	l, stop1, stopped1 := startStateOwner(t, dir)
	win, err := newWindowWithFrame(l.application, "window-1", state.WindowFrame{Width: 960, Height: 640, X: 40, Y: 50, Placed: true})
	if err != nil {
		stop1()
		<-stopped1
		t.Fatal(err)
	}
	win.pxPerDp = 2
	l.owner.Submit(state.OpenView{Window: "window-1", Thread: labThread("t-1")})
	win.configureWindow(app.Config{Size: image.Pt(2000, 1400), Mode: app.Windowed, Focused: true})
	win.configureWindow(app.Config{Size: image.Pt(3840, 2160), Mode: app.Maximized, Focused: true})
	l.settled(t)
	stop1()
	<-stopped1

	l2, stop2, stopped2 := startStateOwner(t, dir)
	defer func() {
		stop2()
		<-stopped2
	}()
	l2.settled(t)
	var saved state.WindowFrame
	for _, wv := range l2.view().Windows() {
		if wv.ID == "window-1" {
			saved = wv.Frame
		}
	}
	want := state.WindowFrame{Width: 1000, Height: 700, X: 40, Y: 50, Placed: true, Maximized: true}
	if saved != want {
		t.Fatalf("persisted window frame after reload = %+v, want %+v", saved, want)
	}

	l2.displays = []image.Rectangle{image.Rect(0, 0, 1280, 800)}
	restoredWin, err := newWindowWithFrame(l2.application, "window-1", saved)
	if err != nil {
		t.Fatal(err)
	}
	if restoredWin.windowFrame != saved {
		t.Fatalf("restored window frame = %+v, want %+v", restoredWin.windowFrame, saved)
	}
}

func TestWindowPersistsDrawerWidthAndStartsClosed(t *testing.T) {
	dir := t.TempDir()
	l, stop1, stopped1 := startStateOwner(t, dir)
	win, err := newWindowWithFrame(l.application, "window-1", state.WindowFrame{Width: 1280, Height: 820})
	if err != nil {
		stop1()
		<-stopped1
		t.Fatal(err)
	}
	l.owner.Submit(state.OpenView{Window: "window-1", Thread: labThread("t-1")})
	win.persistDrawer(520)
	l.settled(t)
	stop1()
	<-stopped1

	l2, stop2, stopped2 := startStateOwner(t, dir)
	defer func() {
		stop2()
		<-stopped2
	}()
	l2.settled(t)
	var saved state.WindowFrame
	for _, wv := range l2.view().Windows() {
		if wv.ID == "window-1" {
			saved = wv.Frame
		}
	}
	if saved.DrawerWidth != 520 {
		t.Fatalf("persisted DrawerWidth = %d, want 520 (frame=%+v)", saved.DrawerWidth, saved)
	}
	restoredWin, err := newWindowWithFrame(l2.application, "window-1", saved)
	if err != nil {
		t.Fatal(err)
	}
	if restoredWin.frame.DrawerWidth() != 520 || restoredWin.frame.DrawerOpen() {
		t.Fatalf("restored drawer = (width=%d, open=%v), want (520, false)", restoredWin.frame.DrawerWidth(), restoredWin.frame.DrawerOpen())
	}
}

func TestAdoptHandlesEmptyThreadsSlice(t *testing.T) {
	a := &application{}
	if got := a.adopt(state.WindowView{ID: "window-1", Frame: state.WindowFrame{Width: 900, Height: 700}}); got != (state.ThreadKey{}) {
		t.Fatalf("adopt with empty threads = %+v, want zero ThreadKey", got)
	}
}

func TestChangesRouteUsesStandalonePanelInstance(t *testing.T) {
	p := panel.New(nil, nil)
	m := manage.New(manage.NewHub(t.Context(), manage.Deps{}))
	native, rendered := panelRoutes(p, m), guitest.PanelRoutes(p, m)
	checkWindowRoutes(t, native, rendered)
	for name, routes := range map[string]map[string]shell.Panel{
		"window": native,
		"render": rendered,
	} {
		ch := routes["changes"]
		if ch == nil {
			t.Fatalf("%s routes missing changes", name)
		}
		if ch == routes["settings"] {
			t.Fatalf("%s routes aliased changes with modal settings panel", name)
		}
		if _, ok := ch.(shell.TextInputOwner); !ok {
			t.Fatalf("%s changes panel (%T) does not implement shell.TextInputOwner", name, ch)
		}
	}
}

func checkWindowRoutes(t *testing.T, native, rendered map[string]shell.Panel) {
	t.Helper()
	if len(native) != len(rendered) {
		t.Fatalf("render routes = %d, window routes = %d", len(rendered), len(native))
	}
	for name, target := range native {
		if name != "changes" && (target == nil || target != rendered[name]) {
			t.Fatalf("render route %q does not use the window's panel", name)
		}
	}
}
