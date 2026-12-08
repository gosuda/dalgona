package tui

import (
	"encoding/json/jsontext"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
)

const (
	budgetWidth  = 100
	budgetHeight = 36
)

func budgetNotify(method, format string, args ...any) tea.Msg {
	return newNotification(method, []byte(fmt.Sprintf(format, args...)))
}

func budgetQuote(text string) string {
	quoted, err := jsontext.AppendQuote(nil, text)
	if err != nil {
		panic(err)
	}
	return string(quoted)
}

func budgetStep(m model, msg tea.Msg) model {
	updated, _ := m.Update(msg)
	return settleFrames(updated.(model))
}

func budgetModel() model {
	m := newTestModel(nil, Options{})
	m = budgetStep(m, tea.WindowSizeMsg{Width: budgetWidth, Height: budgetHeight})
	return budgetStep(m, budgetNotify("thread/started", `{"thread":{"id":"t1","name":"demo","preview":"","status":{"type":"idle","activeFlags":[]},"turns":[]}}`))
}

var budgetBlocks = []string{
	"## Section %d\n\n",
	"Paragraph %d explains the change in plain words, with **strong** text, *emphasis*, and `inline code` that wraps across the row.\n\n",
	"- item %d one\n- item two with more words to wrap\n  continued line\n- item three\n\n",
	"| key | value %d |\n|-----|-------|\n| a | 1 |\n| b | 2 |\n\n",
	"```go\nfunc f%d() int {\n\treturn 1\n}\n```\n\n",
	"漢字と かな の 段落 %d は 幅 が 二つ の セル を 使います。 한국어 문장 도 넓은 글자 입니다。\n\n",
	"> quote %d with emoji 👩‍💻 and 🇰🇷 flags 🎉 in the line\n\n",
}

func budgetMarkdown(size int) string {
	var out strings.Builder
	for i := 0; out.Len() < size; i++ {
		fmt.Fprintf(&out, budgetBlocks[i%len(budgetBlocks)], i)
	}
	return out.String()
}

func budgetDeltas(text string, size int) []string {
	var deltas []string
	for len(text) > 0 {
		n := min(size, len(text))
		for n < len(text) && !utf8.RuneStart(text[n]) {
			n++
		}
		deltas = append(deltas, text[:n])
		text = text[n:]
	}
	return deltas
}

func budgetLiveTurn(m model) model {
	m = budgetStep(m, budgetNotify("turn/started", `{"threadId":"t1","turn":{"id":"live","items":[],"status":"inProgress"}}`))
	return budgetStep(m, budgetNotify("item/started", `{"threadId":"t1","turnId":"live","startedAtMs":1,"item":{"type":"agentMessage","id":"a1","text":""}}`))
}

func budgetLiveDelta(text string) tea.Msg {
	return budgetNotify("item/agentMessage/delta", `{"threadId":"t1","turnId":"live","itemId":"a1","delta":%s}`, budgetQuote(text))
}

func budgetCommand(m model, turnID, output string) model {
	m = budgetStep(m, budgetNotify("item/started", `{"threadId":"t1","turnId":%q,"startedAtMs":1,"item":{"type":"commandExecution","id":"c1","command":"go test ./...","commandActions":[],"cwd":"/w","status":"inProgress","aggregatedOutput":null}}`, turnID))
	return budgetStep(m, budgetNotify("item/completed", `{"threadId":"t1","turnId":%q,"completedAtMs":2,"item":{"type":"commandExecution","id":"c1","command":"go test ./...","commandActions":[],"cwd":"/w","status":"completed","aggregatedOutput":%s,"exitCode":0}}`, turnID, budgetQuote(output)))
}

func budgetTurn(m model, turn int, answer string) model {
	turnID := fmt.Sprintf("turn-%d", turn)
	m = budgetStep(m, budgetNotify("turn/started", `{"threadId":"t1","turn":{"id":%q,"items":[],"status":"inProgress"}}`, turnID))
	m = budgetCommand(m, turnID, "ok\nok\n")
	m = budgetStep(m, budgetNotify("item/started", `{"threadId":"t1","turnId":%q,"startedAtMs":1,"item":{"type":"agentMessage","id":"a1","text":""}}`, turnID))
	for _, delta := range budgetDeltas(answer, 48) {
		m = budgetStep(m, budgetNotify("item/agentMessage/delta", `{"threadId":"t1","turnId":%q,"itemId":"a1","delta":%s}`, turnID, budgetQuote(delta)))
	}
	m = budgetStep(m, budgetNotify("item/completed", `{"threadId":"t1","turnId":%q,"completedAtMs":3,"item":{"type":"agentMessage","id":"a1","text":%s}}`, turnID, budgetQuote(answer)))
	return budgetStep(m, budgetNotify("turn/completed", `{"threadId":"t1","turn":{"id":%q,"items":[],"status":"completed"}}`, turnID))
}

func budgetSession() model {
	m := budgetModel()
	answer := budgetMarkdown(600)
	for turn := range 1000 {
		m = budgetTurn(m, turn, answer)
	}
	return m
}

func budgetOutput(lines int) string {
	var out strings.Builder
	for i := range lines {
		if i%3 == 0 {
			fmt.Fprintf(&out, "行 %d 漢字と かな の 段落 は 幅 が 二つ の セル を 使います 한국어 👩‍💻 🇰🇷 and ascii words that wrap past the row\n", i)
		} else {
			fmt.Fprintf(&out, "line %d of the long output with words\n", i)
		}
	}
	return out.String()
}

func budgetReview(lines int) model {
	m := budgetStep(budgetModel(), budgetNotify("turn/started", `{"threadId":"t1","turn":{"id":"live","items":[],"status":"inProgress"}}`))
	m = budgetCommand(m, "live", budgetOutput(lines))
	return budgetStep(m, press('o', tea.ModCtrl, ""))
}

func reviewFrameAllocs(lines int) float64 {
	m := budgetReview(lines)
	frame := 0
	return testing.AllocsPerRun(4, func() {
		m = budgetStep(m, tea.WindowSizeMsg{Width: budgetWidth - frame%2, Height: budgetHeight})
		m = budgetStep(m, press(tea.KeyPgDown, 0, ""))
		_ = m.View()
		frame++
	})
}

func TestReviewFrameWorkIgnoresEntryLength(t *testing.T) {
	short, long := reviewFrameAllocs(300), reviewFrameAllocs(30000)
	if long > 2*short {
		t.Fatalf("a review frame allocates %.0f times for a 30000-line entry and %.0f times for a 300-line entry; the work grows with the entry", long, short)
	}
}

func BenchmarkFrameLongSession(b *testing.B) {
	m := budgetLiveTurn(budgetSession())
	keys := []tea.Msg{press('a', 0, "a"), press(tea.KeyBackspace, 0, "")}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		m = budgetStep(m, keys[i%2])
		_ = m.View()
	}
}

func BenchmarkFrameStream(b *testing.B) {
	for _, stream := range []struct {
		name string
		text string
	}{
		{name: "markdown-4MiB", text: budgetMarkdown(4 << 20)},
		{name: "wide-line-4MiB", text: strings.Repeat("漢字と かな の 段落 は 幅 が 二つ 👩‍💻 ", (4<<20)/64)},
	} {
		b.Run(stream.name, func(b *testing.B) {
			var deltas []tea.Msg
			for _, delta := range budgetDeltas(stream.text, 32) {
				deltas = append(deltas, budgetLiveDelta(delta))
			}
			session := budgetSession()
			m, next := budgetLiveTurn(session), 0
			b.ReportAllocs()
			for b.Loop() {
				if next == len(deltas) {
					b.StopTimer()
					m, next = budgetLiveTurn(budgetSession()), 0
					b.StartTimer()
				}
				m = budgetStep(m, deltas[next])
				_ = m.View()
				next++
			}
		})
	}
}

func BenchmarkFrameBlockClose(b *testing.B) {
	table := "| key | value |\n|-----|-------|\n" + strings.Repeat("| cell | 漢字 |\n", (64<<10)/16)
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		m := budgetStep(budgetLiveTurn(budgetModel()), budgetLiveDelta(table))
		b.StartTimer()
		m = budgetStep(m, budgetLiveDelta("\nAfter the table.\n"))
		_ = m.View()
	}
}

func BenchmarkFrameReview(b *testing.B) {
	for _, step := range []struct {
		name string
		msgs []tea.Msg
	}{
		{name: "scroll", msgs: []tea.Msg{press(tea.KeyPgDown, 0, ""), press(tea.KeyDown, 0, ""), tea.MouseWheelMsg{Button: tea.MouseWheelDown}, press('G', 0, "G"), press(tea.KeyPgUp, 0, ""), press('g', 0, "g")}},
		{name: "resize", msgs: []tea.Msg{tea.WindowSizeMsg{Width: budgetWidth - 1, Height: budgetHeight}, tea.WindowSizeMsg{Width: budgetWidth, Height: budgetHeight}}},
		{name: "entries", msgs: []tea.Msg{press('[', 0, "["), press(']', 0, "]")}},
	} {
		b.Run(step.name, func(b *testing.B) {
			m := budgetReview(50000)
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				m = budgetStep(m, step.msgs[i%len(step.msgs)])
				_ = m.View()
			}
		})
	}
}

func budgetCompletion(text string) tea.Msg {
	return budgetNotify("item/completed", `{"threadId":"t1","turnId":"live","completedAtMs":3,"item":{"type":"agentMessage","id":"a1","text":%s}}`, budgetQuote(text))
}

func BenchmarkFrameComplete(b *testing.B) {
	answer := strings.Repeat("漢字と かな の 段落 は 幅 が 二つ 👩‍💻 ", (4<<20)/64) + "\n\n"
	done := budgetCompletion(answer)
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		m := budgetStep(budgetLiveTurn(budgetModel()), budgetLiveDelta(answer))
		b.StartTimer()
		m = budgetStep(m, done)
		_ = m.View()
	}
}
