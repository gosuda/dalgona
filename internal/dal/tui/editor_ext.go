package tui

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
)

type externalEditorMsg struct {
	path string
	err  error
}

func (m *model) openExternalEditor() tea.Cmd {
	if m.textMode() != inputPrompt {
		return nil
	}
	raw := cmp.Or(strings.TrimSpace(m.envValue("VISUAL")), strings.TrimSpace(m.envValue("EDITOR")))
	argv := parseEditorCommand(raw)
	if len(argv) == 0 {
		m.noticef("set $EDITOR or $VISUAL to edit drafts externally")
		return nil
	}
	m.saveWorkspaceDraft()
	tmp, err := os.CreateTemp("", "dal-draft-*.md")
	if err != nil {
		m.errorf("cannot create draft temp file: %v", err)
		return nil
	}
	path := tmp.Name()
	_, writeErr := tmp.WriteString(m.input.composer.Expanded())
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		_ = os.Remove(path)
		m.errorf("cannot write draft temp file: %v", err)
		return nil
	}
	cmd := exec.Command(argv[0], append(argv[1:], path)...)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return externalEditorMsg{path: path, err: err}
	})
}

func (m *model) applyExternalEditor(msg externalEditorMsg) {
	if msg.path != "" {
		defer func() { _ = os.Remove(msg.path) }()
	}
	if msg.err != nil {
		m.errorf("external editor failed: %v", msg.err)
		return
	}
	data, err := os.ReadFile(msg.path)
	if err != nil {
		m.errorf("cannot read edited draft: %v", err)
		return
	}
	edited := strings.TrimSuffix(textinput.NewlinesToLF(string(data)), "\n")
	if err := (textinput.Field{Name: "draft"}).Check(edited); err != nil {
		m.refuseInsert("Prompt", err)
		return
	}
	m.input.composer.SetValue(edited)
	m.saveWorkspaceDraft()
	m.noticef("Draft updated from editor")
}

type editorParser struct {
	args  []string
	cur   strings.Builder
	quote byte
	inTok bool
}

func (p *editorParser) flush() {
	if !p.inTok {
		return
	}
	p.args = append(p.args, p.cur.String())
	p.cur.Reset()
	p.inTok = false
}

func (p *editorParser) step(ch byte) {
	if p.quote != 0 {
		if ch == p.quote {
			p.quote = 0
			return
		}
		p.cur.WriteByte(ch)
		return
	}
	if ch == '"' || ch == '\'' {
		p.quote, p.inTok = ch, true
		return
	}
	if ch == ' ' || ch == '\t' {
		p.flush()
		return
	}
	p.cur.WriteByte(ch)
	p.inTok = true
}

func parseEditorCommand(raw string) []string {
	var p editorParser
	for i := 0; i < len(raw); i++ {
		p.step(raw[i])
	}
	p.flush()
	return p.args
}

func workspaceDraftPath(cwd string) (string, bool) {
	if cwd == "" {
		return "", false
	}
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		return "", false
	}
	cacheDir, err := os.UserCacheDir()
	if err != nil || cacheDir == "" {
		return "", false
	}
	sum := sha256.Sum256([]byte(filepath.Clean(cwd)))
	name := hex.EncodeToString(sum[:16]) + ".draft"
	return filepath.Join(cacheDir, "dalgona", "drafts", name), true
}

func (m *model) saveWorkspaceDraft() {
	if m.input.mode != inputPrompt {
		return
	}
	path, ok := workspaceDraftPath(m.workDir())
	if !ok {
		return
	}
	text := m.input.composer.Expanded()
	if textinput.Blank(text) {
		_ = os.Remove(path)
		return
	}
	_ = writeFileAtomic(path, []byte(text))
}

func (m *model) clearWorkspaceDraft() {
	if path, ok := workspaceDraftPath(m.workDir()); ok {
		_ = os.Remove(path)
	}
}

func (m *model) restoreWorkspaceDraft() {
	cwd := m.workDir()
	if cwd == "" || m.input.draftRestored == cwd || !m.input.composer.empty() {
		return
	}
	m.input.draftRestored = cwd
	path, ok := workspaceDraftPath(cwd)
	if !ok {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	text := textinput.NewlinesToLF(string(data))
	if textinput.Blank(text) || (textinput.Field{Name: "draft"}).Check(text) != nil {
		return
	}
	m.input.composer.recall(text, slashStart([]rune(text)) >= 0)
	m.noticef("Restored workspace draft")
}

func writeFileAtomic(dst string, data []byte) (retErr error) {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".draft-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer func() {
		if retErr != nil {
			_ = os.Remove(tmpPath)
		}
	}()
	_, writeErr := tmp.Write(data)
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return err
	}
	return os.Rename(tmpPath, dst)
}

var approvalCycleOrder = []string{"ask", "auto", "yolo"}

func (m *model) cyclePromptMode() tea.Cmd {
	if levels := m.thread.levels[m.thread.modelName]; len(levels) >= 2 {
		return m.cyclePromptEffort(levels)
	}
	return m.cycleApprovalMode()
}

type modeCycleState struct {
	kind          string
	threadID      string
	priorApproval string
	priorSandbox  string
	priorEffort   string
	nextApproval  string
	nextSandbox   string
	nextEffort    string
}

func (m *model) captureModeCycle(kind string) modeCycleState {
	return modeCycleState{
		kind:          kind,
		threadID:      m.thread.id,
		priorApproval: m.thread.approvalMode,
		priorSandbox:  m.thread.sandbox,
		priorEffort:   m.thread.effort,
	}
}

func (m *model) cyclePromptEffort(levels []string) tea.Cmd {
	state := m.captureModeCycle("effort")
	idx := slices.Index(levels, m.thread.effort)
	next := levels[(idx+1)%len(levels)]
	m.thread.effort = next
	state.nextEffort = next
	m.noticef("effort set to %s", next)
	if m.conn.client == nil {
		return nil
	}
	params := rpc.ConfigValueWriteParams{KeyPath: "model_reasoning_effort", MergeStrategy: "replace", Value: next}
	return m.callState("modeCycle", "config/value/write", params, state, "effort:"+next)
}

func (m *model) cycleApprovalMode() tea.Cmd {
	state := m.captureModeCycle("approval")
	idx := slices.Index(approvalCycleOrder, m.thread.approvalMode)
	next := approvalCycleOrder[(idx+1)%len(approvalCycleOrder)]
	sandbox := "workspace-write"
	if next == "yolo" {
		sandbox = "off"
	}
	m.thread.approvalMode = next
	m.thread.sandbox = sandbox
	state.nextApproval = next
	state.nextSandbox = sandbox
	m.noticef("mode set to %s", next)
	if m.conn.client == nil {
		return nil
	}
	params := settingsBatch{Edits: []settingEdit{
		{KeyPath: "approval_policy", Value: approvalPolicy(next), MergeStrategy: "replace"},
		{KeyPath: "sandbox_mode", Value: sandboxPolicy(sandbox), MergeStrategy: "replace"},
	}}
	return m.callState("modeCycle", "config/batchWrite", params, state, "mode:"+next)
}

func (m *model) applyModeCycleResult(msg resultMsg) {
	state, hasState := msg.value.(modeCycleState)
	if msg.err != nil {
		if hasState && m.thread.id == state.threadID {
			m.rollbackModeCycle(state)
		}
		m.errorf("mode change failed: %v", msg.err)
		return
	}
	if hasState && state.kind == "approval" && (m.thread.id != state.threadID || m.thread.approvalMode == state.nextApproval) {
		m.setPref("approval", state.nextApproval)
	}
}

func (m *model) rollbackModeCycle(state modeCycleState) {
	if state.kind == "effort" && m.thread.effort == state.nextEffort {
		m.thread.effort = state.priorEffort
		return
	}
	if state.kind == "approval" && m.thread.approvalMode == state.nextApproval && m.thread.sandbox == state.nextSandbox {
		m.thread.approvalMode = state.priorApproval
		m.thread.sandbox = state.priorSandbox
	}
}
