package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func submitSlash(t *testing.T, m model, text string) (model, tea.Cmd) {
	t.Helper()
	m.input.composer.SetValue(text)
	return drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
}

func TestRenameSetsTheThreadName(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := idleRewindModel(caller)
	m, command := submitSlash(t, m, "/rename Parser work")
	m = runCommand(t, m, command, "/rename produced no command")
	if len(caller.calls) != 1 || caller.calls[0].method != "thread/name/set" {
		t.Fatalf("calls = %#v, want one thread/name/set", caller.calls)
	}
	if got, want := caller.calls[0].params, (rpc.ThreadNameSetParams{ThreadID: "t1", Name: "Parser work"}); got != want {
		t.Fatalf("params = %#v, want %#v", got, want)
	}
	if want := "thread renamed to Parser work"; m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
	m, _ = drive(t, m, notificationMsg{method: "thread/name/updated", params: []byte(`{"threadId":"t1","threadName":"Parser work"}`)})
	if m.thread.title != "Parser work" {
		t.Fatalf("title after the name notification = %q, want %q", m.thread.title, "Parser work")
	}
}

func TestRenameWithoutTitleSendsNothing(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m, command := submitSlash(t, idleRewindModel(caller), "/rename")
	flatten(command)
	if len(caller.calls) != 0 {
		t.Fatalf("/rename without a title sent a request: %#v", caller.calls)
	}
	if want := "usage: /rename <title>"; m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
}

func TestRenameWithoutThreadSendsNothing(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m, command := submitSlash(t, newTestModel(caller, Options{}), "/rename Parser work")
	flatten(command)
	if len(caller.calls) != 0 {
		t.Fatalf("/rename without a thread sent a request: %#v", caller.calls)
	}
	if want := "thread is not ready; wait for startup or use /new to retry"; m.notice != want {
		t.Fatalf("notice = %q, want %q", m.notice, want)
	}
}

func TestResumeRowsShowNameThenPreviewThenID(t *testing.T) {
	t.Parallel()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
	m, _ = drive(t, m, resultMsg{op: "threads", value: &rpc.ThreadListResponse{Data: []rpc.Thread{
		{ID: "id-named", Name: "Fix the parser", Preview: "an older first prompt"},
		{ID: "id-preview", Preview: "why does\n  the build fail"},
		{ID: "id-bare"},
	}}})
	want := []string{"Fix the parser", "why does the build fail", "id-bare"}
	for i, item := range m.list.items {
		if item.label != want[i] {
			t.Errorf("row %d title = %q, want %q", i, item.label, want[i])
		}
	}
	if got := []string{m.list.items[0].id, m.list.items[1].id, m.list.items[2].id}; got[0] != "id-named" || got[1] != "id-preview" || got[2] != "id-bare" {
		t.Fatalf("row ids = %q, want each row to keep its thread id", got)
	}
	assertContains(t, m.View().Content, want...)
}
