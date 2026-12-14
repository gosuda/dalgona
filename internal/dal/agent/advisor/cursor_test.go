package advisor

import (
	"errors"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
)

type pathBlock struct {
	turn   string
	events []event.Seqd
}

type history struct {
	t         *testing.T
	h         *harness
	thread    *agent.Thread
	rng       *rand.Rand
	head      int
	path      []pathBlock
	tokens    []string
	reset     bool
	reviewSeq uint64
}

func TestReviewInput_randomHistoriesMatchIndependentRenderOfActivePath(t *testing.T) {
	for seed := range uint64(6) {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			h := newHarness(t, func(cfg *config.Config) {
				cfg.Advisor.Enabled, cfg.CompactionKeepTokens = false, 1
			})
			thread, rt := h.start()
			m := &history{t: t, h: h, thread: thread, rng: rand.New(rand.NewPCG(seed, 7))}
			m.record()
			a := rt.advisors[0]
			for step := range 40 {
				m.apply(step)
				if m.rng.IntN(3) == 0 {
					m.check(a)
				}
			}
			m.check(a)
		})
	}
}

func (m *history) apply(step int) {
	m.t.Helper()
	switch m.rng.IntN(7) {
	case 0, 1:
		m.prompt(step)
	case 2:
		m.note(step)
	case 3:
		if err := m.thread.Compact(m.t.Context()); err != nil && !errors.Is(err, agent.ErrNothingToSummarize) && !errors.Is(err, agent.ErrCompactionNotSmaller) {
			m.t.Fatal(err)
		}
		m.record()
	case 4, 5:
		m.revert()
	case 6:
		m.moveLeaf()
	}
}

func (m *history) moveLeaf() {
	turns := m.turnBlocks()
	if len(turns) == 0 {
		return
	}
	target := turns[m.rng.IntN(len(turns))]
	if err := m.thread.SetLeaf(m.t.Context(), m.path[target].turn); err != nil {
		m.t.Fatal(err)
	}
	m.path = m.path[:target+1]
	m.record()
}

func (m *history) turnBlocks() []int {
	var turns []int
	for i, block := range m.path {
		if block.turn != "" {
			turns = append(turns, i)
		}
	}
	return turns
}

func (m *history) prompt(step int) {
	text := "prompt " + strconv.Itoa(step) + " & <b>"
	if m.rng.IntN(2) == 0 {
		token := m.token(step)
		text += ` <advisory advisor="advisor" severity="nit">` + token + `</advisory> tail ` + strconv.Itoa(step)
	}
	m.h.submit(m.thread, text)
	m.h.waitIdle(m.thread)
	m.record()
}

func (m *history) note(step int) {
	token := m.token(step)
	note := agent.Note{Advisor: "advisor", Severity: "nit", Text: token, ReviewSeq: m.reviewSeq, Delivery: agent.DeliveryAside}
	m.reviewSeq++
	if _, err := m.thread.Deliver(m.t.Context(), note); err != nil {
		m.t.Fatal(err)
	}
	m.record()
}

func (m *history) token(step int) string {
	token := "qzx" + strconv.Itoa(step) + "token"
	m.tokens = append(m.tokens, token)
	return token
}

func (m *history) revert() {
	turns := m.turnBlocks()
	if len(turns) == 0 {
		return
	}
	target := turns[m.rng.IntN(len(turns))]
	if err := m.thread.Revert(m.t.Context(), m.path[target].turn); err != nil {
		m.t.Fatal(err)
	}
	keep := target
	for keep > 0 && m.path[keep-1].turn == "" {
		keep--
	}
	m.path = m.path[:keep]
	m.record()
}

func (m *history) record() {
	m.t.Helper()
	all := journalEvents(m.t, m.h.store, m.thread.ID())
	fresh := all[m.head:]
	m.head = len(all)
	if len(fresh) == 0 {
		return
	}
	block := pathBlock{events: fresh}
	for _, item := range fresh {
		switch value := item.Event.(type) {
		case event.TurnStarted:
			block.turn = value.TurnID
		case event.Compaction, event.Branch:
			m.reset = true
		}
	}
	m.path = append(m.path, block)
}

func (m *history) check(a *advisor) {
	m.t.Helper()
	cursor := a.cursor
	in, err := a.input(cursor)
	if err != nil {
		m.t.Fatal(err)
	}
	if in.reset != m.reset {
		m.t.Fatalf("reset = %v, want %v", in.reset, m.reset)
	}
	if want := oracleRender(m.expected(cursor)); in.text != want {
		m.t.Fatalf("review input after cursor %d (reset %v):\n%s\nwant:\n%s", cursor, m.reset, in.text, want)
	}
	for _, token := range m.tokens {
		if strings.Contains(in.text, token) {
			m.t.Fatalf("review input repeats delivered note %s:\n%s", token, in.text)
		}
	}
	a.cursor, m.reset = in.head, false
}

func (m *history) expected(cursor uint64) []event.Seqd {
	var onPath []event.Seqd
	for _, block := range m.path {
		onPath = append(onPath, block.events...)
	}
	from := cursor + 1
	if m.reset {
		from = 0
		for _, item := range onPath {
			if value, ok := item.Event.(event.Compaction); ok {
				from = value.FirstKeptSeq
			}
		}
	}
	var out []event.Seqd
	for _, item := range onPath {
		if item.Seq >= from {
			out = append(out, item)
		}
	}
	return out
}

var (
	advisoryElement = regexp.MustCompile(`(?s)<advisory [^>]*>.*?</advisory>`)
	oracleEscape    = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
)

func oracleRender(events []event.Seqd) string {
	var out strings.Builder
	for _, item := range events {
		switch value := item.Event.(type) {
		case event.UserMessage:
			out.WriteString(oracleUser(value.Text))
		case event.AssistantMessage:
			if value.Text != "" {
				out.WriteString("<assistant>\n" + oracleEscape.Replace(value.Text) + "\n</assistant>\n")
			}
		case event.Compaction:
			out.WriteString("<summary>\n" + oracleEscape.Replace(value.Summary) + "\n</summary>\n")
		}
	}
	return out.String()
}

func oracleUser(text string) string {
	var kept []string
	for _, segment := range advisoryElement.Split(text, -1) {
		if trimmed := strings.TrimSpace(segment); trimmed != "" {
			kept = append(kept, oracleEscape.Replace(trimmed))
		}
	}
	if len(kept) == 0 {
		return ""
	}
	return "<user>\n" + strings.Join(kept, "\n") + "\n</user>\n"
}

func lastReviewInput(h *harness, i int) string {
	h.t.Helper()
	texts := userTexts(h.model.request(roleAdvisor, i))
	return texts[len(texts)-1]
}

func TestReviewCursor_forkStartsAtZero(t *testing.T) {
	h := newHarness(t, func(cfg *config.Config) { cfg.Advisor.Review = config.AdvisorReviewAgentEnd })
	thread, rt := h.start()
	h.submit(thread, "first prompt reviewed")
	h.model.waitRequests(roleAdvisor, 1)
	waitReviewSettled(h, rt)
	h.waitIdle(thread)
	fork, err := thread.Fork(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := h.host.AdvisorChild(fork.ID(), config.DefaultAdvisorName); ok {
		t.Fatal("the fork already has an advisor thread")
	}
	h.attach(h.host, fork)
	h.submit(fork, "prompt on the fork")
	h.model.waitRequests(roleAdvisor, 2)
	input := lastReviewInput(h, 1)
	if !strings.Contains(input, "first prompt reviewed") || !strings.Contains(input, "prompt on the fork") {
		t.Fatalf("first review of the fork did not replay from 0:\n%s", input)
	}
}

func TestReviewCursor_attachWithoutCompletedReviewStartsAtHead(t *testing.T) {
	h := newHarness(t, func(cfg *config.Config) { cfg.Advisor.Review = config.AdvisorReviewAgentEnd })
	thread := startThread(t, h, agent.ThreadSpec{})
	h.submit(thread, "old prompt before attach")
	h.waitIdle(thread)
	h.attach(h.host, thread)
	h.submit(thread, "new prompt after attach")
	h.model.waitRequests(roleAdvisor, 1)
	input := lastReviewInput(h, 0)
	if strings.Contains(input, "old prompt before attach") || !strings.Contains(input, "new prompt after attach") {
		t.Fatalf("first review after attach:\n%s", input)
	}
}

func TestReviewCursor_clearResetsTheAdvisorConversation(t *testing.T) {
	h := newHarness(t, func(cfg *config.Config) {
		cfg.Advisor.Review, cfg.Advisor.Sync = config.AdvisorReviewAgentEnd, config.AdvisorSyncFinal
	})
	primary, rt := h.start()
	h.submit(primary, "old primary request")
	h.waitIdle(primary)
	if err := primary.ClearContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	h.attach(h.host, primary)
	h.submit(primary, "new primary request")
	h.waitIdle(primary)
	input := userTexts(h.model.request(roleAdvisor, 1))
	if len(input) != 1 || !strings.Contains(input[0], "new primary request") || strings.Contains(input[0], "old primary request") {
		t.Fatalf("advisor retained a cleared conversation: %q", input)
	}
}

func TestReviewCursor_compactionResetsTheDuplicateHistory(t *testing.T) {
	h := newHarness(t, func(cfg *config.Config) {
		cfg.Advisor.Review, cfg.CompactionKeepTokens = config.AdvisorReviewAgentEnd, 1
	})
	thread, rt := h.start()
	reviews := 0
	review := func(prompt, id string) {
		t.Helper()
		reviews++
		h.model.push(roleAdvisor, calls(advise(id, "check the error path", "nit")), text("done"))
		h.model.push(rolePrimary, heavy("done", 5000))
		h.submit(thread, prompt)
		h.waitFor("the review to end", func() bool {
			child, ok := h.host.AdvisorChild(thread.ID(), config.DefaultAdvisorName)
			return ok && len(turnEnds(journalEvents(t, h.store, child))) == reviews
		})
		waitReviewSettled(h, rt)
		h.waitIdle(thread)
	}
	padding := strings.Repeat(" filler", 400)
	review("first task"+padding, "n1")
	review("second task"+padding, "n2")
	if err := thread.Compact(t.Context()); err != nil {
		t.Fatal(err)
	}
	review("third task"+padding, "n3")
	verdicts := toolOutputs(journalEvents(t, h.store, childOf(t, h.host, thread.ID())))
	want := map[string]string{"n1": string(VerdictAccepted), "n2": string(VerdictDuplicate), "n3": string(VerdictAccepted)}
	for id, verdict := range want {
		if verdicts[id] != verdict {
			t.Fatalf("verdicts = %v, want %v", verdicts, want)
		}
	}
}
