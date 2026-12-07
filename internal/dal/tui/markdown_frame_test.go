package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestLargeMarkdownBlockRendersOutsideUpdate(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m, _ = drive(t, m, notificationMsg{method: "thread/started", params: []byte(`{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"active","activeFlags":[]},"turns":[]}}`)})
	m, _ = drive(t, m, notificationMsg{method: "turn/started", params: []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)})
	m, _ = drive(t, m, agentStarted("a1"))
	table := "| heading | value |\n|-----|-------|\n" + strings.Repeat("| cell | 漢字 |\n", markdownFrameBytes/16+1)
	m, render := drive(t, m, agentDelta("a1", table+"\nAfter the table.\n\n"))
	if len(m.out.held) != 2 || !m.out.held[0].waiting {
		t.Fatalf("a %d-byte table rendered inside Update: held = %+v", len(table), m.out.held)
	}
	if render == nil {
		t.Fatal("the table render was not started")
	}
	rendered := make(chan tea.Msg)
	go func() { rendered <- render() }()
	m, _ = drive(t, m, agentDelta("a1", "Rendered while the table renders.\n\n"))
	m, _ = drive(t, m, <-rendered)
	m = settleFrames(m)
	if len(m.out.held) != 0 {
		t.Fatalf("rows still held after the render landed: %+v", m.out.held)
	}
	var printed []string
	for _, e := range m.out.entries {
		printed = append(printed, e.text)
	}
	all := strings.Join(printed, "\n")
	printedOrder(t, all, "", "heading", "After the table.", "Rendered while")
	if strings.Contains(all, "| cell |") {
		t.Fatalf("the review still shows the table source, not its rendered rows:\n%.400s", all)
	}
}

func TestLargeLiveAnswerReviewShowsSource(t *testing.T) {
	t.Parallel()
	m := newTestModel(nil, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m, _ = drive(t, m, notificationMsg{method: "thread/started", params: []byte(`{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"active","activeFlags":[]},"turns":[]}}`)})
	m, _ = drive(t, m, notificationMsg{method: "turn/started", params: []byte(`{"threadId":"t1","turn":{"id":"turn-1","items":[],"status":"inProgress"}}`)})
	m, _ = drive(t, m, agentStarted("a1"))
	table := "| key | value |\n|-----|-------|\n" + strings.Repeat("| cell | 漢字 |\n", markdownFrameBytes/16+1)
	m, _ = drive(t, m, agentDelta("a1", table))
	m = rawUpdate(t, m, press('o', tea.ModCtrl, ""))
	if m.review == nil || m.review.live == nil {
		t.Fatal("ctrl+o did not open the live answer")
	}
	if !strings.Contains(m.review.live.text, "| cell | 漢字 |") {
		t.Fatalf("the review of a %d-byte live answer is not its source:\n%.300s", len(table), m.review.live.text)
	}
}
