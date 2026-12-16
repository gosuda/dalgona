package tui

import (
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

const (
	copyKind  = "copy"
	copyTitle = "Copy to the clipboard"
	copyLimit = 1 << 20
)

const (
	copiedAnswer  = "answer"
	copiedCode    = "code block"
	copiedCommand = "command"
)

type copyTarget struct {
	what  string
	label string
	text  string
}

type codeBlock struct {
	lang string
	text string
}

func (m *model) copyCommand(argument string) tea.Cmd {
	if argument != "" && argument != "code" && argument != "cmd" {
		m.noticef("usage: /copy, /copy code, or /copy cmd")
		return nil
	}
	if !m.threadReady() {
		return nil
	}
	params := rpc.ThreadReadParams{ThreadID: m.thread.id, IncludeTurns: true}
	if argument == "" {
		return m.listCall(copyKind, "thread/read", params, new(rpc.ThreadReadResponse))
	}
	return m.call("copyLatest", "thread/read", params, new(rpc.ThreadReadResponse), argument)
}

func (m *model) applyCopy(msg resultMsg) tea.Cmd {
	response, ok := msg.value.(*rpc.ThreadReadResponse)
	if !ok {
		return m.unexpectedResult("thread")
	}
	if response.Thread.ID != m.thread.id {
		return nil
	}
	targets := copyTargets(response.Thread.Turns)
	if msg.op == "copyLatest" {
		return m.copyLatest(targets, msg.text)
	}
	if m.staleListReply(msg) {
		return nil
	}
	if len(targets) == 0 {
		m.noticef("nothing to copy yet; send a prompt first")
		return nil
	}
	list := &listPanel{kind: copyKind, title: copyTitle, copies: targets}
	separator := m.iconSet().separator
	for i, target := range targets {
		list.items = append(list.items, listItem{id: strconv.Itoa(i), label: copyLabel(target.label, target.text, separator), detail: pluralText(len(textLines(target.text)), "line")})
	}
	m.openList(list)
	return nil
}

func (m *model) copyLatest(targets []copyTarget, argument string) tea.Cmd {
	what := copiedCode
	if argument == "cmd" {
		what = copiedCommand
	}
	for _, target := range targets {
		if target.what == what {
			return m.sendToClipboard(target)
		}
	}
	m.noticef("no %s to copy yet", what)
	return nil
}

func (m *model) copyChosen(item listItem) tea.Cmd {
	targets := m.list.copies
	m.closeList()
	index, err := strconv.Atoi(item.id)
	if err != nil || index < 0 || index >= len(targets) {
		return nil
	}
	return m.sendToClipboard(targets[index])
}

func (m *model) sendToClipboard(target copyTarget) tea.Cmd {
	if len(target.text) > copyLimit {
		m.errorf("%s is %s; clipboard limit: 1 MiB; ask the agent to write it to a file", target.what, overLimitSize(len(target.text), copyLimit))
		return nil
	}
	m.noticef("sent %s to the terminal clipboard%s%s", target.what, m.iconSet().separator, pluralText(len(textLines(target.text)), "line"))
	return tea.SetClipboard(target.text)
}

func copyTargets(turns []rpc.Turn) []copyTarget {
	var targets []copyTarget
	for _, turn := range turns {
		for _, item := range turn.Items {
			targets = append(targets, itemCopyTargets(item)...)
		}
	}
	slices.Reverse(targets)
	return targets
}

func itemCopyTargets(item rpc.Item) []copyTarget {
	switch {
	case item.Type == rpc.KindAgent && !textinput.Blank(item.Text):
		targets := []copyTarget{{what: copiedAnswer, label: "Answer", text: item.Text}}
		for _, block := range codeBlocks(item.Text) {
			head := "Code"
			if block.lang != "" {
				head += " " + singleLine(block.lang)
			}
			targets = append(targets, copyTarget{what: copiedCode, label: head, text: block.text})
		}
		return targets
	case item.Type == rpc.KindCommand && !textinput.Blank(item.Command):
		return []copyTarget{{what: copiedCommand, label: "Command", text: item.Command}}
	}
	return nil
}

func copyLabel(head, text, separator string) string {
	for line := range strings.SplitSeq(text, "\n") {
		if !textinput.Blank(line) {
			return head + separator + singleLine(line)
		}
	}
	return head
}

func codeBlocks(text string) []codeBlock {
	var blocks []codeBlock
	var fence, lang string
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		switch {
		case fence == "":
			fence, lang = openFence(line)
		case closesFence(line, fence):
			blocks = appendCodeBlock(blocks, lang, lines)
			fence, lines = "", nil
		default:
			lines = append(lines, line)
		}
	}
	return appendCodeBlock(blocks, lang, lines)
}

func openFence(line string) (fence, lang string) {
	marker, ok := fenceOpener(line)
	if !ok {
		return "", ""
	}
	if info := strings.Fields(line[strings.Index(line, marker)+len(marker):]); len(info) > 0 {
		lang = info[0]
	}
	return marker, lang
}

func closesFence(line, fence string) bool {
	trimmed := strings.TrimSpace(line)
	return len(trimmed) >= len(fence) && strings.Trim(trimmed, fence[:1]) == ""
}

func appendCodeBlock(blocks []codeBlock, lang string, lines []string) []codeBlock {
	if len(lines) == 0 {
		return blocks
	}
	return append(blocks, codeBlock{lang: lang, text: strings.Join(lines, "\n")})
}
