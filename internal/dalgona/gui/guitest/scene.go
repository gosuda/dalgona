//go:build gui

package guitest

import (
	"errors"
	"fmt"
	"image"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/text"

	"github.com/gosuda/dalgona/internal/dalgona/gui/access/accesstest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/composer"
	"github.com/gosuda/dalgona/internal/dalgona/gui/decision"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	gmath "github.com/gosuda/dalgona/internal/dalgona/gui/figure/math"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/record"
	"github.com/gosuda/dalgona/internal/dalgona/gui/manage"
	"github.com/gosuda/dalgona/internal/dalgona/gui/panel"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	"github.com/gosuda/dalgona/internal/dalgona/gui/transcript"
)

const WindowID state.WindowID = "render-window"

type Assets struct {
	Shaper     *text.Shaper
	mathFont   *gmath.Font
	mathText   gmath.TextFace
	figureText *figure.TextFaces
}

func LoadAssets() (Assets, error) {
	shaper, err := platform.NewShaper()
	if err != nil {
		return Assets{}, fmt.Errorf("load bundled shaper: %w", err)
	}
	data, err := platform.MathFontData()
	if err != nil {
		return Assets{}, fmt.Errorf("load bundled math font: %w", err)
	}
	font, err := gmath.ParseFont(data)
	if err != nil {
		return Assets{}, fmt.Errorf("parse bundled math font: %w", err)
	}
	mathText, err := gmath.NewTextFont(platform.MathTextFaceData()...)
	if err != nil {
		return Assets{}, fmt.Errorf("parse bundled math text faces: %w", err)
	}
	sans, mono, hangul := platform.FigureFaces()
	figureText, err := figure.NewTextFaces(figure.Fonts{Math: data, Sans: sans, Mono: mono, Hangul: hangul})
	if err != nil {
		return Assets{}, fmt.Errorf("parse bundled figure faces: %w", err)
	}
	return Assets{Shaper: shaper, mathFont: font, mathText: mathText, figureText: figureText}, nil
}

type Scene struct {
	Size                image.Point
	Density             float32
	TextScale           float32
	Theme               theme.Name
	Moving              bool
	Opaque              bool
	Inactive            bool
	SidebarWidth        int
	Empty               bool
	Draft               string
	Panel               string
	Label               string
	Setup               func(*Fixture) error
	ConfigureTranscript func(testing.TB, *transcript.Deps)
}

type Rig struct {
	*record.Recorder
	t           testing.TB
	Access      *accesstest.Frame
	Panels      *panel.Panels
	Owner       *state.Owner
	Shell       *shell.Shell
	Composer    *composer.Dock
	Transcript  *transcript.Transcript
	Fixture     *Fixture
	View        *state.View
	ObserveCall func(state.Call)
	frame       shell.Frame
	wake        chan struct{}
	clock       atomic.Int64
	released    map[state.ReadContent]bool
}

func New(t testing.TB, assets Assets, sc Scene) (*Rig, error) {
	t.Helper()
	r := &Rig{
		t: t, Access: accesstest.New(),
		wake:     make(chan struct{}, 1),
		released: make(map[state.ReadContent]bool),
		frame:    shell.Frame{Theme: sc.Theme, Still: !sc.Moving, Opaque: sc.Opaque, Inactive: sc.Inactive},
	}
	fixture, err := newFixture(t.Context(), sc, r.signal)
	if err != nil {
		return nil, err
	}
	r.Fixture = fixture
	r.Recorder = record.New(t, sc.Size, sc.Density, sc.TextScale)
	r.Now = time.Unix(BaseUnix, 0).UTC()
	r.clock.Store(r.Now.UnixNano())
	r.Owner = state.New(r.signal, t.TempDir())
	fixture.owner = r.Owner
	r.Composer, err = composer.New(composer.Host{Wake: r.signal})
	if err != nil {
		return nil, fmt.Errorf("create composer: %w", err)
	}
	deps := transcript.Deps{
		Math: assets.mathFont, MathText: assets.mathText, FigureText: assets.figureText, Wake: r.signal,
	}
	if sc.ConfigureTranscript != nil {
		sc.ConfigureTranscript(t, &deps)
	}
	r.Transcript = transcript.New(deps)
	fixture.hub = manage.NewHub(t.Context(), manage.Deps{
		Session: fixture, Lifecycle: fixture, Invalidate: r.signal, Choose: fixture.Choose,
		Now: func() time.Time { return time.Unix(0, r.clock.Load()).UTC() },
	})
	managed := manage.New(fixture.hub)
	r.Panels = panel.New(fixture.Notifications, fixture.Dialogs)
	routes := PanelRoutes(r.Panels, managed)
	r.Shell = shell.New(shell.Config{
		Shaper: assets.Shaper, Window: WindowID, Submit: r.submit, Wake: r.signal,
		SidebarWidth: sc.SidebarWidth, Announce: r.Access.Tree.Announce,
		Parts: shell.Parts{
			Transcript: r.Transcript, Composer: r.Composer, Request: decision.NewDock(),
			Panels: routes, Settlers: []shell.Settler{r.Panels},
		},
	})
	done := make(chan error, 1)
	go func() { done <- r.Owner.Run(t.Context(), fixture) }()
	t.Cleanup(func() {
		managed.Terminal.CloseSessions()
		managed.Files.Close()
		r.Composer.Close()
		r.Transcript.Close()
		if runErr := <-done; runErr != nil {
			t.Error(runErr)
		}
		fixture.stop()
	})
	if err := r.prepare(sc, routes); err != nil {
		return nil, err
	}
	return r, nil
}

func PanelRoutes(p *panel.Panels, m *manage.Panels) map[string]shell.Panel {
	routes := map[string]shell.Panel{
		"remote": m.Endpoints, "runner": m.Runner, "mcp": m.Servers, "files": m.Files, "terminal": m.Terminal,
		"doctor": m.Diagnostics, "failures": m.Failures, "rename": m.Rename, "archive": m.Archive, "archived": m.Archived,
		"changes": panel.NewChanges(),
	}
	for _, name := range panel.RouteNames() {
		routes[name] = p
	}
	return routes
}

func (r *Rig) prepare(sc Scene, routes map[string]shell.Panel) error {
	var thread state.ThreadKey
	if sc.Empty {
		if err := r.Until("empty window on the local endpoint", r.emptyWindowReady); err != nil {
			return err
		}
	} else {
		thread = state.ThreadKey{Endpoint: EndpointID, Thread: ThreadID}
		if err := r.openThread(thread, sc.Draft); err != nil {
			return err
		}
	}
	if sc.Panel == "" && sc.Label == "" {
		return nil
	}
	if sc.Panel != "" {
		if err := r.openPanel(sc, thread, routes); err != nil {
			return err
		}
	}
	return r.Wait(sc.Label)
}

func (r *Rig) emptyWindowReady() bool {
	eps := r.View.Endpoints()
	if len(eps) == 0 {
		return false
	}
	ep := eps[0]
	lane := r.View.Lane(ep.ID)
	return localSettingsReady(ep) && (lane.Loaded || lane.Err != nil || r.Fixture.holdingList && lane.Loading)
}

func localSettingsReady(ep state.EndpointView) bool {
	return ep.ID == EndpointID && ep.Live && ep.Config.Model != "" && len(ep.Models) > 0 && ep.Settings != nil && ep.SettingsErr == nil
}

func (r *Rig) openPanel(sc Scene, thread state.ThreadKey, routes map[string]shell.Panel) error {
	if sc.Panel != "status" && sc.Panel != "sandbox" && routes[sc.Panel] == nil {
		return fmt.Errorf("unknown desktop route %q", sc.Panel)
	}
	if sc.Label == "" {
		return fmt.Errorf("%s requires a target label", sc.Panel)
	}
	r.Shell.OpenPanel(shell.Route{Panel: sc.Panel, Thread: thread})
	return nil
}

func (r *Rig) openThread(thread state.ThreadKey, draft string) error {
	r.Shell.Adopt(thread)
	r.Owner.Submit(state.Connect{Endpoint: EndpointID})
	r.Owner.Submit(state.LoadThreads{Endpoint: EndpointID})
	r.Owner.Submit(state.OpenView{Window: WindowID, Thread: thread})
	if draft != "" {
		r.Owner.Submit(state.PutDraft{
			Key:   state.DraftKey{Endpoint: EndpointID, Window: WindowID, Thread: ThreadID},
			Draft: state.Draft{Text: draft, Revision: 1},
		})
	}
	if err := r.Until("live thread history", func() bool {
		tv, ok := r.View.Thread(thread)
		return ok && tv.Live && tv.HistoryComplete && r.View.Lane(EndpointID).Loaded
	}); err != nil {
		return err
	}
	if err := r.Fixture.emitAnnotations(); err != nil {
		return err
	}
	return r.Until("thread usage, sandbox and transcript pages", func() bool { return r.initialFrameReady(thread) })
}

func (r *Rig) initialFrameReady(thread state.ThreadKey) bool {
	tv, ok := r.View.Thread(thread)
	return ok && tv.Usage != nil && tv.Applied >= 2 && r.ContentReadsSettled(tv)
}

func (r *Rig) ContentReadsSettled(tv *state.ThreadView) bool {
	for read, released := range r.released {
		if released || read.Thread != tv.Key {
			continue
		}
		key := state.ContentKey{Item: read.Item, ContentID: read.ContentID, Offset: read.Offset}
		page, present := tv.Content(key)
		if !present || page.Loading {
			return false
		}
	}
	return true
}

func (r *Rig) submit(intent state.Intent) {
	switch i := intent.(type) {
	case state.Call:
		if r.ObserveCall != nil {
			r.ObserveCall(i)
		}
	case state.ReadContent:
		r.released[i] = false
	case state.ReleaseContentPage:
		read := state.ReadContent{Thread: i.Thread, Item: i.Key.Item, ContentID: i.Key.ContentID, Offset: i.Key.Offset}
		r.released[read] = true
	}
	r.Owner.Submit(intent)
}

func (r *Rig) signal() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *Rig) Advance(elapsed time.Duration) error {
	r.Now = r.Now.Add(elapsed)
	r.clock.Store(r.Now.UnixNano())
	r.View = r.Owner.View()
	r.frame.View = r.View
	gtx := r.Access.Begin(r.Begin())
	r.Shell.Layout(gtx, r.frame)
	r.End()
	r.Access.End(r.t, gtx)
	return r.Fixture.failure()
}

func (r *Rig) Until(description string, ready func() bool) error {
	deadline := time.After(3 * time.Second)
	stable := false
	r.signal()
	for range 80 {
		if err := r.Advance(0); err != nil {
			return err
		}
		if ready() {
			if stable {
				return nil
			}
			stable = true
			continue
		}
		stable = false
		at, wake := r.Router.WakeupTime()
		if wake && !at.After(r.Now) {
			continue
		}
		select {
		case <-r.wake:
		case <-deadline:
			return fmt.Errorf("timed out waiting for %s", description)
		}
	}
	return fmt.Errorf("%s did not settle in 80 frames", description)
}

func (r *Rig) UntilContent(description string, reads []state.ReadContent, ready func() bool) error {
	return r.Until(description, func() bool {
		for len(reads) > 0 {
			if !r.readAfterRelease(reads[0]) {
				return false
			}
			reads = reads[1:]
		}
		return ready()
	})
}

func (r *Rig) readAfterRelease(read state.ReadContent) bool {
	if released, tracked := r.released[read]; tracked {
		thread, ok := r.View.Thread(read.Thread)
		if !released || !ok {
			return false
		}
		key := state.ContentKey{Item: read.Item, ContentID: read.ContentID, Offset: read.Offset}
		if _, present := thread.Content(key); present {
			return false
		}
		delete(r.released, read)
	}
	r.Owner.Submit(read)
	return true
}

func (r *Rig) Wait(labels ...string) error {
	if len(labels) == 0 || slices.Contains(labels, "") {
		return errors.New("expected nonempty target labels")
	}
	return r.Until(fmt.Sprintf("labels %q", labels), func() bool {
		for _, label := range labels {
			if !r.HasLabel(label) {
				return false
			}
		}
		return true
	})
}

func (r *Rig) Input(events ...event.Event) error {
	r.Router.Queue(events...)
	return r.Advance(16 * time.Millisecond)
}

func (r *Rig) ScrollTranscriptUp() error {
	b := r.Access.Find(r.t, "Transcript", platform.RoleDocument).Bounds
	at := f32.Pt(float32(b.Min.X+b.Max.X)/2, float32(b.Min.Y+b.Max.Y)/2)
	return r.Input(pointer.Event{Kind: pointer.Scroll, Source: pointer.Mouse, Position: at, Scroll: f32.Pt(0, -float32(r.Size.Y))})
}

func (r *Rig) Key(name key.Name, mods key.Modifiers) error {
	press := key.Event{Name: name, Modifiers: mods, State: key.Press}
	if name == key.NameTab && (mods == 0 || mods == key.ModShift) {
		r.Router.WakeupTime()
		r.Router.Queue(input.SystemEvent{Event: press})
		if _, handled := r.Router.WakeupTime(); !handled {
			dir := key.FocusForward
			if mods == key.ModShift {
				dir = key.FocusBackward
			}
			r.Router.MoveFocus(dir)
			r.Router.RevealFocus(image.Rectangle{Max: r.Size})
		}
	} else {
		r.Router.Queue(press)
	}
	if err := r.Advance(16 * time.Millisecond); err != nil {
		return err
	}
	return r.Input(key.Event{Name: name, Modifiers: mods, State: key.Release})
}

func (r *Rig) Click(label string) error {
	n, ok := r.Button(label)
	if !ok || n.Desc.Disabled {
		return fmt.Errorf("enabled button %q not found", label)
	}
	b := n.Desc.Bounds.Intersect(image.Rectangle{Max: r.Size})
	if b.Empty() {
		return fmt.Errorf("button %q lies outside the window", label)
	}
	at := f32.Pt(float32(b.Min.X+b.Max.X)/2, float32(b.Min.Y+b.Max.Y)/2)
	return r.Input(
		pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
		pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Position: at},
	)
}
