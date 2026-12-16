package tui

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

type shellParams struct {
	Command        []string `json:"command"`
	Cwd            string   `json:"cwd"`
	TimeoutMS      int64    `json:"timeoutMs"`
	OutputBytesCap int64    `json:"outputBytesCap"`
}

const (
	shellTimeoutMS = 120000
	shellOutputCap = 65536
	shellMargin    = 10 * time.Second
)

func (m *model) runShell() tea.Cmd {
	command := m.input.composer.shellLine()
	if textinput.Blank(command) {
		return nil
	}
	if m.machineOffline() {
		return nil
	}
	if m.conn.link.Endpoint != "" && m.thread.id != "" && !m.threadReady() {
		return nil
	}
	excluded := m.input.shellExcluded
	m.input.composer.keepShellChips()
	m.input.shells++
	return m.shellCommand(m.input.shells, command, excluded)
}

func (c editor) shellLine() string {
	return c.joined(0, len(c.text), func(ch chip) string {
		if ch.shell {
			return ""
		}
		return ch.text
	})
}

func (c *editor) keepShellChips() {
	kept := slices.DeleteFunc(c.chips, func(ch chip) bool { return !ch.shell })
	c.SetValue("")
	c.chips, c.lead = kept, len(kept)
	c.prune()
}

func (m *model) shellCommand(n int, command string, excluded bool) tea.Cmd {
	argv := []string{"sh", "-c", command}
	if m.conn.platformFamily == "windows" {
		argv = []string{"cmd", "/C", command}
	}
	params := shellParams{Command: argv, Cwd: m.workDir(), TimeoutMS: shellTimeoutMS, OutputBytesCap: shellOutputCap}
	client, done, clock := m.conn.client, m.conn.done, m.conn.clock
	return m.conn.link.scope(func() tea.Msg {
		if client == nil {
			return shellResultMsg{n: n, command: command, excluded: excluded, err: errors.New("rpc client is not connected")}
		}
		ctx, cancel := boundedContext(done, shellTimeoutMS*time.Millisecond+shellMargin)
		defer cancel()
		started := clock()
		var result rpc.CommandExecResponse
		err := client.Call(ctx, "command/exec", params, &result)
		return shellResultMsg{n: n, command: command, excluded: excluded, result: result, err: err, elapsed: clock().Sub(started)}
	})
}

func (m *model) applyShell(msg shellResultMsg) {
	key := "shell:" + strconv.Itoa(msg.n)
	ms := msg.elapsed.Milliseconds()
	command := textinput.DisplayLine(msg.command)
	rowMark := "!"
	if msg.excluded {
		rowMark = "!!"
	}
	detail := textLines(sanitizeText(textinput.DisplayBlock(msg.command)))
	if msg.err != nil {
		r := row{label: rowMark, subject: command, state: rpc.StatusFailed, duration: durationText(&ms), body: textLines(sanitizeText(msg.err.Error())), dimBody: true}
		full := r
		full.detail = detail
		m.commitFull(key, m.renderRow(r), m.renderRow(full))
		return
	}
	output := shellOutput(msg.result)
	exit := msg.result.ExitCode
	status := "completed"
	if exit != 0 {
		status = "failed"
	} else {
		m.thread.candyFails = 0
	}
	item := rpc.Item{Type: "commandExecution", Command: command, Status: status, Output: output, ExitCode: &exit, DurationMs: &ms}
	full := m.commandRow(item, verbosityFull)
	full.mark, full.label, full.detail = "", rowMark, detail
	summary := full
	summary.body, summary.detail = nil, nil
	summary.output(full.body, verbosityMedium)
	m.commitSummary(key, summary, m.renderRow(full))
	if msg.excluded || !m.draftHoldsOnlyShellOutput() {
		return
	}
	label := fmt.Sprintf("[Shell #%d exit %d, %s]", msg.n, exit, pluralText(len(textLines(output)), "line"))
	m.input.composer.addChip(chip{label: label, text: shellExpansion(command, exit, output), shell: true})
}

func (m *model) draftHoldsOnlyShellOutput() bool {
	composer := &m.input.composer
	if len(composer.text) > 0 {
		return false
	}
	return !slices.ContainsFunc(composer.chips, func(ch chip) bool { return !ch.shell })
}

func shellOutput(result rpc.CommandExecResponse) string {
	var parts []string
	for _, text := range []string{result.Stdout, result.Stderr} {
		if text != "" {
			parts = append(parts, strings.TrimSuffix(text, "\n"))
		}
	}
	return sanitizeText(strings.Join(parts, "\n"))
}

func shellExpansion(command string, exit int, output string) string {
	fence := strings.Repeat("`", max(3, longestBacktickRun(output)+1))
	span := "`"
	if strings.Contains(command, "`") {
		span, command = "``", " "+command+" "
	}
	return fmt.Sprintf("Output of %s%s%s (exit %d):\n%s\n%s\n%s", span, command, span, exit, fence, output, fence)
}

func longestBacktickRun(text string) int {
	longest, run := 0, 0
	for _, r := range text {
		if r != '`' {
			run = 0
			continue
		}
		run++
		longest = max(longest, run)
	}
	return longest
}
