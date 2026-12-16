package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func (m *model) flowCommand(argument string) tea.Cmd {
	if !m.threadReady() {
		return nil
	}
	arg := strings.TrimSpace(argument)
	seq := m.nextInfoSeq()
	m.openInfo(&infoPanel{
		kind:    infoFlow,
		title:   "Caller flow (1-hop)",
		actions: []string{"↑/↓ scroll · r refresh · Esc close"},
		cursor:  -1,
		loading: true,
		seq:     seq,
		flowArg: arg,
	})
	params := flowQueryParams(m.thread.id, arg)
	return m.callSeq(seq, "flowQuery", rpc.MethodFlowQuery, params, new(rpc.FlowQueryResult))
}

func flowQueryParams(threadID, arg string) rpc.FlowQueryParams {
	params := rpc.FlowQueryParams{ThreadID: threadID}
	if arg == "" {
		return params
	}
	if strings.ContainsAny(arg, "/.") {
		params.Path = arg
	} else {
		params.Symbol = arg
	}
	return params
}

func (m *model) flowKey(key string) tea.Cmd {
	if key != "r" {
		return nil
	}
	return m.flowCommand(m.info.flowArg)
}

func (m *model) applyFlowQuery(msg resultMsg) {
	result, ok := decodeInfoReply[rpc.FlowQueryResult](m, infoFlow, msg, "Flow query failed", "Flow")
	if !ok {
		return
	}
	m.info.body = m.renderFlowBody(result)
	m.info.scroll = 0
}

func (m *model) renderFlowBody(r *rpc.FlowQueryResult) []string {
	th := m.screen.dockTheme()
	var body []string
	if len(r.Symbols) > 0 {
		clean := make([]string, len(r.Symbols))
		for i, s := range r.Symbols {
			clean[i] = sanitizeText(s)
		}
		body = append(body, th.paint(roleDim, "Symbols: ")+th.paintBold(roleText, strings.Join(clean, ", ")), "")
	}
	if len(r.Updated) == 0 && len(r.Untouched) == 0 {
		return append(body, th.paint(roleDim, "No 1-hop callers found for changed symbols."))
	}
	body = append(body, m.renderCallerSection("Untouched", roleWarningText, r.Untouched)...)
	if len(r.Untouched) > 0 && len(r.Updated) > 0 {
		body = append(body, "")
	}
	body = append(body, m.renderCallerSection("Updated", roleAddedText, r.Updated)...)
	return body
}

func (m *model) renderCallerSection(label string, tone role, callers []rpc.FlowCaller) []string {
	if len(callers) == 0 {
		return nil
	}
	th := m.screen.dockTheme()
	lines := []string{th.paintBold(tone, fmt.Sprintf("%s (%d)", label, len(callers)))}
	separator := m.iconSet().separator
	for _, c := range callers {
		loc := fmt.Sprintf("%s:%d", sanitizeText(c.Path), c.Line)
		row := "  " + th.paint(roleText, loc)
		if c.Symbol != "" {
			row += separator + th.paint(roleDim, sanitizeText(c.Symbol))
		}
		if c.Snippet != "" {
			row += separator + th.paint(roleDim, singleLine(c.Snippet))
		}
		lines = append(lines, row)
	}
	return lines
}

func formatASTDiffHeader(summary rpc.ASTDiffSummary, separator string) string {
	var parts []string
	parts = append(parts, formatASTSymbolCounts(summary.Symbols)...)
	if n := len(summary.ImportsAdded); n > 0 {
		parts = append(parts, "+"+pluralText(n, "import"))
	}
	if n := len(summary.ImportsRemoved); n > 0 {
		parts = append(parts, "-"+pluralText(n, "import"))
	}
	if n := len(summary.CallsChanged); n > 0 {
		parts = append(parts, pluralText(n, "call"))
	}
	if len(parts) == 0 && summary.Language == "" {
		return ""
	}
	if len(parts) == 0 {
		return sanitizeText(summary.Language) + separator + pluralText(summary.ChangedLines, "changed line")
	}
	return strings.Join(parts, separator)
}

func formatASTSymbolCounts(symbols []rpc.ASTSymbolDelta) []string {
	var counts [4]int
	for _, sym := range symbols {
		counts[astSymbolBucket(sym.Change)]++
	}
	specs := [4]struct{ prefix, noun string }{
		{"+", "symbol"},
		{"~", "signature"},
		{"~", "symbol"},
		{"-", "symbol"},
	}
	var parts []string
	for i, n := range counts {
		if n > 0 {
			parts = append(parts, specs[i].prefix+pluralText(n, specs[i].noun))
		}
	}
	return parts
}

func astSymbolBucket(change string) int {
	switch change {
	case "added":
		return 0
	case "signature":
		return 1
	case "removed":
		return 3
	default:
		return 2
	}
}

func (m *model) astHeaderLines(summary rpc.ASTDiffSummary, collapsed bool) []string {
	icons := m.iconSet()
	header := formatASTDiffHeader(summary, icons.separator)
	if header == "" {
		return nil
	}
	t := m.screen.theme
	lines := []string{t.paint(roleAccentText, "AST"+icons.separator+header)}
	if !collapsed {
		return lines
	}
	for _, sym := range summary.Symbols {
		lines = append(lines, t.paint(roleDim, formatASTSymbolLine(sym)))
	}
	lines = append(lines, t.paint(roleDim, icons.ellipsis+" "+pluralText(summary.ChangedLines, "changed line")+" collapsed"+icons.separator+"ctrl+o full diff"))
	return lines
}

func formatASTSymbolLine(sym rpc.ASTSymbolDelta) string {
	prefix := "~"
	switch sym.Change {
	case "added":
		prefix = "+"
	case "removed":
		prefix = "-"
	}
	line := fmt.Sprintf("  %s %s %s", prefix, sanitizeText(sym.Kind), sanitizeText(sym.Name))
	if sym.SignatureBefore != "" && sym.SignatureAfter != "" {
		line += fmt.Sprintf(" (%s -> %s)", sanitizeText(sym.SignatureBefore), sanitizeText(sym.SignatureAfter))
	}
	return line
}
