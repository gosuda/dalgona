//go:build gui

package panel

import (
	"runtime"
	"slices"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dalgona/gui/chrome"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	contextComposer   = "composer"
	contextTranscript = "transcript"
	contextRequest    = "request"
	contextList       = "list"
	contextTerminal   = "terminal"
	contextViewer     = "viewer"
	imeNote           = "While an input method composes text, it owns Enter, Escape, the arrows, Tab and its candidate keys."
	terminalNote      = "While the terminal has focus, keys go to the terminal program instead of the composer shortcuts."
)

type keyRow struct {
	keys   string
	action string
}

type keyGroup struct {
	title    string
	contexts []string
	rows     []keyRow
}

type modifiers struct {
	shortcut string
	alt      string
}

func platformModifiers(goos string) modifiers {
	if goos == "darwin" {
		return modifiers{shortcut: "Cmd", alt: "Option"}
	}
	return modifiers{shortcut: "Ctrl", alt: "Alt"}
}

func keyGroups(m modifiers) []keyGroup {
	return []keyGroup{
		{title: "Composer", contexts: []string{contextComposer}, rows: []keyRow{
			{"Enter", "Send, or steer while a turn runs"},
			{"Shift+Enter", "New line"},
			{m.alt + "+Enter", "Queue a follow-up while a turn runs"},
			{"ArrowUp, ArrowDown", "Recall sent messages from the first or last line"},
			{"Ctrl+R", "Reverse search prompt history"},
			{"Ctrl+G", "Edit the current draft in $EDITOR"},
			{"Shift+Tab", "Cycle approval mode or reasoning effort, including auto on supported models"},
			{"@", "Search paths, symbols, and models. @m: lists preset roles first, then models."},
			{"!!cmd", "Run a local workspace shell command excluded from agent context"},
			{"Escape twice", "Interrupt the running turn within two seconds"},
			{"Escape", "Interrupt a rate-limit wait at once"},
			{m.shortcut + "+O", "Open the latest finished row"},
		}},
		{title: "Editing", contexts: []string{contextComposer}, rows: []keyRow{
			{m.shortcut + "+Z", "Undo"},
			{"Shift+" + m.shortcut + "+Z", "Redo"},
			{m.shortcut + "+X, " + m.shortcut + "+C, " + m.shortcut + "+V", "Cut, copy and paste"},
			{"Shift+" + m.shortcut + "+V", "Paste image"},
			{m.shortcut + "+A", "Select all"},
		}},
		{title: "Command or completion list", contexts: []string{contextComposer, contextList}, rows: []keyRow{
			{"ArrowUp, ArrowDown", "Select"},
			{"Enter, Tab", "Accept the selection"},
			{"Escape", "Close the list"},
		}},
		{title: "Requests", contexts: []string{contextRequest}, rows: []keyRow{
			{"y", "Accept the command or file change"},
			{"a", "Accept for this thread"},
			{"n", "Decline"},
			{"Escape", "Cancel the approval and interrupt the turn"},
			{"Escape", "Decline the requested workspace access"},
			{"Escape", "Dismiss a question with no answers"},
			{"Arrows, PageUp, PageDown, Home, End", "Scroll the request details"},
		}},
		{title: "Transcript", contexts: []string{contextTranscript}, rows: []keyRow{
			{m.shortcut + "+O", "Open the latest finished row"},
			{m.shortcut + "+F", "Find in the transcript"},
			{"Enter", "Go to the next match while the find field has focus"},
			{"Escape", "Close find and return focus to the transcript"},
		}},
		{title: "Terminal", contexts: []string{contextTerminal}, rows: []keyRow{
			{"Ctrl+Tab, Ctrl+Shift+Tab", "Move focus out of the terminal"},
		}},
		{title: "Full output viewer", contexts: []string{contextViewer}, rows: []keyRow{
			{"Escape", "Close and return focus"},
		}},
		{title: "Dialogs", rows: []keyRow{
			{"Shift+" + m.shortcut + "+D", "Toggle the inspection drawer"},
			{"Tab, Shift+Tab", "Move between the controls"},
			{"Escape", "Close and return focus"},
		}},
	}
}

func (g keyGroup) shown(context string) bool {
	return context == "" || len(g.contexts) == 0 || slices.Contains(g.contexts, context)
}

type keyPanel struct {
	context string
	goos    string
}

func (k *keyPanel) open(r shell.Route) {
	k.context = r.Context
	if k.goos == "" {
		k.goos = runtime.GOOS
	}
}

func (k *keyPanel) release(*[]state.Intent) {}

func (k *keyPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	var content []layout.Widget
	if k.context == contextTerminal {
		content = append(content, s.para(terminalNote))
	}
	for _, g := range keyGroups(platformModifiers(k.goos)) {
		if !g.shown(k.context) {
			continue
		}
		content = append(content, s.legend(g.title))
		for _, r := range g.rows {
			content = append(content, keyLine(s, r))
		}
	}
	content = append(content, s.note(imeNote))
	if k.context != contextTerminal {
		content = append(content, s.note(terminalNote))
	}
	if k.context == "" || k.context == contextComposer {
		content = append(content, s.legend("Slash commands"))
		for _, cmd := range shell.Commands {
			content = append(content, keyLine(s, keyRow{"/" + cmd.Name, cmd.Summary}))
		}
	}
	n, row := rows(content)
	return s.show(gtx, Content{Title: titles["help"], Context: keyContextLabel(k.context), Rows: n, Row: row})
}

func keyContextLabel(ctx string) string {
	switch ctx {
	case contextComposer:
		return "Context: Composer"
	case contextTranscript:
		return "Context: Transcript"
	case contextRequest:
		return "Context: Request"
	case contextList:
		return "Context: Thread list"
	case contextTerminal:
		return "Context: Terminal"
	case contextViewer:
		return "Context: Full text"
	}
	return "All shortcuts"
}

func keyLine(s *scene, r keyRow) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return chrome.KeySequence(gtx, s.env.Shaper, s.env.Theme.Palette(), r.keys)
			}),
			layout.Flexed(2, s.para(r.action)),
		)
	}
}
