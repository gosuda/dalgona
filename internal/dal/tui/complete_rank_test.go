package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func itemIDs(items []listItem) []string {
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = item.id
	}
	return ids
}

func assertIDs(t *testing.T, what string, items []listItem, want ...string) {
	t.Helper()
	if got := itemIDs(items); !slices.Equal(got, want) {
		t.Fatalf("%s = %q, want %q", what, got, want)
	}
}

func TestListFilterOrdersByMatchTier(t *testing.T) {
	t.Parallel()
	list := &listPanel{items: []listItem{
		{id: "subsequence", label: "a_b_c"},
		{id: "substring", label: "zzabcz"},
		{id: "prefix", label: "abcd"},
		{id: "exact", label: "ABC"},
		{id: "none", label: "xyz"},
	}}
	assertIDs(t, "filter abc", list.filtered("abc"), "exact", "prefix", "substring", "subsequence")
}

func TestListFilterRejectsOneLetterTypo(t *testing.T) {
	t.Parallel()
	list := &listPanel{items: []listItem{{id: "typo", label: "abcXefg"}}}
	if got := list.filtered("abcdefg"); len(got) != 0 {
		t.Fatalf("a one-letter typo matched %q", itemIDs(got))
	}
}

func TestModelPickerFilterMatchesDisplayName(t *testing.T) {
	t.Parallel()
	list := newModelList([]rpc.Model{
		{ID: "openai/gpt-x", DisplayName: "Turbo"},
		{ID: "local/turbo-hidden", DisplayName: "Turbo", Hidden: true},
		{ID: "local/qwen", DisplayName: "Qwen"},
	}, "", "")
	assertIDs(t, "filter turbo", list.filtered("turbo"), "openai/gpt-x")
}

func TestLoginFilterRanksWithinKeptGroups(t *testing.T) {
	t.Parallel()
	panel := &loginPanel{filter: "co", providers: []rpc.AuthDescriptor{
		{Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "xcode"}, Group: rpc.AuthGroupProviders},
		{Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "cohere"}, Group: rpc.AuthGroupProviders},
		{Target: rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "zeta"}, Group: rpc.AuthGroupProviders},
		{Target: rpc.AuthTarget{Kind: rpc.AuthKindMCP, ID: "co"}, Group: rpc.AuthGroupRunners},
	}}
	got := make([]string, 0, 3)
	for _, provider := range panel.filteredProviders() {
		got = append(got, provider.Target.ID)
	}
	if want := []string{"cohere", "xcode", "co"}; !slices.Equal(got, want) {
		t.Fatalf("login filter co = %q, want %q", got, want)
	}
}

func TestCommandPaletteFindsCommandDespiteExtraLetter(t *testing.T) {
	t.Parallel()
	assertIDs(t, "palette handofff", commandItems("handofff", true), "handoff")
}

func mentionModel(t *testing.T, caller caller) model {
	t.Helper()
	m := newTestModel(caller, Options{Cwd: "/work"})
	m, _ = drive(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
	m, _ = drive(t, m, resultMsg{op: "levels", value: &rpc.ModelListResponse{Data: []rpc.Model{
		{ID: "openai/gpt-5", DisplayName: "GPT-5"},
		{ID: "secret/gpt-hidden", Hidden: true},
		{ID: "anthropic/opus", DisplayName: "Opus"},
		{ID: "openai/gpt-4", DisplayName: "GPT-4"},
		{ID: "openai/gpt-mini"},
		{ID: "local/gpt-small"},
		{ID: "local/gpt-tiny"},
		{ID: "local/g_p_t"},
	}}})
	return m
}

func TestExactPaletteRejectsArgumentsAndChips(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"/clear", "/exit"} {
		for _, tail := range []string{" arg", pasteLines(12)} {
			m := mentionModel(t, &fileSearchCaller{})
			m, _ = drive(t, m, tea.PasteMsg{Content: tail})
			m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyHome})
			m, _ = typeCommand(t, m, name)
			if m.input.popup == nil || len(m.input.popup.items) == 0 || m.input.popup.selected() != name[1:] {
				t.Fatalf("missing palette for %s", name)
			}
			m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
			if m.notice != "usage: "+name || m.input.composer.Expanded() != name+tail {
				t.Errorf("%s with %d pasted bytes: notice %q, draft preserved %v", name, len(tail), m.notice, m.input.composer.Expanded() == name+tail)
			}
		}
	}
}

func TestCatalogRefreshReplacesOpenMentionModels(t *testing.T) {
	t.Parallel()
	for _, query := range []string{"@m:", "@gpt"} {
		m := mentionModel(t, &fileSearchCaller{})
		m, _ = typeCommand(t, m, query)
		want := []string{"new/gpt"}
		if query == "@gpt" {
			m, _ = drive(t, m, searchResultMsg{seq: m.input.popup.seq, files: []fileHit{{Path: "gpt.go"}}, symbols: []rpc.SymbolMatch{{Name: "GPT"}}})
			want = []string{"gpt.go", "new/gpt", "GPT"}
		}
		m.input.popup.cursor = len(m.input.popup.items) - 1
		m, _ = drive(t, m, resultMsg{op: "levels", value: &rpc.ModelListResponse{Data: []rpc.Model{{ID: "new/gpt"}}}})
		assertIDs(t, query, m.input.popup.items, want...)
		if m.input.popup.selected() != want[len(want)-1] {
			t.Fatalf("%s selection did not clamp to the last row", query)
		}
	}
}

func TestMissingFileSearchNoticeAlongsideModels(t *testing.T) {
	t.Parallel()
	m := mentionModel(t, &fileSearchCaller{})
	m, _ = typeCommand(t, m, "@gpt")
	m, _ = drive(t, m, searchResultMsg{seq: m.input.popup.seq, err: &rpc.RPCError{Code: -32601}})
	rows := strings.Join(m.popupLines(), "\n")
	assertContains(t, rows, "openai/gpt-5")
	assertContains(t, rows, "File search is unavailable on this server")
}

func TestBareMentionListsNoModels(t *testing.T) {
	t.Parallel()
	m := mentionModel(t, &fileSearchCaller{})
	m, command := typeCommand(t, m, "@")
	m = runFileSearch(t, m, command)
	if got := m.input.popup.items; len(got) != 0 {
		t.Fatalf("bare @ listed %q", itemIDs(got))
	}
}

func TestModelOnlyMentionListsVisibleModelsWithoutFiles(t *testing.T) {
	t.Parallel()
	caller := &fileSearchCaller{hits: []fileHit{{Path: "m/opus.go"}}}
	m := mentionModel(t, caller)
	m, command := typeCommand(t, m, "@m:")
	m = runFileSearch(t, m, command)
	assertIDs(t, "@m: rows", m.input.popup.items,
		"openai/gpt-5", "anthropic/opus", "openai/gpt-4", "openai/gpt-mini", "local/gpt-small", "local/gpt-tiny", "local/g_p_t")
	m, command = typeCommand(t, m, "opus")
	m = runFileSearch(t, m, command)
	assertIDs(t, "@m:opus rows", m.input.popup.items, "anthropic/opus")
	m, _ = drive(t, m, tea.KeyPressMsg{Code: tea.KeyTab})
	if got, want := m.input.composer.Value(), "@anthropic/opus "; got != want {
		t.Fatalf("accepting a model gave %q, want %q", got, want)
	}
}

func TestOpenMentionPutsCloseModelsBetweenFilesAndSymbols(t *testing.T) {
	t.Parallel()
	m := mentionModel(t, &fileSearchCaller{})
	m, _ = typeCommand(t, m, "@gpt")
	m, _ = drive(t, m, searchResultMsg{
		seq:     m.input.popup.seq,
		files:   []fileHit{{Path: "zz/gpt.go"}, {Path: "a/gpt.go"}},
		symbols: []rpc.SymbolMatch{{Name: "GptClient", Path: "a/gpt.go", Line: 3}},
	})
	assertIDs(t, "@gpt rows", m.input.popup.items,
		"zz/gpt.go", "a/gpt.go", "openai/gpt-5", "openai/gpt-4", "openai/gpt-mini", "local/gpt-small", "GptClient")
}

func TestLocalFolderEntriesRankBeforeTheCap(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, name := range []string{"Abc1", "Abc2", "Abc3", "Abc4", "Abc5", "Abc6", "Abc7", "Abc8", "Abc9", "abc", "xabc"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := localDirEntries(filepath.Dir(dir), filepath.Base(dir)+"/abc")
	if len(got) != popupItems || got[0] != filepath.Base(dir)+"/abc" || slices.Contains(got, filepath.Base(dir)+"/xabc") {
		t.Fatalf("folder entries for abc = %q", got)
	}
}

func TestOpenMentionKeepsModelRowsWhenFilesFillTheCap(t *testing.T) {
	t.Parallel()
	m := mentionModel(t, &fileSearchCaller{})
	m, _ = typeCommand(t, m, "@local/gpt-")
	files := make([]fileHit, 0, popupItems)
	for i := range popupItems {
		files = append(files, fileHit{Path: fmt.Sprintf("f%d.go", i)})
	}
	m, _ = drive(t, m, searchResultMsg{seq: m.input.popup.seq, files: files, symbols: []rpc.SymbolMatch{{Name: "Gpt"}}})
	assertIDs(t, "@local/gpt- rows", m.input.popup.items,
		"f0.go", "f1.go", "f2.go", "f3.go", "f4.go", "f5.go", "local/gpt-small", "local/gpt-tiny")
}
