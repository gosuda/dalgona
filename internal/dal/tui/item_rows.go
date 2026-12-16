package tui

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

var anchorLine = regexp.MustCompile(`^\[.*\S(?:#[0-9A-F]{4}(?:[0-9A-F]{4})?|@r[0-9a-f]{32}\.[0-9a-z]+)\]$`)

func tailoredLines(lines []string) []string {
	return slices.DeleteFunc(slices.Clone(lines), anchorLine.MatchString)
}

func itemBody(item rpc.Item) []string {
	return visibleLines(append(textLines(item.Text), tailoredLines(textLines(item.Output))...))
}

func visibleLines(lines []string) []string {
	if slices.ContainsFunc(lines, func(line string) bool { return strings.TrimSpace(line) != "" }) {
		return lines
	}
	return nil
}

func expanded(level string) bool {
	return level == verbosityHigh || level == verbosityFull
}

func fullDetail(level string, lines []string) []string {
	if level != verbosityFull {
		return nil
	}
	return lines
}

func (m *model) commandRow(item rpc.Item, level string) row {
	command := textinput.ApprovalText(item.Command)
	r := row{mark: "$", subject: firstLine(command), state: statusWord(item.Status), duration: durationText(item.DurationMs), body: m.levelBody(item, visibleLines(textLines(item.Output)), level), dimBody: true, detail: fullDetail(level, textLines(command))}
	if item.ExitCode != nil {
		r.meta = fmt.Sprintf("exit %d", *item.ExitCode)
	}
	return r
}

func changeLabel(kind string) string {
	switch kind {
	case "add":
		return "Created"
	case "delete":
		return "Deleted"
	case "update":
		return "Edited"
	}
	return "Changed"
}

func (m *model) changeRow(change rpc.FileChange, state, level string) row {
	path := textinput.ApprovalText(change.Path)
	r := row{label: changeLabel(change.Kind), subject: path, state: state, detail: fullDetail(level, []string{path})}
	if change.DiffOmitted {
		r.body = []string{m.dimText("diff omitted, larger than 1 MiB")}
		return r
	}
	r.additions, r.deletions, r.hasCounts = change.Additions, change.Deletions, true
	r.body = m.adaptiveDiffBody(change, level)
	return r
}

func (m *model) adaptiveDiffBody(change rpc.FileChange, level string) []string {
	if change.ASTSummary == nil {
		return m.diffBody(change.Diff, level)
	}
	summary := *change.ASTSummary
	collapsed := summary.CollapseBody && !expanded(level)
	header := m.astHeaderLines(summary, collapsed)
	if collapsed && len(header) > 0 {
		return header
	}
	return append(header, m.diffBody(change.Diff, level)...)
}

func (m *model) diffBody(diff, level string) []string {
	rows := parseDiff(diff)
	width := numberWidth(rows)
	cut := 0
	if !expanded(level) && len(rows) > diffPreviewLines+1 {
		cut = len(rows) - diffPreviewLines
		rows = rows[:diffPreviewLines]
	}
	out := make([]string, 0, len(rows)+1)
	for _, r := range rows {
		out = append(out, m.diffRowText(r, width))
	}
	if cut > 0 {
		out = append(out, m.moreLines(cut))
	}
	return out
}

var patchTarget = regexp.MustCompile(`(?m)^\*\*\* (?:Add File|Update File|Delete File|Move to): ([^\r\n]+)`)

func declinedEditTargets(raw jsontext.Value) []string {
	var args struct {
		Path  string   `json:"path"`
		Paths []string `json:"paths"`
		Input string   `json:"input"`
	}
	if json.Unmarshal(raw, &args) != nil {
		return nil
	}
	if len(args.Paths) != 0 {
		return args.Paths
	}
	if args.Path != "" {
		return []string{args.Path}
	}
	for _, match := range patchTarget.FindAllStringSubmatch(args.Input, -1) {
		args.Paths = append(args.Paths, match[1])
	}
	return args.Paths
}

func (m *model) declinedEdit(item rpc.Item) []string {
	targets := declinedEditTargets(item.Arguments)
	if len(targets) == 0 {
		targets = []string{"Change"}
	}
	reason := cmp.Or(item.Output, item.Text)
	if reason != "" {
		reason = ": " + reason
	}
	out := make([]string, 0, 2*len(targets))
	for _, target := range targets {
		out = append(out, m.stateRows("Declined", textLines(sanitizeText(target)+reason))...)
		out = append(out, "")
	}
	return out
}

func (m *model) renderFileChange(item rpc.Item, level string) []string {
	state := statusWord(item.Status)
	if len(item.Changes) == 0 {
		if item.Status == rpc.StatusDeclined {
			return m.declinedEdit(item)
		}
		return m.renderRow(row{label: "Change", state: state})
	}
	var out []string
	if len(item.Changes) > 1 {
		out = append(out, rowGutter+fmt.Sprintf("Changed %d files", len(item.Changes)))
	}
	for _, change := range item.Changes {
		r := m.changeRow(change, state, changeLevel(item.Status, level))
		r.body = m.levelBody(item, r.body, level)
		if item.Status == rpc.StatusDeclined && item.Output != "" {
			r.body = append(textLines(item.Output), r.body...)
		}
		out = append(out, m.renderRow(r)...)
	}
	return out
}

func changeLevel(status, level string) string {
	if status == "failed" && !expanded(level) {
		return verbosityHigh
	}
	return level
}

func toolLabel(tool string) string {
	if tool == "" {
		return "Tool"
	}
	return strings.ToUpper(tool[:1]) + tool[1:]
}

func toolSubject(item rpc.Item) string {
	var args struct {
		Path    string `json:"path"`
		Pattern string `json:"pattern"`
		URL     string `json:"url"`
		Prompt  string `json:"prompt"`
		Code    string `json:"code"`
	}
	_ = json.Unmarshal(item.Arguments, &args)
	for _, value := range []string{args.Path, args.Pattern, args.URL, args.Prompt, args.Code} {
		if value != "" {
			return firstLine(sanitizeText(value))
		}
	}
	return ""
}

func (m *model) advisorCard(item rpc.Item) ([]string, bool) {
	var args struct {
		Advisor  string `json:"advisor"`
		Severity string `json:"severity"`
	}
	if !isAdvisorItem(item) || json.Unmarshal(item.Arguments, &args) != nil {
		return nil, false
	}
	return m.renderAdvisorCard(args.Advisor, args.Severity, item.Output), true
}

func (m *model) evalLines(item rpc.Item, level string) []string {
	var args struct {
		Code string `json:"code"`
	}
	decoded := json.Unmarshal(item.Arguments, &args) == nil
	r := row{label: "Eval", state: statusWord(item.Status), duration: durationText(item.DurationMs), body: m.levelBody(item, itemBody(item), level), dimBody: true}
	switch {
	case !decoded:
	case expanded(level):
		r.subject = firstLine(sanitizeText(args.Code))
		r.detail = fullDetail(level, textLines(sanitizeText(args.Code)))
	default:
		r.subject = pluralText(len(textLines(sanitizeText(args.Code))), "line") + " of code"
	}
	if !expanded(level) && item.Status != "failed" {
		r.body = nil
	}
	return m.renderRow(r)
}

func (m *model) tailLines(lines []string, keep int) []string {
	extra := len(lines) - keep
	if extra < 2 {
		return lines
	}
	return append([]string{m.subtleText("… " + pluralText(extra, "earlier line") + " · ctrl+o")}, lines[extra:]...)
}

func (m *model) moreLines(n int) string {
	return m.dimText("… " + pluralText(n, "more line") + " · ctrl+o")
}

func (m *model) headLines(lines []string) []string {
	extra := len(lines) - toolHeadLines
	if extra < 2 {
		return lines
	}
	return append(slices.Clone(lines[:toolHeadLines]), m.moreLines(extra))
}

func (m *model) levelBody(item rpc.Item, lines []string, level string) []string {
	switch {
	case level == verbosityFull:
		return lines
	case item.Status == "failed":
		return m.tailLines(lines, outputTailLines)
	case level == verbosityHigh, item.Type == "fileChange":
		return lines
	case item.Type == "commandExecution":
		return m.tailLines(lines, outputTailLines)
	}
	return m.headLines(lines)
}

func (m *model) toolRow(item rpc.Item, level string) row {
	body := itemBody(item)
	r := row{label: toolLabel(item.Tool), subject: toolSubject(item), state: statusWord(item.Status), duration: durationText(item.DurationMs), body: m.levelBody(item, body, level), dimBody: true}
	if level == verbosityFull {
		r.detail = argumentLines(item.Arguments)
		if m.screen.cells(r.label) > rowLabelCells {
			r.detail = append([]string{"tool " + item.Tool}, r.detail...)
		}
	}
	if item.Tool == readTool && item.Status == "completed" && !expanded(level) {
		r.meta, r.body = m.lineCountText(len(body)), nil
	}
	return r
}

func argumentLines(raw jsontext.Value) []string {
	args := decodedArguments(raw)
	if len(args) == 1 {
		for _, value := range args {
			return textLines(argumentText(value))
		}
	}
	return keyedLines(args)
}

func decodedArguments(raw jsontext.Value) map[string]jsontext.Value {
	d := jsontext.NewDecoder(bytes.NewReader(raw))
	start, err := d.ReadToken()
	if err != nil || start.Kind() != jsontext.KindBeginObject {
		return nil
	}
	args := make(map[string]jsontext.Value)
	for d.PeekKind() != jsontext.KindEndObject {
		key, keyErr := d.ReadToken()
		if keyErr != nil {
			return nil
		}
		name := key.String()
		value, valueErr := d.ReadValue()
		if valueErr != nil {
			return nil
		}
		end := d.InputOffset()
		args[name] = raw[end-int64(len(value)) : end]
	}
	if _, err = d.ReadToken(); err != nil {
		return nil
	}
	if _, err = d.ReadToken(); !errors.Is(err, io.EOF) {
		return nil
	}
	return args
}

func keyedLines(args map[string]jsontext.Value) []string {
	var out []string
	for _, key := range slices.Sorted(maps.Keys(args)) {
		out = append(out, textLines(sanitizeText(key)+": "+argumentText(args[key]))...)
	}
	return out
}

func argumentText(value jsontext.Value) string {
	return sanitizeText(subagentData(value))
}

func (m *model) renderDynamic(item rpc.Item, level string) []string {
	if card, ok := m.advisorCard(item); ok {
		return card
	}
	if silentTodo(item) {
		return nil
	}
	if item.Tool == evalTool {
		return m.evalLines(item, level)
	}
	if item.Tool == subagentTool {
		return m.renderSubagent(item, nil, level)
	}
	return m.renderRow(m.toolRow(item, level))
}

func (m *model) renderItem(item rpc.Item, level string) []string {
	raw := item.Text
	item = sanitizeItem(item)
	switch item.Type {
	case "userMessage":
		return m.renderPrompt(markKeywords(item.Text, sanitizedSpans(raw, item.Text, spansOf(item.Keywords)), m.screen.theme))
	case "agentMessage":
		if strings.TrimSpace(item.Text) == "" {
			return nil
		}
		if len(item.Text) > markdownFrameBytes {
			return append(strings.Split(item.Text, "\n"), "")
		}
		return append(textLines(m.renderMarkdown(item.Text)), "")
	case "commandExecution":
		return m.renderRow(m.commandRow(item, level))
	case "fileChange":
		return m.renderFileChange(item, level)
	case "dynamicToolCall":
		return m.renderDynamic(item, level)
	default:
		return m.renderOtherItem(item, level)
	}
}

const subagentTool = "task"

func (m *model) attachChild(id string) {
	for i := len(m.live.items) - 1; i >= 0; i-- {
		item := &m.live.items[i]
		if item.Type == "dynamicToolCall" && item.Tool == subagentTool && item.Status == "inProgress" {
			item.children = append(item.children, id)
			return
		}
	}
}

func (m *model) renderSettled(item rpc.Item, children []string, level string) []string {
	if item.Type == "dynamicToolCall" && item.Tool == subagentTool {
		return m.renderSubagent(item, children, level)
	}
	return m.renderItem(item, level)
}

func (m *model) renderSubagent(item rpc.Item, children []string, level string) []string {
	body := m.levelBody(item, subagentResult(item), level)
	if len(children) > 0 {
		links := make([]string, 0, len(children)+len(body))
		for _, id := range children {
			links = append(links, "child "+id+" · /resume "+id)
		}
		body = append(links, body...)
	}
	r := row{label: "Subagent", subject: toolSubject(item), state: statusWord(item.Status), duration: durationText(item.DurationMs), body: body, dimBody: true}
	if level == verbosityFull {
		r.detail = argumentLines(item.Arguments)
	}
	return m.renderRow(r)
}

func subagentResult(item rpc.Item) []string {
	var result struct {
		Data  jsontext.Value `json:"data"`
		Error string         `json:"error"`
	}
	text := cmp.Or(item.Output, item.Text)
	if json.Unmarshal([]byte(text), &result) != nil {
		return itemBody(item)
	}
	if result.Error != "" {
		return tailoredLines(textLines("error: " + sanitizeText(result.Error)))
	}
	if len(result.Data) == 0 {
		return nil
	}
	return visibleLines(tailoredLines(textLines(argumentText(result.Data))))
}

func subagentData(data jsontext.Value) string {
	var text string
	if json.Unmarshal(data, &text) == nil {
		return text
	}
	return string(data)
}

func (m *model) renderOtherItem(item rpc.Item, level string) []string {
	switch item.Type {
	case "reasoning":
		if expanded(level) {
			return m.renderRow(row{label: "Thinking", body: textLines(item.Text), dimBody: true})
		}
		return m.thinkingLine(item.Text)
	case "mcpToolCall":
		return m.renderRow(m.mcpRow(item, level))
	case "contextCompaction":
		return m.renderRow(row{label: "Compacted context", body: textLines(item.Text), dimBody: true})
	}
	return m.renderRow(row{label: item.Type, state: statusWord(item.Status), body: m.levelBody(item, itemBody(item), level), dimBody: true})
}

func (m *model) mcpRow(item rpc.Item, level string) row {
	r := row{label: "Called", subject: item.Server + "/" + item.Tool, state: statusWord(item.Status), duration: durationText(item.DurationMs), body: m.levelBody(item, itemBody(item), level), dimBody: true}
	if level == verbosityFull {
		r.detail = append([]string{r.subject}, keyedLines(decodedArguments(item.Arguments))...)
	}
	return r
}
