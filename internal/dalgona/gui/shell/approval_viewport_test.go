//go:build gui

package shell_test

import (
	"encoding/json/jsontext"
	"image"
	"strings"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/io/semantic"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/composer"
	"github.com/gosuda/dalgona/internal/dalgona/gui/decision"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestLongApprovalDoesNotPushActionsBelowWindow(t *testing.T) {
	for _, height := range []int{600, 800} {
		window := image.Rect(0, 0, 900, height)
		for name, command := range map[string]string{
			"300 characters": strings.Repeat("make test ", 30),
			"40 lines":       strings.Repeat(`make test\n`, 39) + "make build",
		} {
			t.Run(window.Max.String()+name, func(t *testing.T) {
				checkApprovalViewport(t, window, command)
			})
		}
	}
}

func checkApprovalViewport(t *testing.T, window image.Rectangle, command string) {
	t.Helper()
	shaper, err := platform.NewShaper()
	if err != nil {
		t.Fatal(err)
	}
	dock, err := composer.New(composer.Host{})
	if err != nil {
		t.Fatal(err)
	}
	defer dock.Close()
	key := state.ThreadKey{Endpoint: "local", Thread: "t1"}
	request := state.RequestView{
		Key: state.RequestKey{Thread: key, Request: "r1"}, Method: "item/commandExecution/requestApproval", Actionable: true,
		Params: jsontext.Value(`{"threadId":"t1","turnId":"u1","itemId":"c1","startedAtMs":1,"command":"` + command + `","cwd":"/work/repo"}`),
	}
	link := client.Link{Endpoint: key.Endpoint, Generation: 1}
	view := state.Snapshot{
		Endpoints: []state.EndpointView{{ID: key.Endpoint, Link: link, Label: "local", Kind: client.EndpointLocal, Phase: client.PhaseConnected, Live: true}},
		Threads:   []*state.ThreadView{{Key: key, Link: link, Live: true, Thread: state.ThreadSummary{ID: key.Thread, Name: "Build"}, Requests: []state.RequestView{request}}},
	}
	app := shell.New(shell.Config{Shaper: shaper, Window: "main", SidebarWidth: 360, Parts: shell.Parts{Composer: dock, Request: decision.NewDock()}})
	app.Adopt(key)
	var router input.Router
	frame := shell.Frame{View: view.View(), Still: true}
	for i := range 2 {
		gtx := layout.Context{Ops: new(op.Ops), Source: router.Source(), Constraints: layout.Exact(window.Size()), Metric: unit.Metric{PxPerDp: 1, PxPerSp: 1}, Now: time.Unix(1, int64(i))}
		app.Layout(gtx, frame)
		router.Frame(gtx.Ops)
		checkApprovalActions(t, window, router.AppendSemantics(nil))
	}
}

func checkApprovalActions(t *testing.T, window image.Rectangle, nodes []input.SemanticNode) {
	t.Helper()
	buttons := make(map[string]image.Rectangle)
	for _, n := range nodes {
		if n.Desc.Class == semantic.Button {
			buttons[n.Desc.Label] = n.Desc.Bounds
		}
	}
	for _, label := range []string{"Accept", "Accept for thread", "Decline", "Cancel and interrupt"} {
		if b := buttons[label]; b.Empty() || !b.In(window) {
			t.Errorf("%s bounds %v outside window %v before scrolling", label, b, window)
		}
	}
}
