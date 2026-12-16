//go:build gui

package documents

import (
	"cmp"
	"fmt"
	"image"
	"strings"
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func Cases() []cases.Case {
	var gallery []cases.Case
	for _, group := range [][]cases.Case{transcripts(), documents(), changes(), reviews()} {
		gallery = append(gallery, group...)
	}
	return gallery
}

func require(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func turn(id string, items ...rpc.ItemHeader) rpc.HistoryTurn {
	return rpc.HistoryTurn{
		TurnID: id, TurnRevision: "revision-" + id, Status: rpc.StatusCompleted,
		StartedAt: guitest.BaseUnix - 45, CompletedAt: guitest.BaseUnix - 12, DurationMs: 33_000,
		NextItemIndex: len(items), ItemsComplete: true, Items: items,
	}
}

func message(text string) guitest.Scene {
	return guitest.Scene{Setup: func(f *guitest.Fixture) error {
		item, err := f.Item("reply", rpc.KindAgent, nil, guitest.Field{Name: "text", Data: text})
		if err != nil {
			return err
		}
		f.Turns = []rpc.HistoryTurn{turn("turn-1", item)}
		return nil
	}}
}

func thread(t *testing.T, r *guitest.Rig) *state.ThreadView {
	t.Helper()
	v, ok := r.View.Thread(state.ThreadKey{Endpoint: guitest.EndpointID, Thread: guitest.ThreadID})
	if !ok || !v.Live || v.Err != nil {
		t.Fatal("expected an open live document thread")
	}
	return v
}

func focusTranscript(t *testing.T, r *guitest.Rig) {
	t.Helper()
	tag := r.Transcript.FocusTag()
	r.Router.Source().Execute(key.FocusCmd{Tag: tag})
	require(t, r.Until("transcript keyboard focus", func() bool { return r.Router.Source().Focused(tag) }))
}

func roomForControls(t *testing.T, r *guitest.Rig) func() {
	t.Helper()
	size := r.Size
	r.Size = image.Pt(max(size.X, 1280), max(size.Y, int(800*r.Metric.PxPerSp)))
	require(t, r.Advance(0))
	return func() {
		r.Size = size
		require(t, r.Advance(0))
		require(t, r.Advance(0))
	}
}

func transcripts() []cases.Case {
	empty := guitest.Scene{Setup: func(f *guitest.Fixture) error {
		f.Turns = []rpc.HistoryTurn{}
		return nil
	}}
	history := guitest.Scene{Setup: longHistory}
	tools := guitest.Scene{Setup: adjacentTools}
	return []cases.Case{
		{Component: 3, Route: "transcript", State: "empty", Step: "open", Scene: empty, Exercise: func(t *testing.T, r *guitest.Rig) {
			if v := thread(t, r); !v.HistoryComplete || len(v.Turns) != 0 || v.ActiveTurn != "" {
				t.Fatal("expected an idle thread without history")
			}
			r.Access.Find(t, "Transcript", platform.RoleDocument)
		}},
		{Component: 3, Route: "transcript", State: "streaming", Step: "second-delta", Scene: empty, Exercise: stream},
		{Component: 3, Route: "transcript", State: "settled", Step: "complete-turn", Scene: empty, Exercise: settle},
		{Component: 3, Route: "transcript", State: "long-history", Step: "detached", Scene: history, Exercise: detached},
		{Component: 3, Route: "transcript", State: "long-history", Step: "jump-to-latest", Scene: history, Exercise: jump},
		{Component: 3, Route: "transcript", State: "find", Step: "wrap-backward", Scene: message("First needle\n\nSecond needle"), Exercise: find},
		{Component: 3, Route: "transcript", State: "selection", Step: "copy-range", Scene: message("## 시작\n\nA **small** change\n\n## 끝"), Exercise: selectRange},
		{Component: 3, Route: "transcript", State: "tool-output", Step: "folded", Scene: tools, Exercise: folded},
		{Component: 3, Route: "transcript", State: "tool-output", Step: "expanded", Scene: tools, Exercise: expanded},
		{Component: 3, Route: "transcript", State: "spilled-output", Step: "read-source-bytes", Scene: guitest.Scene{Setup: spill}, Exercise: sourceBytes},
	}
}

const liveText = "Checking the layout · 검토 중"

func stream(t *testing.T, r *guitest.Rig) {
	t.Helper()
	beginTurn(t, r)
	appendReply(t, r)
}

func beginTurn(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Fixture.Notify("turn/started", map[string]any{"turn": map[string]any{"id": "live", "status": rpc.StatusInProgress, "startedAt": guitest.BaseUnix}}))
	require(t, r.Until("active turn", func() bool {
		return thread(t, r).ActiveTurn == "live"
	}))
}

func appendReply(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Fixture.Notify("item/started", map[string]any{"turnId": "live", "item": rpc.ItemHeader{ID: "answer", Type: rpc.KindAgent, ItemRevision: "draft"}}))
	for _, delta := range []string{"Checking the layout", " · 검토 중"} {
		require(t, r.Fixture.Notify("item/agentMessage/delta", map[string]string{"turnId": "live", "itemId": "answer", "delta": delta}))
	}
	require(t, r.Until("streamed message", func() bool {
		for _, n := range r.Access.Nodes {
			if n.Role == platform.RoleDocument && n.Value == liveText {
				return true
			}
		}
		return false
	}))
	v := thread(t, r)
	last := v.Turns[len(v.Turns)-1]
	if !singleProvisionalReply(last) {
		t.Fatalf("deltas did not produce a single provisional reply: %+v", last)
	}
	r.Access.Find(t, "Transcript", platform.RoleDocument)
}

func singleProvisionalReply(last state.TurnView) bool {
	return last.ID == "live" && last.Status == rpc.StatusInProgress &&
		len(last.Items) == 1 && last.Items[0].Provisional &&
		last.Items[0].Key.Item == "answer" && string(last.Items[0].Tail) == liveText
}

func settle(t *testing.T, r *guitest.Rig) {
	const final = "Layout checked · 검토 완료"
	item, err := r.Fixture.Item("answer", rpc.KindAgent, nil, guitest.Field{Name: "text", Data: final})
	require(t, err)
	stream(t, r)
	require(t, r.Fixture.Notify("item/completed", map[string]any{"turnId": "live", "item": item}))
	require(t, r.Fixture.Notify("turn/completed", map[string]any{"turn": map[string]any{"id": "live", "status": rpc.StatusCompleted, "completedAt": guitest.BaseUnix}}))
	require(t, r.Until("settled replacement", func() bool {
		return thread(t, r).ActiveTurn == "" && r.HasLabel(final)
	}))
	v := thread(t, r)
	if len(v.Turns) != 1 || v.Turns[0].Status != rpc.StatusCompleted || len(v.Turns[0].Items) != 1 || v.Turns[0].Items[0].Provisional || r.HasLabel(liveText) {
		t.Fatal("completed reply did not replace the provisional row")
	}
}

func longHistory(f *guitest.Fixture) error {
	f.Turns = make([]rpc.HistoryTurn, 18)
	for i := range f.Turns {
		id := fmt.Sprintf("section-%02d", len(f.Turns)-i)
		item, err := f.Item(id, rpc.KindAgent, nil, guitest.Field{Name: "text", Data: "## " + id + "\n\n" + strings.Repeat("Compare the sidebar and the editor. ", 5)})
		if err != nil {
			return err
		}
		f.Turns[i] = turn(id, item)
	}
	return nil
}

const jumpLabel = "Jump to latest · 1 new"

func detached(t *testing.T, r *guitest.Rig) {
	t.Helper()
	require(t, r.Wait("section-18"))
	beginTurn(t, r)
	focusTranscript(t, r)
	require(t, r.Key(key.NameHome, 0))
	require(t, r.Wait("Jump to latest", "section-01"))
	first := r.Access.Find(t, "section-01", platform.RoleHeading)
	if r.Size.X >= 900 && first.Bounds.Empty() {
		t.Fatal("Home did not reveal the initial history heading")
	}
	appendReply(t, r)
	require(t, r.Wait(jumpLabel))
	after := r.Access.Find(t, "section-01", platform.RoleHeading)
	if after.ID != first.ID || after.Bounds != first.Bounds || !r.Router.Source().Focused(r.Transcript.FocusTag()) {
		t.Fatalf("new output displaced the detached reader: %v -> %v", first.Bounds, after.Bounds)
	}
}

func jump(t *testing.T, r *guitest.Rig) {
	restore := roomForControls(t, r)
	detached(t, r)
	require(t, r.Click(jumpLabel))
	require(t, r.Until("latest message revealed", func() bool {
		for _, n := range r.Access.Nodes {
			if n.Role == platform.RoleDocument && n.Value == liveText && !n.Bounds.Empty() {
				return true
			}
		}
		return false
	}))
	restore()
	if r.HasLabel("Jump to latest") || r.Router.Source().Focused(r.Transcript.FocusTag()) {
		t.Fatal("jump left unread output or kept focus on the transcript container")
	}
}

func find(t *testing.T, r *guitest.Rig) {
	require(t, r.Wait("First needle", "Second needle"))
	focusTranscript(t, r)
	require(t, r.Key("F", key.ModShortcut))
	require(t, r.Wait("Find in transcript"))
	require(t, r.Input(key.EditEvent{Text: "needle"}))
	require(t, r.Wait("1/2"))
	require(t, r.Key(key.NameReturn, key.ModShift))
	require(t, r.Wait("2/2"))
	checkFindField(t, r)
	for _, n := range r.Access.Nodes {
		if n.Value == "Second needle" && n.Selection.Start == 7 && n.Selection.End == 13 {
			return
		}
	}
	t.Fatal("Shift+Enter did not select the second match")
}

func checkFindField(t *testing.T, r *guitest.Rig) {
	t.Helper()
	field := r.Access.Find(t, "Find in transcript", platform.RoleTextField)
	if field.Value != "needle" || r.Access.Tree.Snapshot().Focus() != field.ID {
		t.Fatalf("Find lost query or focus: %+v", field)
	}
	if r.Size.X == 320 && r.Metric.PxPerSp == 2 && !field.Bounds.Empty() {
		t.Fatalf("expected clipped Find field at minimum size, got %v", field.Bounds)
	}
	if r.Size.X >= 900 && field.Bounds.Empty() {
		t.Fatal("Find field disappeared at desktop width")
	}
}

func selectRange(t *testing.T, r *guitest.Rig) {
	require(t, r.Wait("시작", "끝"))
	focusTranscript(t, r)
	first := r.Access.Find(t, "시작", platform.RoleHeading)
	last := r.Access.Find(t, "끝", platform.RoleHeading)
	span := platform.TextRange{Start: platform.TextPoint{Node: first.ID}, End: platform.TextPoint{Node: last.ID, Byte: len("끝")}}
	tree := r.Access.Tree
	require(t, tree.SelectTextRange(tree.Snapshot(), span))
	require(t, r.Advance(0))
	require(t, r.Key("C", key.ModShortcut))
	mime, content, ok := r.Router.WriteClipboard()
	if !ok || mime != "application/text" || string(content) != "시작\n\nA small change\n\n끝" {
		t.Fatalf("native selection produced %q %q", mime, content)
	}
}

func adjacentTools(f *guitest.Fixture) error {
	read, err := f.Item("read", rpc.KindMCP, map[string]any{"tool": "read_file", "status": rpc.StatusCompleted, "durationMs": 120},
		guitest.Field{Name: "result", Data: `{"content":[{"type":"text","text":"package layout"}]}`, JSON: true})
	if err != nil {
		return err
	}
	cmd, err := f.Item("run", rpc.KindCommand, map[string]any{"status": rpc.StatusCompleted, "exitCode": 0, "durationMs": 300},
		guitest.Field{Name: "command", Data: "go test ./layout"}, guitest.Field{Name: "aggregatedOutput", Data: "ok layout"})
	if err != nil {
		return err
	}
	f.Turns = []rpc.HistoryTurn{turn("turn-1", read, cmd)}
	return nil
}

const (
	layoutCommand = "$ go test ./layout"
	readOutput    = "package layout"
	testOutput    = "ok layout"
)

type toolPair struct {
	read, command         *platform.SemanticNode
	readCode, commandCode *platform.SemanticNode
}

func (p *toolPair) addDetails(t *testing.T, n *platform.SemanticNode, readOpen, commandOpen bool) {
	t.Helper()
	var open bool
	switch {
	case strings.Contains(n.Description, "read_file"):
		p.read, open = n, readOpen
	case strings.Contains(n.Description, layoutCommand):
		p.command, open = n, commandOpen
	default:
		t.Fatalf("unidentified Details control: %+v", n)
	}
	if n.Role != platform.RoleButton || n.Disabled || !n.Expandable || n.Expanded != open || n.Selected != open {
		t.Fatalf("want usable Details with expanded=%t for %q, got %+v", open, n.Description, n)
	}
}

func toolNodes(t *testing.T, r *guitest.Rig, readOpen, commandOpen bool) toolPair {
	t.Helper()
	var pair toolPair
	for i := range r.Access.Nodes {
		n := &r.Access.Nodes[i]
		switch {
		case n.Name == "Details":
			pair.addDetails(t, n, readOpen, commandOpen)
		case n.Role == platform.RoleCode:
			switch strings.TrimSpace(n.Value) {
			case readOutput:
				pair.readCode = n
			case testOutput:
				pair.commandCode = n
			}
		}
	}
	if (pair.readCode != nil) != readOpen || (pair.commandCode != nil) != commandOpen {
		t.Fatalf("want read_file output=%t and command output=%t, got %t and %t", readOpen, commandOpen, pair.readCode != nil, pair.commandCode != nil)
	}
	return pair
}

func stagedTools(t *testing.T, r *guitest.Rig, readOpen, commandOpen bool) toolPair {
	t.Helper()
	pair := toolNodes(t, r, readOpen, commandOpen)
	if pair.read == nil || pair.command == nil || pair.read.ID == pair.command.ID {
		t.Fatalf("expected distinct Details controls for read_file and the command, got %+v and %+v", pair.read, pair.command)
	}
	viewport := r.Access.Find(t, "Transcript", platform.RoleDocument).Bounds
	bottom := viewport.Min.Y
	for _, n := range [...]*platform.SemanticNode{pair.read, pair.readCode, pair.command, pair.commandCode} {
		if n == nil {
			continue
		}
		if n.Bounds.Empty() || !n.Bounds.In(viewport) || n.Bounds.Min.Y < bottom {
			t.Fatalf("expected %q %q below y=%d inside Transcript %v, got %v", n.Description, n.Value, bottom, viewport, n.Bounds)
		}
		bottom = n.Bounds.Max.Y
	}
	return pair
}

func closedTools(t *testing.T, r *guitest.Rig) platform.SemanticNode {
	t.Helper()
	require(t, r.Wait("read_file", "120 ms", layoutCommand, "exit 0", "300 ms", "1 line"))
	pair := stagedTools(t, r, false, false)
	if r.HasLabel(readOutput) || r.HasLabel(testOutput) {
		t.Fatal("a closed call exposed its output")
	}
	return *pair.read
}

func (p toolPair) visibleTargets(t *testing.T, viewport image.Rectangle) (bool, bool) {
	t.Helper()
	read := cmp.Or(p.readCode, p.read)
	command := cmp.Or(p.commandCode, p.command)
	readVisible := read != nil && read.Bounds.Overlaps(viewport)
	commandVisible := command != nil && command.Bounds.Overlaps(viewport)
	if readVisible && commandVisible && read.Bounds.Max.Y > command.Bounds.Min.Y {
		t.Fatalf("read_file %v must precede the command %v in Transcript %v", read.Bounds, command.Bounds, viewport)
	}
	return readVisible, commandVisible
}

func checkCapturedTools(t *testing.T, r *guitest.Rig, open bool) {
	t.Helper()
	var sawCommand bool
	for step := range 48 {
		viewport := r.Access.Find(t, "Transcript", platform.RoleDocument).Bounds
		if viewport.Empty() || !viewport.In(image.Rectangle{Max: r.Size}) {
			t.Fatalf("Transcript %v is not visible at %v", viewport, r.Size)
		}
		pair := toolNodes(t, r, open, open)
		read, command := pair.visibleTargets(t, viewport)
		sawCommand = sawCommand || command
		if sawCommand && read {
			return
		}
		if step == 0 {
			focusTranscript(t, r)
			require(t, r.Key(key.NameUpArrow, 0))
			continue
		}
		require(t, r.Key(key.NamePageUp, 0))
	}
	t.Fatalf("could not reveal both calls at %v with expanded=%t (saw command=%t)", r.Size, open, sawCommand)
}

func folded(t *testing.T, r *guitest.Rig) {
	restore := roomForControls(t, r)
	closedTools(t, r)
	restore()
	checkCapturedTools(t, r, false)
}

func expanded(t *testing.T, r *guitest.Rig) {
	restore := roomForControls(t, r)
	read := closedTools(t, r)
	r.Access.Request(t, read, platform.ActionActivate)
	require(t, r.Wait(readOutput))
	pair := stagedTools(t, r, true, false)
	if r.HasLabel(testOutput) {
		t.Fatal("opening read_file also exposed the command output")
	}
	r.Access.Request(t, *pair.command, platform.ActionActivate)
	require(t, r.Wait(readOutput, testOutput))
	stagedTools(t, r, true, true)
	restore()
	checkCapturedTools(t, r, true)
}
