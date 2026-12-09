package tui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func treeWithPreview(preview string) *rpc.ThreadTreeResponse {
	return &rpc.ThreadTreeResponse{Turns: []rpc.TreeTurn{
		{TurnID: "turn-1", Preview: "earlier prompt", Active: true},
		{TurnID: "turn-2", Preview: preview, Active: true},
	}}
}

func openTreeList(t *testing.T, op string, tree *rpc.ThreadTreeResponse) model {
	t.Helper()
	m := newTestModel(new(fakeCaller), Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
	m.thread.id = "t1"
	m.thread.state = stateIdle
	m, _ = drive(t, m, resultMsg{op: op, seq: m.listSeq, value: tree})
	if m.list == nil {
		t.Fatalf("%s opened no list", op)
	}
	return m
}

func TestTreeListShowsMultilinePreviewOnOneRow(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"tree", "revertTree", "forkTree", "rewindTree"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			single := openTreeList(t, op, treeWithPreview("first line second line"))
			multi := openTreeList(t, op, treeWithPreview("first line\n\n\tsecond  line"))
			if got, want := strings.Count(multi.View().Content, "\n"), strings.Count(single.View().Content, "\n"); got != want {
				t.Fatalf("dock has %d rows with a two-line preview, want %d:\n%s", got, want, multi.View().Content)
			}
			content := multi.View().Content
			assertContains(t, content, "first line second line", "earlier prompt")
			assertFrame(t, strings.Split(content, "\n"), 100, 30)
			lines := strings.Split(stripANSI(content), "\n")
			top := slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(line, "╭─ ") })
			bottom := slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(line, "╰─ ") })
			if top < 0 || bottom-top+1 != 12 {
				t.Fatalf("list panel spans rows %d to %d, want 12 rows:\n%s", top, bottom, content)
			}
		})
	}
}

func branchedTree() *rpc.ThreadTreeResponse {
	return &rpc.ThreadTreeResponse{Turns: []rpc.TreeTurn{
		{TurnID: "t1", Preview: "one", Active: true},
		{TurnID: "t2", ParentTurnID: "t1", Preview: "two", Active: true},
		{TurnID: "t3a", ParentTurnID: "t2", Preview: "three a"},
		{TurnID: "t4a", ParentTurnID: "t3a", Preview: "four a"},
		{TurnID: "t3b", ParentTurnID: "t2", Preview: "three b", Active: true},
		{TurnID: "t4b", ParentTurnID: "t3b", Preview: "four b", Active: true},
	}}
}

func treeRows(m model) []string {
	rows := make([]string, 0, len(m.list.items))
	for _, item := range m.list.items {
		rows = append(rows, item.lead+item.label+"|"+item.id)
	}
	return rows
}

func TestTreeListShowsBranchShape(t *testing.T) {
	t.Parallel()
	m := openTreeList(t, "tree", branchedTree())
	want := []string{"one|t1", "two|t2", "├─ three b|t3b", "│  four b|t4b", "└─ three a|t3a", "   four a|t4a"}
	if got := treeRows(m); !slices.Equal(got, want) {
		t.Fatalf("tree rows = %q, want %q", got, want)
	}
	content := stripANSI(m.View().Content)
	assertContains(t, content, "one (active)         t1", "├─ three b (active)  t3b", "│  four b (active)   t4b", "└─ three a           t3a", "   four a            t4a")
	if got, want := strings.Count(m.View().Content, "\n"), strings.Count(openTreeList(t, "revertTree", branchedTree()).View().Content, "\n"); got != want {
		t.Fatalf("the tree list has %d rows, want %d: each turn takes one row", got, want)
	}
	m = typeKeys(t, m, "three")
	content = stripANSI(m.View().Content)
	assertContains(t, content, "three b (active)  t3b", "three a           t3a")
	if strings.Contains(content, "├─ three") || strings.Contains(content, "└─ three") {
		t.Fatalf("a filtered tree list shows connectors of rows it hides:\n%s", content)
	}
}

func TestTreeListSelectsTheBranchRow(t *testing.T) {
	t.Parallel()
	caller := new(fakeCaller)
	m := newTestModel(caller, Options{})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
	m.thread.id, m.thread.state = "t1", stateIdle
	m, _ = drive(t, m, resultMsg{op: "tree", seq: m.listSeq, value: branchedTree()})
	for range 4 {
		m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	}
	m, command := drive(t, m, press(tea.KeyEnter, 0, ""))
	runCommand(t, m, command, "enter on a tree row produced no command")
	last := caller.calls[len(caller.calls)-1]
	if params, ok := last.params.(rpc.ThreadLeafSetParams); !ok || last.method != "dalgona/thread/leaf/set" || params.TurnID != "t3a" {
		t.Fatalf("leaf call = %#v, want the fifth row, turn t3a", last)
	}
}

func TestTreeListKeepsEachTurnOnce(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		turns []rpc.TreeTurn
		want  []string
	}{
		{"two roots", []rpc.TreeTurn{{TurnID: "a", Preview: "a"}, {TurnID: "b", Preview: "b", Active: true}, {TurnID: "c", ParentTurnID: "b", Preview: "c", Active: true}}, []string{"├─ b|b", "│  c|c", "└─ a|a"}},
		{"unknown parent", []rpc.TreeTurn{{TurnID: "a", ParentTurnID: "gone", Preview: "a", Active: true}, {TurnID: "b", ParentTurnID: "a", Preview: "b", Active: true}}, []string{"a|a", "b|b"}},
		{"self parent", []rpc.TreeTurn{{TurnID: "a", ParentTurnID: "a", Preview: "a", Active: true}}, []string{"a|a"}},
		{"cycle", []rpc.TreeTurn{{TurnID: "a", ParentTurnID: "b", Preview: "a"}, {TurnID: "b", ParentTurnID: "a", Preview: "b"}, {TurnID: "c", ParentTurnID: "b", Preview: "c"}}, []string{"├─ a|a", "├─ b|b", "└─ c|c"}},
		{"repeated id", []rpc.TreeTurn{{TurnID: "a", Preview: "first", Active: true}, {TurnID: "a", Preview: "second"}}, []string{"├─ first|a", "└─ second|a"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := openTreeList(t, "tree", &rpc.ThreadTreeResponse{Turns: tc.turns})
			if got := treeRows(m); !slices.Equal(got, tc.want) {
				t.Fatalf("tree rows = %q, want %q", got, tc.want)
			}
		})
	}
}
