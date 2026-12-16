//go:build gui

package transcript_test

import (
	"encoding/json/jsontext"
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	"gioui.org/f32"
	"gioui.org/io/input"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/decision"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
	"github.com/gosuda/dalgona/internal/dalgona/gui/transcript"
)

const (
	f2Endpoint       = client.EndpointID("/home/u/.dalgona")
	f2CommandMethod  = "item/commandExecution/requestApproval"
	f2QuestionMethod = "item/tool/requestUserInput"
	f2CommandParams  = `{"threadId":"t1","turnId":"u1","itemId":"c1","startedAtMs":1,"command":"echo ok","cwd":"/work/repo","reason":"check"}`
	f2QuestionParams = `{"threadId":"t1","turnId":"u1","itemId":"q1","isBlocking":true,"questions":[{"id":"q1","header":"Note","question":"Enter note","isOther":true,"isSecret":false,"multiSelect":false,"options":[]}]}`
)

type spyPanel struct {
	opens []shell.Route
}

func (p *spyPanel) Opened(r shell.Route) {
	p.opens = append(p.opens, r)
}

func (p *spyPanel) Layout(layout.Context, shell.Env) layout.Dimensions {
	return layout.Dimensions{Size: image.Pt(200, 120)}
}

type shellFocusRig struct {
	t          *testing.T
	shell      *shell.Shell
	transcript *transcript.Transcript
	dock       *decision.Dock
	help       *spyPanel
	changes    *spyPanel
	router     *input.Router
	now        time.Time
	size       image.Point
	intents    []state.Intent
	nodes      []input.SemanticNode
}

func newShellFocusRig(t *testing.T) *shellFocusRig {
	t.Helper()
	shaper, err := platform.NewShaper()
	if err != nil {
		t.Fatal(err)
	}
	tr := transcript.New(transcript.Deps{})
	t.Cleanup(tr.Close)
	dk := decision.NewDock()
	help := &spyPanel{}
	changes := &spyPanel{}
	rig := &shellFocusRig{
		t:          t,
		transcript: tr,
		dock:       dk,
		help:       help,
		changes:    changes,
		router:     new(input.Router),
		now:        time.Unix(1_800_000_000, 0),
		size:       image.Pt(1280, 900),
	}
	rig.shell = shell.New(shell.Config{
		Shaper: shaper,
		Window: "window-1",
		Submit: func(i state.Intent) { rig.intents = append(rig.intents, i) },
		Parts: shell.Parts{
			Transcript: tr,
			Request:    dk,
			Panels: map[string]shell.Panel{
				"help":    help,
				"changes": changes,
			},
		},
	})
	return rig
}

func (r *shellFocusRig) frame(v *state.View) {
	r.t.Helper()
	r.now = r.now.Add(16 * time.Millisecond)
	ops := new(op.Ops)
	gtx := layout.Context{
		Ops:         ops,
		Now:         r.now,
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(r.size),
		Source:      r.router.Source(),
	}
	r.shell.Layout(gtx, shell.Frame{Theme: theme.Night, View: v, Still: true})
	r.router.Frame(ops)
	r.nodes = r.router.AppendSemantics(r.nodes[:0])
}

func (r *shellFocusRig) settle(v *state.View) {
	r.frame(v)
	r.frame(v)
	r.frame(v)
}

func (r *shellFocusRig) press(v *state.View, name key.Name, mods key.Modifiers) {
	r.router.Queue(
		key.Event{Name: name, Modifiers: mods, State: key.Press},
		key.Event{Name: name, Modifiers: mods, State: key.Release},
	)
	r.frame(v)
}

func (r *shellFocusRig) click(v *state.View, label string, class semantic.ClassOp) {
	r.t.Helper()
	for _, n := range r.nodes {
		if n.Desc.Label == label && (class == semantic.Unknown || n.Desc.Class == class) {
			b := n.Desc.Bounds
			at := f32.Pt(float32(b.Min.X+b.Max.X)/2, float32(b.Min.Y+b.Max.Y)/2)
			r.router.Queue(
				pointer.Event{Kind: pointer.Press, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
				pointer.Event{Kind: pointer.Release, Source: pointer.Mouse, Buttons: pointer.ButtonPrimary, Position: at},
			)
			r.frame(v)
			return
		}
	}
	r.t.Fatalf("no semantic node %q (%v) among %v", label, class, r.labels())
}

func (r *shellFocusRig) labels() []string {
	out := make([]string, 0, len(r.nodes))
	for _, n := range r.nodes {
		if n.Desc.Label != "" {
			out = append(out, n.Desc.Label)
		}
	}
	return out
}

func (r *shellFocusRig) has(fragment string) bool {
	return slices.ContainsFunc(r.labels(), func(l string) bool { return strings.Contains(l, fragment) })
}

func (r *shellFocusRig) answers() []state.Answer {
	var out []state.Answer
	for _, i := range r.intents {
		if a, ok := i.(state.Answer); ok {
			out = append(out, a)
		}
	}
	return out
}

func f2View(reqMethod, reqParams string) (*state.View, state.ThreadKey) {
	tk := state.ThreadKey{Endpoint: f2Endpoint, Thread: "t1"}
	link := client.Link{Endpoint: f2Endpoint, Generation: 1}
	cmdHeader := rpc.ItemHeader{
		ID:           "cmd1",
		ItemRevision: "rev1",
		Type:         rpc.KindCommand,
		Metadata: map[string]jsontext.Value{
			"command": jsontext.Value(`"echo needle"`),
			"status":  jsontext.Value(`"completed"`),
		},
	}
	tv := &state.ThreadView{
		Key:             tk,
		Phase:           client.PhaseConnected,
		Live:            true,
		Link:            link,
		HistoryID:       "h1",
		HistoryComplete: true,
		Thread:          state.ThreadSummary{ID: "t1", Name: "Work"},
		Turns: []state.TurnView{{
			ID:            "u1",
			Status:        rpc.StatusCompleted,
			ItemsComplete: true,
			Items: []state.ItemView{{
				Key:    state.ItemKey{Turn: "u1", Item: "cmd1"},
				Header: cmdHeader,
				Field:  "output",
				Tail:   []byte("needle line\n"),
			}},
		}},
		Requests: []state.RequestView{{
			Key:        state.RequestKey{Thread: tk, Request: "req-1"},
			Method:     reqMethod,
			Params:     jsontext.Value(reqParams),
			Actionable: true,
			Arrival:    1,
		}},
	}
	snap := state.Snapshot{
		Endpoints: []state.EndpointView{{
			ID: f2Endpoint, Label: "local", Kind: client.EndpointLocal, Phase: client.PhaseConnected, Live: true, Link: link,
		}},
		Lanes: map[client.EndpointID]state.LaneView{
			f2Endpoint: {Loaded: true, Rows: []state.ThreadSummary{tv.Thread}},
		},
		Threads: []*state.ThreadView{tv},
	}
	return snap.View(), tk
}

func TestTranscriptFindSuppressesApprovalAndHelp(t *testing.T) {
	rig := newShellFocusRig(t)
	v, tk := f2View(f2CommandMethod, f2CommandParams)
	rig.shell.Adopt(tk)
	rig.settle(v)

	rig.press(v, "F", key.ModShortcut)
	rig.settle(v)
	if !rig.has("Find in transcript") {
		t.Fatalf("Transcript Find did not open; labels=%v", rig.labels())
	}

	rig.intents = nil
	rig.press(v, key.NameReturn, key.ModShortcut)
	rig.settle(v)
	if ans := rig.answers(); len(ans) != 0 {
		t.Fatalf("Cmd/Ctrl+Enter inside Transcript Find approved pending request: %+v", ans)
	}

	rig.press(v, "?", key.ModShift)
	rig.settle(v)
	if len(rig.help.opens) != 0 {
		t.Fatalf("typing ? inside Transcript Find opened Help: %+v", rig.help.opens)
	}
}

func TestTranscriptFullTextOverlaySuppressesApprovalAndHelp(t *testing.T) {
	rig := newShellFocusRig(t)
	v, tk := f2View(f2CommandMethod, f2CommandParams)
	rig.shell.Adopt(tk)
	rig.settle(v)

	rig.click(v, "Details", semantic.Button)
	rig.settle(v)
	rig.click(v, "Open full text", semantic.Button)
	rig.settle(v)
	if !rig.has("Full text") {
		t.Fatalf("Full text overlay did not mount; labels=%v", rig.labels())
	}

	rig.intents = nil
	rig.press(v, key.NameReturn, key.ModShortcut)
	rig.settle(v)
	if ans := rig.answers(); len(ans) != 0 {
		t.Fatalf("Cmd/Ctrl+Enter inside Full text overlay approved pending request: %+v", ans)
	}

	rig.press(v, "?", key.ModShift)
	rig.settle(v)
	if len(rig.help.opens) != 0 {
		t.Fatalf("typing ? while Full text overlay is open opened Help: %+v", rig.help.opens)
	}

	rig.press(v, "D", key.ModShortcut|key.ModShift)
	rig.settle(v)
	if rig.shell.DrawerOpen() {
		t.Fatal("Cmd/Ctrl+Shift+D opened inspection drawer while Full text overlay is open")
	}

	rig.press(v, "F", key.ModShortcut)
	rig.settle(v)
	rig.press(v, "?", key.ModShift)
	rig.settle(v)
	if len(rig.help.opens) != 0 {
		t.Fatalf("typing ? inside Full text Find opened Help: %+v", rig.help.opens)
	}

	rig.press(v, key.NameEscape, 0)
	rig.settle(v)
	if rig.has("Full text") {
		t.Fatal("Escape did not dismiss Full text overlay")
	}
}

func TestDecisionEditorsSuppressHelpShortcut(t *testing.T) {
	t.Run("declineNote", func(t *testing.T) {
		rig := newShellFocusRig(t)
		v, tk := f2View(f2CommandMethod, f2CommandParams)
		rig.shell.Adopt(tk)
		rig.settle(v)

		rig.click(v, "Decline with note…", semantic.Button)
		rig.settle(v)
		rig.press(v, "?", key.ModShift)
		rig.settle(v)
		if len(rig.help.opens) != 0 {
			t.Fatalf("typing ? inside Decline note opened Help: %+v", rig.help.opens)
		}
	})

	t.Run("questionAnswer", func(t *testing.T) {
		rig := newShellFocusRig(t)
		v, tk := f2View(f2QuestionMethod, f2QuestionParams)
		rig.shell.Adopt(tk)
		rig.settle(v)

		rig.click(v, "Answer for Note", semantic.Unknown)
		rig.settle(v)
		rig.press(v, "?", key.ModShift)
		rig.settle(v)
		if len(rig.help.opens) != 0 {
			t.Fatalf("typing ? inside Question answer opened Help: %+v", rig.help.opens)
		}
	})
}
