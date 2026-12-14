package state

import (
	"cmp"
	"encoding/json/jsontext"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

const (
	methodThreadRead    = "thread/read"
	methodKeywordsMatch = "dalgona/keywords/match"
	keywordTextLimit    = 64 << 10
)

type (
	NewThread struct {
		Window   WindowID
		Endpoint client.EndpointID
		Draft    Draft
	}
	MatchKeywords struct {
		Key  DraftKey
		Text string
	}
	DraftKeywords struct {
		Text    string
		Matches []rpc.KeywordMatch
	}
	threadMeta struct {
		model            string
		approval         string
		effort           string
		turnEffort       *TurnEffort
		requestedSandbox string
		reportedSandbox  string
		outerSandbox     bool
		sandboxOverride  bool
	}
	sandboxCall struct {
		key  ThreadKey
		link client.Link
	}
	keywordState struct {
		ticket  uint64
		pending string
		result  DraftKeywords
	}
	keywordCall   struct{ key DraftKey }
	keywordParams struct {
		ThreadID string `json:"threadId"`
		Text     string `json:"text"`
	}
	keywordsNote struct {
		Matches []keywordNote `json:"matches"`
	}
	keywordNote struct {
		Word      string `json:"word"`
		ByteRange struct {
			Start int `json:"start"`
			End   int `json:"end"`
		} `json:"byteRange"`
		Hue     [2]int `json:"hue"`
		Effort  string `json:"effort,omitzero"`
		Summary string `json:"summary"`
	}
)

func (i NewThread) apply(m *machine) {
	key := DraftKey{Endpoint: i.Endpoint, Window: i.Window}
	params := rpc.ThreadStartParams{}
	if effort := m.endpoint(i.Endpoint).shared.config.ModelReasoningEffort; effort != "" {
		params.Config = &rpc.ThreadStartConfig{ModelReasoningEffort: effort}
	}
	m.submit(key, i.Draft, &mutation{key: key, method: methodThreadStart, params: params, payload: i.Draft})
}

func (m *machine) recordStartedThread(source ThreadKey, requestedSandbox string, raw jsontext.Value) (ThreadKey, rpc.Thread) {
	response, err := decode[rpc.ThreadStartResponse](raw)
	if err != nil || response.Thread.ID == "" {
		return ThreadKey{}, rpc.Thread{}
	}
	key := ThreadKey{Endpoint: source.Endpoint, Thread: response.Thread.ID}
	m.meta[key] = m.meta[key].withStart(&response, requestedSandbox)
	if source.Thread == "" && m.meta[source].requestedSandbox == requestedSandbox {
		delete(m.meta, source)
	}
	if _, ts := m.thread(key); ts != nil {
		m.touch(ts)
	}
	return key, response.Thread
}

func (m *machine) threadStarted(mu *mutation, raw jsontext.Value) {
	ep := m.endpoint(mu.endpoint())
	key, thread := m.recordStartedThread(mu.key.thread(), mu.startSandbox, raw)
	if key.Thread == "" {
		m.place(mu.key, mu.payload)
		m.notify(Notice{Endpoint: ep.id, Text: "The new thread did not report its id; find it in the thread list and send the message there"})
		return
	}
	m.started[mu.key.Window] = key
	m.insertRow(ep, thread)
	if ts := m.watch(ep, mu.key.Window, key); ts != nil && ep.live && ts.proj == nil && ts.opening == 0 {
		m.open(ep, ts)
	}
	next := DraftKey{Endpoint: ep.id, Window: mu.key.Window, Thread: key.Thread}
	turn := &mutation{key: next, method: methodTurnStart, params: rpc.TurnStartParams{ThreadID: key.Thread, Input: mu.payload.input(), SandboxPolicy: m.sandboxPolicyFor(key)}, payload: mu.payload}
	if !m.admit(ep, turn) {
		m.place(next, mu.payload)
	}
}

func (meta threadMeta) withStart(response *rpc.ThreadStartResponse, requestedSandbox string) threadMeta {
	meta.model = cmp.Or(meta.model, response.Model)
	meta.approval = cmp.Or(meta.approval, response.ApprovalPolicy)
	meta.effort = cmp.Or(meta.effort, response.ReasoningEffort)
	if response.TurnEffort != nil {
		meta.turnEffort = &TurnEffort{Level: *response.TurnEffort, Auto: response.TurnEffortAuto}
	}
	meta.requestedSandbox = cmp.Or(meta.requestedSandbox, requestedSandbox)
	if meta.reportedSandbox != "" || meta.sandboxOverride {
		return meta
	}
	meta.reportedSandbox = normalizeSandboxChoice(response.Sandbox.Type)
	if effective := response.EffectiveSandbox; effective != nil {
		meta.reportedSandbox = cmp.Or(normalizeSandboxChoice(effective.Mode), meta.reportedSandbox)
		meta.outerSandbox = effective.OuterSandbox
	}
	if response.SandboxFallback != nil {
		meta.reportedSandbox = "off"
	}
	return meta
}

func (m *machine) sandboxPolicyFor(key ThreadKey) *rpc.SandboxPolicy {
	switch m.meta[key].requestedSandbox {
	case "read-only":
		return &rpc.SandboxPolicy{Type: "readOnly"}
	case "workspace-write":
		return &rpc.SandboxPolicy{Type: "workspaceWrite"}
	case "off":
		return &rpc.SandboxPolicy{Type: "dangerFullAccess"}
	}
	return nil
}

func (m *machine) refreshSandbox(ep *endpointState, ts *threadState, turn *rpc.TurnStartParams) {
	key := ThreadKey{Endpoint: ep.id, Thread: turn.ThreadID}
	meta := m.meta[key]
	if mode := normalizeSandboxChoice(turn.SandboxPolicy.Type); mode != meta.reportedSandbox {
		meta.reportedSandbox, meta.outerSandbox = "", false
		if mode == "off" {
			meta.reportedSandbox = mode
		}
	}
	meta.sandboxOverride = true
	m.meta[key] = meta
	if ts == nil || !ep.live {
		return
	}
	params := rpc.ThreadReadParams{ThreadID: key.Thread}
	ts.sandbox = m.call(ep, sandboxCall{key: key, link: ep.link}, methodThreadRead, params)
}

func (c sandboxCall) resume(m *machine, r resultMsg) {
	_, ts, ok := m.current(c.key, c.link)
	if !ok || ts.sandbox != r.ticket {
		return
	}
	ts.sandbox = 0
	if r.err != nil || ts.missing {
		return
	}
	response, err := decode[rpc.ThreadReadResponse](r.raw)
	if err != nil || response.EffectiveSandbox == nil {
		return
	}
	meta := m.meta[c.key]
	meta.reportedSandbox = normalizeSandboxChoice(response.EffectiveSandbox.Mode)
	meta.outerSandbox = response.EffectiveSandbox.OuterSandbox
	m.meta[c.key] = meta
	m.touch(ts)
}

func (i MatchKeywords) apply(m *machine) {
	ep := m.endpoint(i.Key.Endpoint)
	if len(i.Text) > keywordTextLimit {
		return
	}
	m.use(ep)
	if !ep.live {
		return
	}
	state, ok := m.keywords[i.Key]
	if !ok {
		state = &keywordState{}
		m.keywords[i.Key] = state
	}
	state.pending = i.Text
	state.ticket = m.call(ep, keywordCall{key: i.Key}, methodKeywordsMatch, keywordParams{ThreadID: i.Key.Thread, Text: i.Text})
}

func (c keywordCall) resume(m *machine, r resultMsg) {
	state, ok := m.keywords[c.key]
	if !ok || state.ticket != r.ticket || r.err != nil {
		return
	}
	state.ticket = 0
	note, err := decode[keywordsNote](r.raw)
	if err != nil {
		return
	}
	matches := make([]rpc.KeywordMatch, 0, len(note.Matches))
	for _, k := range note.Matches {
		matches = append(matches, rpc.KeywordMatch{
			Word: k.Word, ByteRange: rpc.ByteRange{Start: k.ByteRange.Start, End: k.ByteRange.End}, Hue: k.Hue, Effort: k.Effort, Summary: k.Summary,
		})
	}
	state.result = DraftKeywords{Text: state.pending, Matches: matches}
}
