//go:build gui

package panel

import (
	"fmt"
	"strings"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type keywordMatchParams struct {
	ThreadID string `json:"threadId,omitzero"`
	Text     string `json:"text"`
	Kind     string `json:"kind,omitzero"`
}

type keywordMatchEntry struct {
	Word      string `json:"word"`
	ByteRange struct {
		Start int `json:"start"`
		End   int `json:"end"`
	} `json:"byteRange"`
	Hue     [2]int `json:"hue"`
	Effort  string `json:"effort,omitzero"`
	Summary string `json:"summary"`
}

type keywordMatchResult struct {
	Matches []keywordMatchEntry `json:"matches"`
}

type keywordsPanel struct {
	thread      state.ThreadKey
	endpoint    client.EndpointID
	list        pending
	match       pending
	loaded      bool
	matched     bool
	keywords    []rpc.Keyword
	matches     []keywordMatchEntry
	sampleField field
	matchBtn    Button
	insertBtn   Button
	refreshBtn  Button
	wordBtns    []Button
	readErr     string
	matchErr    string
}

func (k *keywordsPanel) open(r shell.Route) {
	*k = keywordsPanel{
		thread:      r.Thread,
		sampleField: newField("Preview prompt text", linePolicy),
	}
}

func (k *keywordsPanel) release(out *[]state.Intent) {
	k.list.release(out)
	k.match.release(out)
}

func (k *keywordsPanel) textInputFocused(gtx layout.Context) bool {
	return k.sampleField.editor != nil && gtx.Focused(k.sampleField.editor.Tag())
}

func (k *keywordsPanel) load(s *scene) {
	k.readErr = ""
	k.endpoint = defaultEndpoint(s.env, k.thread.Endpoint)
	k.list.start(s, request{
		endpoint: k.endpoint,
		method:   "dalgona/keywords/list",
		params:   rpc.DalgonaKeywordsListParams{},
	})
}

func (k *keywordsPanel) runMatch(s *scene) {
	text := strings.TrimSpace(k.sampleField.text())
	if text == "" {
		k.matchErr = "Enter sample prompt text to preview keyword matches."
		return
	}
	k.matchErr = ""
	k.endpoint = defaultEndpoint(s.env, k.thread.Endpoint)
	k.match.start(s, request{
		endpoint: k.endpoint,
		method:   "dalgona/keywords/match",
		params: keywordMatchParams{
			ThreadID: k.thread.Thread,
			Text:     text,
			Kind:     "prompt",
		},
	})
}

func (k *keywordsPanel) settle(s *scene) {
	if v, done := k.list.settle(s); done {
		items, err := decodeCall[[]rpc.Keyword](v)
		if err != nil {
			k.readErr = err.Error()
		} else {
			k.loaded, k.keywords = true, items
			k.wordBtns = make([]Button, len(items))
		}
	}
	if v, done := k.match.settle(s); done {
		res, err := decodeCall[keywordMatchResult](v)
		if err != nil {
			k.matchErr = err.Error()
			s.announce(platform.AnnounceFailure, k.matchErr)
			return
		}
		k.matched, k.matches, k.matchErr = true, res.Matches, ""
		s.announce(platform.AnnounceCompletion, fmt.Sprintf("%d keywords matched", len(res.Matches)))
	}
}

func (k *keywordsPanel) handleClicks(gtx layout.Context, s *scene) {
	ev := k.sampleField.update(gtx, s.frame)
	if k.refreshBtn.Clicked(gtx) && !k.list.running() {
		k.load(s)
	}
	if (ev.submit || k.matchBtn.Clicked(gtx)) && !k.match.running() {
		k.runMatch(s)
	}
	k.handleInsertClicks(gtx, s)
}

func (k *keywordsPanel) handleInsertClicks(gtx layout.Context, s *scene) {
	if s.env.Quote == nil {
		return
	}
	if k.insertBtn.Clicked(gtx) {
		if text := strings.TrimSpace(k.sampleField.text()); text != "" {
			s.env.Quote(text)
			s.close()
			return
		}
	}
	for i := range min(len(k.wordBtns), len(k.keywords)) {
		if k.wordBtns[i].Clicked(gtx) {
			s.env.Quote(k.keywords[i].Word)
			s.close()
			return
		}
	}
}

func (k *keywordsPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	if !k.loaded && k.readErr == "" && !k.list.running() {
		k.load(s)
	}
	k.settle(s)
	k.handleClicks(gtx, s)
	content := k.body(s)
	n, row := rows(content)
	k.matchBtn.Busy = ""
	if k.match.running() {
		k.matchBtn.Busy = "Checking"
	}
	actions := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			return k.matchBtn.Layout(gtx, s.frame, s.env, "Preview match", Point)
		},
		func(gtx layout.Context) layout.Dimensions {
			k.insertBtn.Disabled = s.env.Quote == nil || strings.TrimSpace(k.sampleField.text()) == ""
			return k.insertBtn.Layout(gtx, s.frame, s.env, "Insert prompt", Secondary)
		},
		func(gtx layout.Context) layout.Dimensions {
			return k.refreshBtn.Layout(gtx, s.frame, s.env, "Refresh", Quiet)
		},
	}
	return s.show(gtx, Content{
		Title:   titles["keywords"],
		Context: presetContext(s, k.thread, k.endpoint),
		Rows:    n,
		Row:     row,
		Actions: actions,
		Wide:    true,
	})
}

func (k *keywordsPanel) body(s *scene) []layout.Widget {
	out := []layout.Widget{
		s.note("Active keywords come from config.toml. Preview how a prompt matches or insert a keyword into the composer."),
	}
	switch {
	case k.readErr != "":
		out = append(out, s.alert("Could not load keywords: "+k.readErr))
	case !k.loaded:
		out = append(out, s.note("Loading keywords…"))
	default:
		out = append(out, k.listWidgets(s)...)
	}
	out = append(out,
		s.legend("Prompt preview"),
		func(gtx layout.Context) layout.Dimensions { return k.sampleField.layout(gtx, s) },
	)
	out = append(out, k.matchWidgets(s)...)
	return out
}

func (k *keywordsPanel) listWidgets(s *scene) []layout.Widget {
	out := []layout.Widget{s.legend(fmt.Sprintf("Active keywords (%d)", len(k.keywords)))}
	if len(k.keywords) == 0 {
		return append(out, s.note("No keywords configured."))
	}
	for i := range k.keywords {
		idx := i
		kw := k.keywords[idx]
		out = append(out, func(gtx layout.Context) layout.Dimensions {
			return layout.Flex{Axis: layout.Horizontal, Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, s.code(kw.Word)),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					k.wordBtns[idx].Disabled = s.env.Quote == nil
					return k.wordBtns[idx].Layout(gtx, s.frame, s.env, "Insert", Quiet)
				}),
			)
		})
	}
	return out
}

func (k *keywordsPanel) matchWidgets(s *scene) []layout.Widget {
	if k.matchErr != "" {
		return []layout.Widget{s.alert(k.matchErr)}
	}
	if !k.matched {
		return nil
	}
	if len(k.matches) == 0 {
		return []layout.Widget{s.note("No keywords matched this prompt.")}
	}
	out := []layout.Widget{s.legend(fmt.Sprintf("Matched keywords (%d)", len(k.matches)))}
	for _, m := range k.matches {
		out = append(out, s.para(formatKeywordMatch(m)))
	}
	return out
}

func formatKeywordMatch(m keywordMatchEntry) string {
	parts := []string{m.Word}
	if m.Effort != "" {
		parts = append(parts, "effort "+m.Effort)
	}
	if m.Summary != "" {
		parts = append(parts, m.Summary)
	}
	return strings.Join(parts, " · ")
}
