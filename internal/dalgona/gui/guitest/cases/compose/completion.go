//go:build gui

package compose

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"slices"
	"testing"
	"time"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const mention = "Check @chrome"

func workspace(f *guitest.Fixture) error {
	f.Handlers["dalgona/workspace/search"] = func(_ context.Context, raw jsontext.Value) (any, error) {
		var p struct {
			WorkspaceID string `json:"workspaceId"`
			Query       string `json:"query"`
			Limit       int    `json:"limit"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.WorkspaceID != "frame-workspace" || p.Query != "chrome" || p.Limit != 20 {
			return nil, fmt.Errorf("unexpected workspace search: %s", raw)
		}
		return jsontext.Value(`{"entries":[{"path":"ui/chrome.go","score":100,"matches":[]},{"path":"ui/chrome_test.go","score":90,"matches":[]}],"incomplete":false}`), nil
	}
	f.Handlers[rpc.MethodSymbolSearch] = func(context.Context, jsontext.Value) (any, error) {
		return rpc.SymbolSearchResult{Symbols: []rpc.SymbolMatch{}}, nil
	}
	return conversation(f)
}

func denied(f *guitest.Fixture) error {
	f.Handlers[rpc.MethodWorkspaceOpen] = func(context.Context, jsontext.Value) (any, error) {
		return nil, rpc.NativeKind(rpc.ErrorPermissionDenied)
	}
	return workspace(f)
}

func pending(t *testing.T, r *guitest.Rig) {
	focus(t, r)
	enterText(t, r, mention)
	check(t, r.Advance(119*time.Millisecond))
	if got := r.View.FileSearch(draft); got.Ticket != 0 {
		t.Fatalf("searched before debounce: %+v", got)
	}
	if !r.HasLabel("Searching files…") {
		t.Fatal("no file search feedback during debounce")
	}
}

func openFiles(t *testing.T, r *guitest.Rig) {
	pending(t, r)
	check(t, r.Advance(time.Millisecond))
	check(t, r.Until("workspace file matches", func() bool {
		return r.View.FileSearch(draft).Phase == state.SearchDone && r.View.DraftKeywords(draft).Text == mention
	}))
	fs := r.View.FileSearch(draft)
	if fs.Query != "chrome" || fs.Root != "/workspace/dalgona" || fs.Incomplete || !slices.Equal(fs.Paths, []string{"ui/chrome.go", "ui/chrome_test.go"}) {
		t.Fatalf("wrong workspace results: %+v", fs)
	}
	choice(t, r, "chrome.go")
}

func selectFile(t *testing.T, r *guitest.Rig) {
	openFiles(t, r)
	check(t, r.Key(key.NameDownArrow, 0))
	choice(t, r, "chrome_test.go")
}

func acceptFile(t *testing.T, r *guitest.Rig) {
	selectFile(t, r)
	check(t, r.Key(key.NameReturn, 0))
	const want = "Check @ui/chrome_test.go "
	check(t, r.Until("selected file inserted", func() bool { return r.View.Draft(draft).Text == want }))
	editor(t, r, want, textinput.Range{Start: len(want), End: len(want)})
	if _, open := r.Button("chrome_test.go"); open || len(r.View.Mutations()) != 0 {
		t.Fatal("accepting a file must dismiss the list without submitting the prompt")
	}
}

func cancelFiles(t *testing.T, r *guitest.Rig) {
	openFiles(t, r)
	check(t, r.Key(key.NameEscape, 0))
	editor(t, r, mention, textinput.Range{Start: len(mention), End: len(mention)})
	if _, open := r.Button("chrome.go"); open || r.View.Draft(draft).Text != mention {
		t.Fatal("Escape must dismiss the file list without replacing the mention")
	}
}

func deniedFiles(t *testing.T, r *guitest.Rig) {
	pending(t, r)
	check(t, r.Advance(time.Millisecond))
	check(t, r.Until("declined workspace read grant", func() bool {
		fs := r.View.FileSearch(draft)
		return fs.Phase == state.SearchDeclined && fs.Query == "chrome" && fs.Err != nil && len(fs.Paths) == 0
	}))
	editor(t, r, mention, textinput.Range{Start: len(mention), End: len(mention)})
	if !r.HasLabel("Read access to the workspace was declined") {
		t.Fatal("workspace refusal must be distinguished from an empty result")
	}
}
