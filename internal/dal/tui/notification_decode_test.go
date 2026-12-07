package tui

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestItemCompletionUpdateReadsNoParams(t *testing.T) {
	t.Parallel()
	answer := budgetMarkdown(64 << 10)
	done := budgetCompletion(answer).(notificationMsg)
	blind := done
	blind.params = jsontext.Value("[]")
	finish := func(msg notificationMsg) []string {
		m := budgetStep(budgetLiveTurn(budgetModel()), budgetLiveDelta(answer[:len(answer)/2]))
		m = budgetStep(m, msg)
		var rows []string
		for _, row := range m.out.entries {
			rows = append(rows, row.key+"\n"+row.text)
		}
		return append(rows, m.notice)
	}
	if want, got := finish(done), finish(blind); !slices.Equal(got, want) {
		t.Fatalf("a completion without its params printed %d rows, want the %d rows of the full completion", len(got), len(want))
	}
}

type orderRecorder struct {
	want    int
	got     []string
	decided []string
}

func (*orderRecorder) Init() tea.Cmd { return nil }

func (*orderRecorder) View() tea.View { return tea.NewView("") }

func (r *orderRecorder) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	wrapped, ok := msg.(machineMsg)
	if !ok {
		return r, nil
	}
	switch body := wrapped.body.(type) {
	case notificationMsg:
		r.got = append(r.got, body.method+" "+body.threadID)
		if body.completed != nil {
			r.decided = append(r.decided, fmt.Sprintf("%s %d", body.completed.event.ThreadID, len(body.completed.final.Text)))
		}
	case serverRequestMsg:
		r.got = append(r.got, body.method+" "+body.requestID)
		body.answer <- requestAnswer{value: rpc.CommandExecutionRequestApprovalResponse{Decision: "accept"}}
	}
	if len(r.got) == r.want {
		return r, tea.Quit
	}
	return r, nil
}

type handlerClient struct{ handler *programHandler }

func (c handlerClient) Notification(method string, params jsontext.Value) {
	c.handler.notification(Link{}, method, params)
}

func (c handlerClient) Request(ctx context.Context, method string, params jsontext.Value) (any, error) {
	return c.handler.request(ctx, Link{}, method, params)
}

func notificationBurst() (lines, want, decided []string) {
	large := strings.Repeat("漢字と かな の 段落 ", (1<<20)/32)
	for i := range 240 {
		thread := fmt.Sprintf("n%d", i)
		switch {
		case i%60 == 30:
			id := fmt.Sprintf("r%d", i)
			lines = append(lines, fmt.Sprintf(`{"jsonrpc":"2.0","id":%q,"method":"item/commandExecution/requestApproval","params":{"threadId":%q,"turnId":"turn","itemId":"c1","command":"go test"}}`, id, thread))
			want = append(want, "item/commandExecution/requestApproval "+id)
		case i%40 == 7:
			lines = append(lines, fmt.Sprintf(`{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":%q,"turnId":"turn","item":{"type":"agentMessage","id":"a1","text":%s}}}`, thread, budgetQuote(large)))
			want = append(want, "item/completed "+thread)
			decided = append(decided, fmt.Sprintf("%s %d", thread, len(large)))
		case i%2 == 0:
			lines = append(lines, fmt.Sprintf(`{"jsonrpc":"2.0","method":"item/agentMessage/delta","params":{"threadId":%q,"turnId":"turn","itemId":"a1","delta":"x"}}`, thread))
			want = append(want, "item/agentMessage/delta "+thread)
		default:
			lines = append(lines, fmt.Sprintf(`{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":%q,"turnId":"turn","item":{"type":"agentMessage","id":"a1","text":"small"}}}`, thread))
			want = append(want, "item/completed "+thread)
			decided = append(decided, thread+" 5")
		}
	}
	return lines, want, decided
}

func TestNotificationBurstKeepsWireOrder(t *testing.T) {
	t.Parallel()
	lines, want, decided := notificationBurst()
	recorder := &orderRecorder{want: len(want)}
	ready, done := make(chan struct{}), make(chan struct{})
	defer close(done)
	handler := &programHandler{ready: ready, done: done}
	handler.program = tea.NewProgram(recorder, tea.WithContext(t.Context()), tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutSignals(), tea.WithoutSignalHandler())
	close(ready)
	clientEnd, serverEnd := net.Pipe()
	client := rpc.Dial(rpc.WithOrderedRequests(t.Context()), clientEnd, handlerClient{handler: handler})
	defer func() {
		if err := client.Close(); err != nil {
			t.Errorf("close client: %v", err)
		}
	}()
	go func() { _, _ = io.Copy(io.Discard, serverEnd) }()
	written := make(chan error, 1)
	go func() { written <- writeMessages(serverEnd, lines) }()
	if _, err := handler.program.Run(); err != nil {
		t.Fatalf("run recorder: %v", err)
	}
	if err := <-written; err != nil {
		t.Fatalf("write burst: %v", err)
	}
	if !slices.Equal(recorder.got, want) {
		t.Fatalf("delivered order differs from the wire at %d of %d messages", firstDifference(recorder.got, want), len(want))
	}
	if !slices.Equal(recorder.decided, decided) {
		t.Fatalf("decoded completions = %q, want %q", recorder.decided, decided)
	}
	if err := serverEnd.Close(); err != nil {
		t.Errorf("close server: %v", err)
	}
}

func firstDifference(got, want []string) int {
	for i := range min(len(got), len(want)) {
		if got[i] != want[i] {
			return i
		}
	}
	return min(len(got), len(want))
}
