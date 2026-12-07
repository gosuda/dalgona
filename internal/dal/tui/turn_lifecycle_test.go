package tui

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	lifeSeeds = 128
	lifeSteps = 300
	lifeTrace = 48
)

type lifeTurn struct {
	id        string
	known     bool
	done      bool
	touched   bool
	startSeen bool
	serverEnd bool
	status    string
	items     []rpc.Item
}

type lifeRequest struct {
	id       string
	threadID string
	turn     string
	question bool
	method   string
	params   string
	answers  []chan requestAnswer
	open     bool
	resolved bool
	settled  bool
}

type lifeEvent struct {
	turn     string
	threadID string
	method   string
	params   string
	request  *lifeRequest
	resolves *lifeRequest
	item     *rpc.Item
	status   string
	fails    bool
}

type lifeSnapshot struct {
	active string
	ended  []string
}

type lifeServer struct {
	h *lifeHarness
}

func (s lifeServer) Call(_ context.Context, method string, params, result any) error {
	return s.h.call(method, params, result)
}

type lifeHarness struct {
	t         *testing.T
	rng       *rand.Rand
	m         model
	now       time.Time
	queue     []lifeEvent
	log       []lifeEvent
	replies   []resultMsg
	turns     []*lifeTurn
	byID      map[string]*lifeTurn
	active    *lifeTurn
	requests  []*lifeRequest
	inflight  int
	prompts   int
	children  int
	endState  string
	snapshots map[int]lifeSnapshot
	itemDone  map[string]bool
	tokens    []string
	seen      map[string]int
	keys      []string
	texts     []string
	trace     []string
}

var lifeCmdType = reflect.TypeFor[tea.Cmd]()

func TestTurnLifecycleHoldsUnderAnyEventOrder(t *testing.T) {
	t.Parallel()
	for seed := range uint64(lifeSeeds) {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				h := newLifeHarness(t, seed)
				for range lifeSteps {
					h.step()
				}
			})
		})
	}
}

func newLifeHarness(t *testing.T, seed uint64) *lifeHarness {
	h := &lifeHarness{
		t:         t,
		rng:       rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)),
		now:       time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC),
		byID:      map[string]*lifeTurn{},
		endState:  stateIdle,
		snapshots: map[int]lifeSnapshot{},
		itemDone:  map[string]bool{},
		seen:      map[string]int{},
	}
	h.m = newTestModel(lifeServer{h: h}, Options{})
	h.m.conn.clock = func() time.Time { return h.now }
	h.send("size", tea.WindowSizeMsg{Width: 100, Height: 30})
	h.send("thread t1", notificationMsg{method: "thread/started", params: []byte("{\"thread\":{\"id\":\"t1\",\"name\":\"demo\",\"preview\":\"\",\"status\":{\"type\":\"idle\"},\"turns\":[]}}")})
	return h
}

func (h *lifeHarness) logf(format string, args ...any) {
	h.trace = append(h.trace, fmt.Sprintf(format, args...))
	if len(h.trace) > lifeTrace {
		h.trace = h.trace[1:]
	}
}

func (h *lifeHarness) fail(format string, args ...any) {
	h.t.Helper()
	h.t.Fatalf("%s\nstate %q turn %q notice %q\nlast steps:\n%s", fmt.Sprintf(format, args...), h.m.thread.state, h.m.thread.turnID, h.m.notice, strings.Join(h.trace, "\n"))
}

func (h *lifeHarness) send(label string, msg tea.Msg) {
	h.logf("%s", label)
	updated, command := h.m.Update(msg)
	h.m = updated.(model)
	h.run(command)
}

func (h *lifeHarness) run(command tea.Cmd) {
	if command == nil {
		return
	}
	switch msg := command().(type) {
	case nil:
	case resultMsg:
		h.replies = append(h.replies, msg)
	default:
		value := reflect.ValueOf(msg)
		if value.Kind() != reflect.Slice || value.Type().Elem() != lifeCmdType {
			return
		}
		for i := range value.Len() {
			next, _ := value.Index(i).Interface().(tea.Cmd)
			h.run(next)
		}
	}
}

func (h *lifeHarness) call(method string, params, result any) error {
	switch method {
	case "turn/start":
		h.inflight++
		return h.startTurn(result)
	case "turn/steer":
		steer, _ := params.(rpc.TurnSteerParams)
		if h.active == nil || steer.ExpectedTurnID != h.active.id {
			return errors.New("no running turn to steer")
		}
		return nil
	case "turn/interrupt":
		interrupt, _ := params.(rpc.TurnInterruptParams)
		return h.interrupt(interrupt)
	case "thread/resume":
		response, _ := result.(*rpc.ThreadResumeResponse)
		h.resume(response)
		return nil
	}
	return fmt.Errorf("%s is not served here", method)
}

func (h *lifeHarness) startTurn(result any) error {
	if h.active != nil {
		return fmt.Errorf("turn %s is running", h.active.id)
	}
	if h.rng.IntN(8) == 0 {
		return errors.New("model unavailable")
	}
	turn := h.newTurn()
	response, _ := result.(*rpc.TurnStartResponse)
	response.Turn = rpc.Turn{ID: turn.id, Status: "inProgress"}
	return nil
}

func (h *lifeHarness) newTurn() *lifeTurn {
	turn := &lifeTurn{id: fmt.Sprintf("turn-%d", len(h.turns)+1)}
	h.turns = append(h.turns, turn)
	h.byID[turn.id] = turn
	h.active = turn
	h.queue = append(h.queue, h.script(turn)...)
	return turn
}

func (h *lifeHarness) interrupt(params rpc.TurnInterruptParams) error {
	if err := h.refuseInterrupt(params); err != nil {
		return err
	}
	turn := h.active
	h.queue = slices.DeleteFunc(h.queue, func(event lifeEvent) bool { return dropOnInterrupt(event, turn.id) })
	for _, request := range h.requests {
		if request.turn == turn.id && len(request.answers) > 0 && !request.settled {
			request.settled = true
			h.queue = append(h.queue, h.resolve(request, "interrupted"))
		}
	}
	turn.status = "interrupted"
	h.queue = append(h.queue, h.completion(turn.id, "interrupted"))
	return nil
}

func (h *lifeHarness) refuseInterrupt(params rpc.TurnInterruptParams) error {
	switch {
	case params.TurnID == "":
		return errors.New("missing turnId")
	case params.ThreadID != "t1" || h.active == nil || params.TurnID != h.active.id || h.rng.IntN(3) == 0:
		return fmt.Errorf("turn %s is not running", params.TurnID)
	}
	return nil
}

func dropOnInterrupt(event lifeEvent, turn string) bool {
	drop := event.turn == turn && event.method != "turn/started"
	if drop && event.request != nil {
		event.request.settled = true
	}
	return drop
}

func (h *lifeHarness) resume(response *rpc.ThreadResumeResponse) {
	status := rpc.ThreadStatus{Type: "idle"}
	var snapshot lifeSnapshot
	var turns []rpc.Turn
	for _, turn := range h.turns {
		state := turn.status
		if !turn.serverEnd {
			state = "inProgress"
			status = rpc.ThreadStatus{Type: "active"}
			snapshot.active = turn.id
		} else {
			snapshot.ended = append(snapshot.ended, turn.id)
		}
		turns = append(turns, rpc.Turn{ID: turn.id, Status: state, Items: slices.Clone(turn.items)})
	}
	response.Thread = rpc.Thread{ID: "t1", Name: "demo", Status: status, Turns: turns}
	h.snapshots[h.m.pending.seq] = snapshot
}

func (h *lifeHarness) note(turn, method, params string) lifeEvent {
	return lifeEvent{turn: turn, threadID: "t1", method: method, params: params}
}

func (h *lifeHarness) completion(turn, status string) lifeEvent {
	event := h.note(turn, "turn/completed", fmt.Sprintf("{\"threadId\":\"t1\",\"turn\":{\"id\":%q,\"items\":[],\"status\":%q}}", turn, status))
	event.status = status
	return event
}

func (h *lifeHarness) script(turn *lifeTurn) []lifeEvent {
	id := turn.id
	events := []lifeEvent{h.note(id, "turn/started", fmt.Sprintf("{\"threadId\":\"t1\",\"turn\":{\"id\":%q,\"items\":[],\"status\":\"inProgress\"}}", id))}
	for i := range 1 + h.rng.IntN(4) {
		events = append(events, h.segment(id, fmt.Sprintf("%s-i%d", id, i))...)
	}
	turn.status = []string{"completed", "completed", "failed", "interrupted"}[h.rng.IntN(4)]
	if turn.status == "failed" {
		failure := h.note(id, "error", fmt.Sprintf("{\"threadId\":\"t1\",\"turnId\":%q,\"willRetry\":false,\"error\":{\"message\":\"stream reset\"}}", id))
		failure.fails = true
		events = append(events, failure)
	}
	return append(events, h.completion(id, turn.status))
}

func (h *lifeHarness) itemNote(turn, method string, item rpc.Item, body string) lifeEvent {
	event := h.note(turn, method, fmt.Sprintf("{\"threadId\":\"t1\",\"turnId\":%q,\"item\":%s}", turn, body))
	if method == "item/completed" {
		event.item = &item
	}
	return event
}

func (h *lifeHarness) delta(turn, method, item, text string) lifeEvent {
	return h.note(turn, method, fmt.Sprintf("{\"threadId\":\"t1\",\"turnId\":%q,\"itemId\":%q,\"delta\":%q}", turn, item, text))
}

func (h *lifeHarness) segment(turn, item string) []lifeEvent {
	switch h.rng.IntN(7) {
	case 0:
		return h.answerSegment(turn, item)
	case 1:
		return h.commandSegment(turn, item)
	case 2:
		started := fmt.Sprintf("{\"type\":\"reasoning\",\"id\":%q,\"text\":\"\"}", item)
		return []lifeEvent{
			h.itemNote(turn, "item/started", rpc.Item{}, started),
			h.delta(turn, "item/reasoning/textDelta", item, "think-"+item),
			h.itemNote(turn, "item/completed", rpc.Item{Type: "reasoning", ID: item, Text: "think-" + item}, fmt.Sprintf("{\"type\":\"reasoning\",\"id\":%q,\"text\":%q}", item, "think-"+item)),
		}
	case 3:
		return []lifeEvent{h.note(turn, "turn/plan/updated", fmt.Sprintf("{\"threadId\":\"t1\",\"turnId\":%q,\"plan\":[{\"step\":%q,\"status\":\"inProgress\"}]}", turn, "step-"+item))}
	case 5:
		todo := fmt.Sprintf("{\"type\":\"dynamicToolCall\",\"id\":%q,\"tool\":\"todo\",\"arguments\":{\"items\":[]},\"status\":%%q}", item)
		return []lifeEvent{
			h.itemNote(turn, "item/started", rpc.Item{}, fmt.Sprintf(todo, "inProgress")),
			h.itemNote(turn, "item/completed", rpc.Item{Type: "dynamicToolCall", ID: item, Tool: "todo", Status: "completed"}, fmt.Sprintf(todo, "completed")),
		}
	case 4:
		return []lifeEvent{
			h.note(turn, "dalgona/retry/wait", fmt.Sprintf("{\"threadId\":\"t1\",\"turnId\":%q,\"remainingMs\":4000}", turn)),
			h.note(turn, "error", fmt.Sprintf("{\"threadId\":\"t1\",\"turnId\":%q,\"willRetry\":true,\"error\":{\"message\":\"rate limited\"}}", turn)),
			h.note(turn, "dalgona/retry/wait", fmt.Sprintf("{\"threadId\":\"t1\",\"turnId\":%q,\"remainingMs\":0}", turn)),
		}
	default:
		return h.decisionSegment(turn, item)
	}
}

func (h *lifeHarness) answerSegment(turn, item string) []lifeEvent {
	token := "ans-" + item
	h.tokens = append(h.tokens, token)
	text := token + " done"
	return []lifeEvent{
		h.itemNote(turn, "item/started", rpc.Item{}, fmt.Sprintf("{\"type\":\"agentMessage\",\"id\":%q,\"text\":\"\"}", item)),
		h.delta(turn, "item/agentMessage/delta", item, token+" "),
		h.delta(turn, "item/agentMessage/delta", item, "done"),
		h.itemNote(turn, "item/completed", rpc.Item{Type: "agentMessage", ID: item, Text: text}, fmt.Sprintf("{\"type\":\"agentMessage\",\"id\":%q,\"text\":%q}", item, text)),
	}
}

func (h *lifeHarness) commandSegment(turn, item string) []lifeEvent {
	command := "echo cmd-" + item
	h.tokens = append(h.tokens, "cmd-"+item)
	events := []lifeEvent{h.itemNote(turn, "item/started", rpc.Item{}, fmt.Sprintf("{\"type\":\"commandExecution\",\"id\":%q,\"command\":%q,\"commandActions\":[],\"cwd\":\"/work\",\"status\":\"inProgress\",\"aggregatedOutput\":null}", item, command))}
	if h.rng.IntN(2) == 0 {
		request := h.request("t1", turn, "item/commandExecution/requestApproval", fmt.Sprintf("{\"threadId\":\"t1\",\"turnId\":%q,\"itemId\":%q,\"startedAtMs\":1,\"command\":%q}", turn, item, command), false)
		events = append(events, request, h.resolve(request.request, h.resolution()))
	}
	exit := 0
	done := rpc.Item{Type: "commandExecution", ID: item, Command: command, Cwd: "/work", Status: "completed", Output: "out-" + item, ExitCode: &exit}
	return append(events,
		h.delta(turn, "item/commandExecution/outputDelta", item, "out-"+item+"\n"),
		h.itemNote(turn, "item/completed", done, fmt.Sprintf("{\"type\":\"commandExecution\",\"id\":%q,\"command\":%q,\"commandActions\":[],\"cwd\":\"/work\",\"status\":\"completed\",\"aggregatedOutput\":%q,\"exitCode\":0}", item, command, "out-"+item)),
	)
}

func (h *lifeHarness) decisionSegment(turn, item string) []lifeEvent {
	var request lifeEvent
	if h.rng.IntN(2) == 0 {
		request = h.request("t1", turn, "item/fileChange/requestApproval", fmt.Sprintf("{\"threadId\":\"t1\",\"turnId\":%q,\"itemId\":%q,\"startedAtMs\":1,\"reason\":\"edit a.go\"}", turn, item), false)
	} else {
		request = h.request("t1", turn, "item/tool/requestUserInput", fmt.Sprintf("{\"threadId\":\"t1\",\"turnId\":%q,\"itemId\":%q,\"isBlocking\":true,\"questions\":[{\"id\":\"q1\",\"header\":\"Pick\",\"question\":\"Which one?\",\"isOther\":false,\"isSecret\":false,\"multiSelect\":false,\"options\":[{\"label\":\"One\",\"description\":\"first\"},{\"label\":\"Two\",\"description\":\"second\"}]}]}", turn, item), true)
	}
	return []lifeEvent{request, h.resolve(request.request, h.resolution())}
}

func (h *lifeHarness) request(threadID, turn, method, params string, question bool) lifeEvent {
	request := &lifeRequest{id: fmt.Sprintf("r%d", len(h.requests)+1), threadID: threadID, turn: turn, question: question, method: method, params: params}
	h.requests = append(h.requests, request)
	return lifeEvent{turn: turn, threadID: threadID, request: request}
}

func (h *lifeHarness) resolve(request *lifeRequest, resolution string) lifeEvent {
	return lifeEvent{
		turn: request.turn, threadID: request.threadID, method: "serverRequest/resolved", resolves: request,
		params: fmt.Sprintf("{\"threadId\":%q,\"requestId\":%q,\"resolution\":%q}", request.threadID, request.id, resolution),
	}
}

func (h *lifeHarness) resolution() string {
	return []string{"answered", "cancelled", "timedOut"}[h.rng.IntN(3)]
}

func (h *lifeHarness) childScript() []lifeEvent {
	h.children++
	turn := fmt.Sprintf("child-turn-%d", h.children)
	item := turn + "-i0"
	child := func(method, params string) lifeEvent {
		return lifeEvent{threadID: "child", method: method, params: params}
	}
	request := h.request("child", "", "item/commandExecution/requestApproval", fmt.Sprintf("{\"threadId\":\"child\",\"turnId\":%q,\"itemId\":%q,\"startedAtMs\":1,\"command\":\"echo child\"}", turn, item), false)
	return []lifeEvent{
		child("turn/started", fmt.Sprintf("{\"threadId\":\"child\",\"turn\":{\"id\":%q,\"items\":[],\"status\":\"inProgress\"}}", turn)),
		child("item/started", fmt.Sprintf("{\"threadId\":\"child\",\"turnId\":%q,\"item\":{\"type\":\"agentMessage\",\"id\":%q,\"text\":\"\"}}", turn, item)),
		child("item/agentMessage/delta", fmt.Sprintf("{\"threadId\":\"child\",\"turnId\":%q,\"itemId\":%q,\"delta\":\"child text\"}", turn, item)),
		request,
		h.resolve(request.request, h.resolution()),
		child("turn/completed", fmt.Sprintf("{\"threadId\":\"child\",\"turn\":{\"id\":%q,\"items\":[],\"status\":\"completed\"}}", turn)),
	}
}

var lifeActions = []struct {
	weight int
	run    func(h *lifeHarness)
}{
	{40, (*lifeHarness).deliverNext},
	{6, (*lifeHarness).replayOne},
	{3, (*lifeHarness).replayRun},
	{10, (*lifeHarness).deliverReply},
	{2, (*lifeHarness).requestResume},
	{3, (*lifeHarness).remoteTurn},
	{2, func(h *lifeHarness) { h.queue = append(h.queue, h.childScript()...) }},
	{34, (*lifeHarness).userAction},
}

func (h *lifeHarness) step() {
	r := h.rng.IntN(100)
	for _, action := range lifeActions {
		if r -= action.weight; r < 0 {
			action.run(h)
			break
		}
	}
	h.drainAnswers()
	h.check()
}

func (h *lifeHarness) requestResume() {
	h.logf("resume requested")
	h.run(h.m.resumeThread("t1"))
}

func (h *lifeHarness) remoteTurn() {
	if h.active == nil {
		h.logf("remote turn %s", h.newTurn().id)
	}
}

func (h *lifeHarness) deliverNext() {
	if len(h.queue) == 0 {
		h.userAction()
		return
	}
	index := 0
	if h.rng.IntN(10) < 3 {
		index = h.rng.IntN(min(4, len(h.queue)))
	}
	event := h.queue[index]
	h.queue = slices.Delete(h.queue, index, index+1)
	if turn := h.byID[event.turn]; event.method == "turn/completed" && turn != nil && turn.startSeen && h.rng.IntN(10) == 0 {
		h.logf("lose turn/completed %s", event.turn)
		h.emit(event)
		return
	}
	h.emit(event)
	h.log = append(h.log, event)
	h.deliver(event, "deliver")
}

func (h *lifeHarness) emit(event lifeEvent) {
	turn := h.byID[event.turn]
	switch {
	case event.method == "turn/completed" && turn != nil:
		turn.serverEnd = true
		if h.active == turn {
			h.active = nil
		}
	case event.resolves != nil:
		event.resolves.settled = true
	case event.item != nil && turn != nil:
		turn.items = append(turn.items, *event.item)
	}
}

func (h *lifeHarness) replayOne() {
	if len(h.log) == 0 {
		h.deliverNext()
		return
	}
	h.deliver(h.log[h.rng.IntN(len(h.log))], "replay")
}

func (h *lifeHarness) replayRun() {
	if len(h.log) == 0 {
		h.deliverNext()
		return
	}
	start := h.rng.IntN(len(h.log))
	for _, event := range h.log[start:min(len(h.log), start+2+h.rng.IntN(5))] {
		h.deliver(event, "catch-up")
		h.drainAnswers()
	}
}

func (h *lifeHarness) deliver(event lifeEvent, how string) {
	if request := event.request; request != nil {
		if request.settled && how != "deliver" {
			return
		}
		answer := make(chan requestAnswer, 4)
		request.answers = append(request.answers, answer)
		if !request.resolved {
			request.open = true
		}
		h.touch(event)
		h.send(fmt.Sprintf("%s request %s %s/%s", how, request.method, request.threadID, request.id), serverRequestMsg{method: request.method, requestID: request.id, params: []byte(request.params), answer: answer})
		return
	}
	if request := event.resolves; request != nil {
		request.resolved, request.open = true, false
	}
	h.observe(event)
	h.send(fmt.Sprintf("%s %s %s", how, event.method, event.params), notificationMsg{method: event.method, params: []byte(event.params)})
}

func (h *lifeHarness) touch(event lifeEvent) {
	if turn := h.byID[event.turn]; turn != nil && event.threadID == "t1" && !turn.done {
		turn.touched = true
	}
}

func (h *lifeHarness) current() *lifeTurn {
	var current *lifeTurn
	for _, turn := range h.turns {
		if turn.known {
			current = turn
		}
	}
	return current
}

func (h *lifeHarness) currentID() string {
	if current := h.current(); current != nil && !current.done {
		return current.id
	}
	return ""
}

func (h *lifeHarness) adopt(turn *lifeTurn) {
	if current := h.current(); current != nil && current != turn {
		current.done = true
	}
	turn.known = true
}

func (h *lifeHarness) observe(event lifeEvent) {
	turn := h.byID[event.turn]
	if event.threadID != "t1" || turn == nil {
		return
	}
	h.touch(event)
	switch {
	case event.method == "turn/started":
		h.observeStart(turn)
	case !h.applies(turn):
	case event.method == "turn/completed":
		h.endState = turnState(event.status)
	case event.fails:
		h.endState = stateFailed
	case event.item != nil:
		h.itemDone[event.item.ID] = true
	}
	if event.method == "turn/completed" {
		turn.done = true
	}
}

func (h *lifeHarness) applies(turn *lifeTurn) bool {
	tracked := h.currentID()
	return !turn.done && (tracked == "" || tracked == turn.id)
}

func (h *lifeHarness) observeStart(turn *lifeTurn) {
	turn.startSeen = true
	if !turn.done {
		h.adopt(turn)
		h.endState = stateRunning
	}
}

func (h *lifeHarness) deliverReply() {
	if len(h.replies) == 0 {
		h.userAction()
		return
	}
	index := h.rng.IntN(len(h.replies))
	reply := h.replies[index]
	h.replies = slices.Delete(h.replies, index, index+1)
	loads := h.m.out.loads
	label := fmt.Sprintf("reply %s turn %q err %v", reply.op, reply.turnID, reply.err)
	switch reply.op {
	case "send", "followup":
		h.inflight--
		if reply.err != nil {
			h.endState = stateFailed
			break
		}
		response, _ := reply.value.(*rpc.TurnStartResponse)
		label += " accepted " + response.Turn.ID
		if turn := h.byID[response.Turn.ID]; !turn.done {
			h.adopt(turn)
			h.endState = stateRunning
		}
	}
	h.send(label, reply)
	if reply.op == "resumed" && h.m.out.loads > loads {
		h.adoptSnapshot(h.snapshots[reply.seq])
	}
}

func (h *lifeHarness) adoptSnapshot(snapshot lifeSnapshot) {
	h.logf("snapshot applied: active %q ended %v", snapshot.active, snapshot.ended)
	for _, id := range snapshot.ended {
		h.byID[id].done = true
	}
	h.endState = stateIdle
	if snapshot.active != "" {
		h.adopt(h.byID[snapshot.active])
		h.endState = stateRunning
	}
}

func (h *lifeHarness) userAction() {
	switch h.rng.IntN(11) {
	case 0, 1, 2:
		h.prompts++
		h.m.input.composer.SetValue(fmt.Sprintf("prompt %d", h.prompts))
		h.send("user Enter", press(tea.KeyEnter, 0, ""))
	case 3:
		h.prompts++
		h.m.input.composer.SetValue(fmt.Sprintf("follow-up %d", h.prompts))
		h.send("user Alt+Enter", press(tea.KeyEnter, tea.ModAlt, ""))
	case 4, 5:
		h.send("user Esc", press(tea.KeyEscape, 0, ""))
	case 6:
		key := []rune("yan")[h.rng.IntN(3)]
		h.send("user "+string(key), press(key, 0, string(key)))
	case 7:
		h.send("user s", press('s', 0, "s"))
	case 8:
		h.send("user Enter on an empty prompt", press(tea.KeyEnter, 0, ""))
	default:
		h.now = h.now.Add(time.Duration(1+h.rng.IntN(3)) * time.Second)
		h.send("clock tick", h.m.screen.spin.Tick())
	}
}

func (h *lifeHarness) drainAnswers() {
	for _, request := range h.requests {
		for _, answer := range request.answers {
			select {
			case got := <-answer:
				h.answered(request, got)
			default:
			}
		}
	}
}

func (h *lifeHarness) answered(request *lifeRequest, got requestAnswer) {
	h.logf("answer %s/%s: %+v %v", request.threadID, request.id, got.value, got.err)
	if got.err != nil {
		return
	}
	if !request.question || reflect.DeepEqual(got.value, cancelledResponse()) {
		request.open = false
	}
	if !request.settled {
		request.settled = true
		h.queue = slices.Insert(h.queue, 0, h.resolve(request, "answered"))
	}
}

func (h *lifeHarness) liveTurn() bool {
	if h.inflight > 0 || h.currentID() != "" {
		return true
	}
	return slices.ContainsFunc(h.turns, func(turn *lifeTurn) bool { return turn.touched && !turn.done })
}

func (h *lifeHarness) check() {
	h.t.Helper()
	m := &h.m
	if want := h.currentID(); m.thread.turnID != want {
		h.fail("tracked turn %q, want %q from the last server truth", m.thread.turnID, want)
	}
	h.checkCards()
	h.checkLiveItems()
	if !h.liveTurn() {
		h.checkEnded()
	}
	h.checkTranscript()
}

func (h *lifeHarness) checkCards() {
	h.t.Helper()
	var want, got []string
	for _, request := range h.requests {
		if request.open {
			want = append(want, request.threadID+"/"+request.id)
		}
	}
	for _, open := range h.m.approvals {
		got = append(got, open.threadID+"/"+open.requestID)
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		h.fail("open cards %v, want %v", got, want)
	}
}

func (h *lifeHarness) checkLiveItems() {
	h.t.Helper()
	for _, item := range h.m.live.items {
		if isAdvisorItem(item.Item) {
			continue
		}
		owner, _, _ := strings.Cut(strings.TrimPrefix(item.ID, "turn-"), "-")
		turn := h.byID["turn-"+owner]
		switch {
		case turn == nil:
			h.fail("live item %q belongs to no turn of the thread", item.ID)
		case turn.done:
			h.fail("live item %q outlived its turn %s", item.ID, turn.id)
		case h.itemDone[item.ID]:
			h.fail("live item %q stays live after its item/completed", item.ID)
		}
	}
}

func (h *lifeHarness) checkEnded() {
	h.t.Helper()
	m := &h.m
	switch {
	case m.turnLive():
		h.fail("turn still live after every turn ended: state %q, retry until %v", m.thread.state, m.live.retryUntil)
	case m.thread.state != h.endState:
		h.fail("state %q after the turn ended, want %q", m.thread.state, h.endState)
	case m.noticeRetry || m.notice == interruptNotice:
		h.fail("stale notice %q after the turn ended", m.notice)
	case m.live.plan != nil:
		h.fail("plan %v stays after the turn ended", m.live.plan)
	case len(m.live.items) == 0 && len(m.approvals) == 0 && m.activity() != "":
		h.fail("activity %q stays after the turn ended", m.activity())
	}
}

func (h *lifeHarness) checkTranscript() {
	h.t.Helper()
	entries := h.m.out.entries
	if len(entries) >= maxReviewEntries || len(entries) < len(h.keys) {
		h.fail("transcript holds %d entries after %d, want an append-only window", len(entries), len(h.keys))
	}
	for i := range h.keys {
		if entries[i].key != h.keys[i] || entries[i].text != h.texts[i] {
			h.fail("transcript entry %d changed from %q to %q", i, h.keys[i], entries[i].key)
		}
	}
	for _, added := range entries[len(h.keys):] {
		h.countTokens(added)
		h.keys = append(h.keys, added.key)
		h.texts = append(h.texts, added.text)
	}
}

func (h *lifeHarness) countTokens(added entry) {
	h.t.Helper()
	text := ansi.Strip(added.text)
	for _, token := range h.tokens {
		if strings.Contains(text, token) {
			h.seen[token]++
		}
		if h.seen[token] > 1 {
			h.fail("transcript printed %s twice, again under %q", token, added.key)
		}
	}
}

func countEntries(m model, text string) int {
	n := 0
	for _, entry := range m.out.entries {
		if strings.Contains(ansi.Strip(entry.text), text) {
			n++
		}
	}
	return n
}

func TestAnswerEndedBeforeItsTurnIsTrackedPrintsOnce(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m.thread.id = "t1"
	for _, msg := range []notificationMsg{
		fuzzNote("item/started", "{\"threadId\":\"t1\",\"turnId\":\"turn-1\",\"item\":{\"type\":\"agentMessage\",\"id\":\"a1\",\"text\":\"\"}}"),
		fuzzDelta("item/agentMessage/delta", "a1", "Streamed answer text"),
		turnCompleted("completed"),
	} {
		m, _ = drive(t, m, msg)
	}
	seq, revision := m.resetPendingResume(""), m.thread.turnRevision
	snapshot := &resumedThread{
		ThreadReadResponse: rpc.ThreadReadResponse{Thread: rpc.Thread{ID: "t1", Status: rpc.ThreadStatus{Type: "idle"}, Turns: []rpc.Turn{
			{ID: "turn-1", Status: "completed", Items: []rpc.Item{{Type: "agentMessage", ID: "a1", Text: "Streamed answer text"}}},
		}}},
		turnRevision: &revision,
		resumeSeq:    seq,
	}
	m, _ = drive(t, m, resultMsg{op: "resumed", seq: seq, value: snapshot})
	if n := countEntries(m, "Streamed answer text"); n != 1 {
		t.Fatalf("answer printed %d times after a snapshot replayed it, want once", n)
	}
}

func TestCardInterruptResultAfterItsTurnEndedChangesNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := newTestModel(new(fakeCaller), Options{})
		m, _ = drive(t, m, fuzzNote("thread/started", "{\"thread\":{\"id\":\"t1\",\"name\":\"demo\",\"preview\":\"\",\"status\":{\"type\":\"idle\"},\"turns\":[]}}"))
		answer := make(chan requestAnswer, 1)
		params := []byte("{\"threadId\":\"t1\",\"turnId\":\"turn-1\",\"itemId\":\"c1\",\"startedAtMs\":1,\"command\":\"go test ./...\"}")
		m, _ = drive(t, m, serverRequestMsg{method: "item/commandExecution/requestApproval", requestID: "r1", params: params, answer: answer})
		m, command := drive(t, m, press(tea.KeyEscape, 0, ""))
		var reply tea.Msg
		for _, msg := range commandMsgs(command) {
			if result, ok := msg.(resultMsg); ok && result.op == "interrupt" {
				reply = result
			}
		}
		if reply == nil {
			t.Fatal("Esc on the card sent no turn/interrupt")
		}
		m, _ = drive(t, m, turnCompleted("completed"))
		m, _ = drive(t, m, reply)
		if m.thread.state != stateIdle || m.notice == interruptNotice {
			t.Fatalf("state %q, notice %q after a late interrupt result, want idle and no interrupt notice", m.thread.state, m.notice)
		}
	})
}

func TestStaleResumeSnapshotKeepsTurnsThatEndedSinceTheRequest(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m.thread.id = "t1"
	m, _ = drive(t, m, turnStartedMsg())
	seq, revision := m.resetPendingResume(""), m.thread.turnRevision
	m, _ = drive(t, m, fuzzNote("turn/completed", "{\"threadId\":\"t1\",\"turn\":{\"id\":\"turn-2\",\"items\":[],\"status\":\"completed\"}}"))
	snapshot := &resumedThread{
		ThreadReadResponse: rpc.ThreadReadResponse{Thread: rpc.Thread{ID: "t1", Status: rpc.ThreadStatus{Type: "active"}, Turns: []rpc.Turn{
			{ID: "turn-1", Status: "completed"},
			{ID: "turn-2", Status: "inProgress"},
		}}},
		turnRevision: &revision,
		resumeSeq:    seq,
	}
	m, _ = drive(t, m, resultMsg{op: "resumed", seq: seq, value: snapshot})
	if m.thread.turnID != "turn-1" {
		t.Fatalf("tracked turn %q after a snapshot older than the end of turn-2, want turn-1", m.thread.turnID)
	}
}

func TestRepeatedTurnStartedKeepsEveryPlanRow(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m.thread.id = "t1"
	plan := func(step string) notificationMsg {
		return fuzzNote("turn/plan/updated", "{\"threadId\":\"t1\",\"turnId\":\"turn-1\",\"plan\":[{\"step\":\""+step+"\",\"status\":\"inProgress\"}]}")
	}
	for _, msg := range []notificationMsg{turnStartedMsg(), plan("first step"), turnStartedMsg(), plan("second step")} {
		m, _ = drive(t, m, msg)
	}
	if countEntries(m, "second step") != 1 {
		t.Fatal("a repeated turn/started dropped the next plan row")
	}
}

func TestInterruptNoticeEndsWhenTheTurnCompletesFirst(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := liveTurnModel(t, caller)
	m = firstEscArms(t, m, caller)
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m, _ = drive(t, m, turnCompleted("completed"))
	if m.notice == interruptNotice {
		t.Fatalf("notice %q stays after the turn completed before the interrupt result", m.notice)
	}
}
