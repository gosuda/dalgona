//go:build gui

package decisions

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"image"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gioui.org/io/input"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	fileMethod     = "item/fileChange/requestApproval"
	questionMethod = "item/tool/requestUserInput"
	requestID      = "req-decision-1"
	itemID         = "item-decision-1"
	turnID         = "turn-1"
)

var thread = state.ThreadKey{Endpoint: guitest.EndpointID, Thread: guitest.ThreadID}

type card struct {
	name      string
	method    string
	params    any
	title     string
	actions   []string
	component int
	blocked   []string
}

func Cases() []cases.Case {
	return append(approvals(), questions()...)
}

func (c card) history(f *guitest.Fixture) error {
	turn := rpc.HistoryTurn{
		TurnID: turnID, TurnRevision: "decision-turn", Status: rpc.StatusInProgress,
		StartedAt: guitest.BaseUnix - 30, ItemsComplete: true,
	}
	var kind string
	meta := map[string]any{"status": rpc.StatusInProgress}
	switch c.method {
	case questionMethod:
		kind, meta["tool"] = rpc.KindDynamic, "question"
		if c.component == 16 {
			turn.StartedAt, meta["tool"] = 0, "ask"
		}
	case fileMethod:
		kind = rpc.KindFileChange
	}
	if kind != "" {
		item, err := f.Item(itemID, kind, meta)
		if err != nil {
			return err
		}
		turn.Items, turn.NextItemIndex = []rpc.ItemHeader{item}, 1
	}
	f.Turns = []rpc.HistoryTurn{turn}
	return nil
}

func (c card) scene(step string, interact func(*testing.T, *guitest.Rig)) cases.Case {
	example := cases.Case{Component: c.component, Route: "approval", State: c.name, Step: step}
	if c.component == 16 {
		example.Route = "question"
	}
	example.Scene.Setup = c.history
	example.Exercise = func(t *testing.T, r *guitest.Rig) {
		c.requestReady(t, r)
		target := c.stage(t, r)
		if interact != nil {
			interact(t, r)
		}
		c.finish(t, r, target, step)
	}
	return example
}

func (c card) requestReady(t *testing.T, r *guitest.Rig) {
	t.Helper()
	payload := c.params
	if offer, ok := payload.(rpc.ToolRequestUserInputParams); ok {
		raw, err := rpc.Marshal(offer)
		require(t, err)
		payload = raw
	}
	require(t, r.Fixture.Request(requestID, c.method, payload))
	req := waitFor(t, r, "actionable "+c.name, func(q state.RequestView) bool { return q.Actionable || q.Err != nil })
	if req.Method != c.method || req.Loading || req.Err != nil || req.Warning != nil || !bytes.Equal(req.Params, r.Fixture.Contents[requestID]) {
		t.Fatalf("wrong request for %s: %+v", c.name, req)
	}
	if c.method == questionMethod {
		c.checkOffer(t, r, req)
	}
	unanswered(t, r)
}

func (c card) checkOffer(t *testing.T, r *guitest.Rig, req state.RequestView) {
	t.Helper()
	offer, err := rpc.DecodeInputOffer(req.Params)
	require(t, err)
	if !reflect.DeepEqual(offer, c.params) || req.Turn != turnID || req.Item != itemID || req.QuestionCount != len(offer.Questions) {
		t.Fatalf("%s lost the offer or its verified call identity", c.name)
	}
	structured := offer.Structured()
	if structured != (c.component == 16) || structured != !req.ReceivedAt.IsZero() {
		t.Fatalf("%s has the wrong request clock", c.name)
	}
	if structured {
		require(t, r.Advance(req.ReceivedAt.Sub(r.Now)))
	}
}

func inspectionViewport(metric unit.Metric) image.Point {
	reference := image.Pt(1280, 900)
	return image.Pt(metric.Dp(unit.Dp(reference.X)), metric.Sp(unit.Sp(reference.Y)))
}

func (c card) stage(t *testing.T, r *guitest.Rig) image.Point {
	t.Helper()
	target := r.Size
	if target == image.Pt(320, 320) {
		c.compactStatus(t, r)
	}
	resize(t, r, inspectionViewport(r.Metric))
	c.inspect(t, r)
	return target
}

func (c card) compactStatus(t *testing.T, r *guitest.Rig) {
	t.Helper()
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleDialog && n.Name == c.title && !n.Bounds.Empty() {
			return
		}
	}
	status := "Waiting · needs approval"
	v, ok := r.View.Thread(thread)
	if !ok || len(v.Requests) != 1 {
		t.Fatal("compact view lost its pending decision")
	}
	if v.Requests[0].Answered {
		status = "Working"
	} else if c.method == questionMethod {
		status = "Waiting · needs an answer"
	}
	checkWindowStatus(t, r, status)
}

func checkWindowStatus(t *testing.T, r *guitest.Rig, status string) {
	t.Helper()
	if !slices.ContainsFunc(r.Nodes, func(n input.SemanticNode) bool {
		return n.Desc.Label == status && !n.Desc.Bounds.Empty() && n.Desc.Bounds.In(image.Rectangle{Max: r.Size})
	}) {
		t.Fatalf("no in-window %q status in %v", status, r.Size)
	}
}

func (c card) inspect(t *testing.T, r *guitest.Rig) {
	t.Helper()
	dialog := r.Access.Find(t, c.title, platform.RoleDialog)
	if c.component == 16 {
		c.inspectAsk(t, r, dialog)
	} else {
		heading := r.Access.Find(t, c.title, platform.RoleHeading)
		checkHeading(t, dialog, heading)
		if !strings.HasSuffix(heading.Description, " · on Local") {
			t.Fatalf("%s: heading lost the endpoint: %q", c.name, heading.Description)
		}
	}
	if params, ok := c.params.(rpc.CommandExecutionRequestApprovalParams); ok && len(c.blocked) == 0 {
		inspectCommand(t, r, params)
	}
	c.checkThreadGrant(t, r, dialog.ID)
	c.checkActions(t, r, dialog.ID)
}

func checkHeading(t *testing.T, dialog, heading platform.SemanticNode) {
	t.Helper()
	if dialog.Bounds.Empty() || heading.Bounds.Empty() || heading.Parent != dialog.ID || !heading.Bounds.In(dialog.Bounds) {
		t.Fatalf("%s: heading %v outside dialog %v", heading.Name, heading.Bounds, dialog.Bounds)
	}
}

func (c card) inspectAsk(t *testing.T, r *guitest.Rig, dialog platform.SemanticNode) {
	t.Helper()
	p := c.params.(rpc.ToolRequestUserInputParams)
	q := p.Questions[0]
	checkHeading(t, dialog, askHeading(t, r, q.Header, fmt.Sprintf("1 of %d · 5:00", len(p.Questions))))
	if r.Access.Find(t, "Prompt", platform.RoleDocument).Value != q.Question || r.Access.Find(t, "Question", platform.RoleDocument).Value != q.Header {
		t.Fatalf("%s lost the first question or header", c.name)
	}
}

func (c card) checkThreadGrant(t *testing.T, r *guitest.Rig, dialog platform.NodeID) {
	t.Helper()
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleButton && n.Name == "Accept for thread" && n.Parent == dialog && !slices.Contains(c.actions, "Accept for thread") {
			t.Fatalf("%s: unexpected action %q: %+v", c.name, n.Name, n)
		}
	}
}

func (c card) checkActions(t *testing.T, r *guitest.Rig, dialog platform.NodeID) {
	t.Helper()
	for i, name := range c.actions {
		parent := dialog
		if c.component == 16 && i > 0 {
			header := c.params.(rpc.ToolRequestUserInputParams).Questions[0].Header
			parent = r.Access.Find(t, header, platform.RoleDocument).ID
		}
		n := r.Access.Find(t, name, platform.RoleButton)
		if n.Parent != parent || n.Disabled != slices.Contains(c.blocked, name) {
			t.Fatalf("%s: wrong action %+v", c.name, n)
		}
		checkActionBounds(t, r, n)
	}
}

func checkActionBounds(t *testing.T, r *guitest.Rig, n platform.SemanticNode) {
	t.Helper()
	if !n.Bounds.Empty() && n.Bounds.Dy() >= 24 {
		return
	}
	if r.Metric.PxPerSp == 1 || r.Size.Y >= inspectionViewport(r.Metric).Y {
		t.Fatalf("%q clipped to %v in %v", n.Name, n.Bounds, r.Size)
	}
	t.Logf("%q clipped to %v at enlarged text in %v", n.Name, n.Bounds, r.Size)
}

func inspectCommand(t *testing.T, r *guitest.Rig, params rpc.CommandExecutionRequestApprovalParams) {
	t.Helper()
	if got := r.Access.Find(t, "Command", platform.RoleCode).Value; got != params.Command {
		t.Fatalf("command %q, want %q", got, params.Command)
	}
	if params.Escalated && !r.HasLabel("outside the harness sandbox") {
		t.Fatal("escalated command lacks the sandbox warning")
	}
}

func (c card) finish(t *testing.T, r *guitest.Rig, target image.Point, step string) {
	t.Helper()
	before, ok := r.View.Thread(thread)
	if !ok {
		t.Fatal("decision lost the live thread before resize")
	}
	reply, replied := r.Fixture.Response(requestID)
	controls := r.Access.Tree.Snapshot()
	resize(t, r, target)
	after, ok := r.View.Thread(thread)
	if !ok || !slices.EqualFunc(before.Requests, after.Requests, sameRequest) || !slices.Equal(before.Resolved, after.Resolved) {
		t.Fatal("resizing changed pending or resolved decisions")
	}
	if got, sent := r.Fixture.Response(requestID); sent != replied || !reflect.DeepEqual(got, reply) {
		t.Fatalf("resizing changed the decision from %s to %s", reply, got)
	}
	if len(after.Resolved) != 0 {
		checkClosure(t, r, after.Resolved[0].Resolution)
		return
	}
	if len(after.Requests) != 1 {
		t.Fatalf("expected one live decision after resize, got %d", len(after.Requests))
	}
	c.checkRetained(t, r, controls)
	c.checkTarget(t, r, step, after.Requests[0])
}

func (c card) checkRetained(t *testing.T, r *guitest.Rig, before *platform.SemanticSnapshot) {
	t.Helper()
	var prefix string
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleDialog && n.Name == c.title {
			prefix = string(n.ID) + "/"
			continue
		}
		if prefix == "" || !strings.HasPrefix(string(n.ID), prefix) {
			continue
		}
		if prior, ok := before.Node(n.ID); ok {
			checkControl(t, prior, n)
		}
	}
}

func checkControl(t *testing.T, prior, n platform.SemanticNode) {
	t.Helper()
	if n.Name != prior.Name || n.Role != prior.Role || n.Description != prior.Description || n.Value != prior.Value || n.Checked != prior.Checked || n.Disabled != prior.Disabled {
		t.Fatalf("resize changed %q in the decision card: %+v", prior.Name, n)
	}
}

func (c card) checkTarget(t *testing.T, r *guitest.Rig, step string, req state.RequestView) {
	t.Helper()
	if r.Size == image.Pt(320, 320) {
		c.compactStatus(t, r)
		return
	}
	if c.component == 16 {
		c.checkAskTarget(t, r, step, req)
		return
	}
	dialog := r.Access.Find(t, c.title, platform.RoleDialog)
	checkHeading(t, dialog, r.Access.Find(t, c.title, platform.RoleHeading))
	c.checkThreadGrant(t, r, dialog.ID)
	if req.Answered {
		c.blocked = c.actions
	} else if step == "patch-arrived" || step == "retried" {
		c.blocked = nil
	}
	c.checkActions(t, r, dialog.ID)
}

func (c card) checkAskTarget(t *testing.T, r *guitest.Rig, step string, req state.RequestView) {
	t.Helper()
	left := "5:00"
	if step == "correction" || step == "corrected" {
		left = "4:30"
	}
	if req.Answered {
		checkSent(t, r, left)
		return
	}
	dialog := r.Access.Find(t, c.title, platform.RoleDialog)
	p := c.params.(rpc.ToolRequestUserInputParams)
	page, forward := 0, c.actions[0]
	if step == "scrolled" {
		page, forward = len(p.Questions)-1, "Review"
	}
	progress := fmt.Sprintf("%d of %d", page+1, len(p.Questions))
	checkHeading(t, dialog, askHeading(t, r, p.Questions[page].Header, progress+" · "+left))
	n := r.Access.Find(t, forward, platform.RoleButton)
	if n.Parent != dialog.ID || n.Disabled || n.Bounds.Dy() < 24 {
		t.Fatalf("%s unavailable on the final question page: %+v", forward, n)
	}
}

func checkClosure(t *testing.T, r *guitest.Rig, outcome string) {
	t.Helper()
	for _, n := range r.Access.Nodes {
		if n.Role == platform.RoleDialog && n.Name == "Answer this question" {
			t.Fatal("resizing restored a resolved question")
		}
	}
	checkTranscript(t, r, outcome)
}

func sameRequest(a, b state.RequestView) bool {
	return a.Key == b.Key && a.Method == b.Method && a.Arrival == b.Arrival && a.ReceivedAt.Equal(b.ReceivedAt) &&
		a.Details == b.Details && reflect.DeepEqual(a.Params, b.Params) && sameDisposition(a, b)
}

func sameDisposition(a, b state.RequestView) bool {
	return a.Loading == b.Loading && a.Actionable == b.Actionable && a.Answered == b.Answered &&
		reflect.DeepEqual(a.Warning, b.Warning) && errors.Is(a.Err, b.Err) && errors.Is(b.Err, a.Err)
}

func resize(t *testing.T, r *guitest.Rig, size image.Point) {
	t.Helper()
	r.Size = size
	require(t, r.Advance(0))
	require(t, r.Advance(0))
}

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, r *guitest.Rig, phase string, ready func(state.RequestView) bool) state.RequestView {
	t.Helper()
	var req state.RequestView
	err := r.Until(phase, func() bool {
		v, ok := r.View.Thread(thread)
		if !ok || len(v.Requests) != 1 {
			return false
		}
		req = v.Requests[0]
		return req.Key == (state.RequestKey{Thread: thread, Request: requestID}) && ready(req)
	})
	if err != nil {
		t.Fatalf("%v; request: %+v", err, req)
	}
	return req
}

func unanswered(t *testing.T, r *guitest.Rig) {
	t.Helper()
	v, ok := r.View.Thread(thread)
	if !ok || len(v.Requests) != 1 || v.Requests[0].Answered || len(v.Resolved) != 0 {
		t.Fatal("expected a single unanswered request")
	}
	if reply, sent := r.Fixture.Response(requestID); sent {
		t.Fatalf("unexpected reply: %s", reply)
	}
}

func sent(t *testing.T, r *guitest.Rig, want string) {
	t.Helper()
	waitFor(t, r, "pending confirmation of "+want, func(q state.RequestView) bool {
		reply, ok := r.Fixture.Response(requestID)
		raw, valid := reply.(jsontext.Value)
		return q.Answered && !q.Actionable && q.Warning == nil && ok && valid && string(raw) == want
	})
}
