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
		m.errorf("Draft creation failed: %s. Check temporary folder permissions.", failureCause(err))
		return nil
	}
	path := tmp.Name()
	_, writeErr := tmp.WriteString(m.input.composer.Expanded())
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		_ = os.Remove(path)
		m.errorf("Draft write failed: %s. Check temporary disk space.", failureCause(err))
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
		m.errorf("External editor failed: %s. Check $VISUAL or $EDITOR.", failureCause(msg.err))
		return
	}
	data, err := os.ReadFile(msg.path)
	if err != nil {
		m.errorf("Draft read failed: %s. Edit the original draft in the composer.", failureCause(err))
		return
	}
	edited := strings.TrimSuffix(textinput.NewlinesToLF(string(data)), "\n")
	if err := (textinput.Field{Name: "draft"}).Check(edited); err != nil {
		m.refuseInsert("Prompt", err)
		return
	}
	m.input.composer.SetValue(edited)
	m.noticef("Draft updated from editor")
	m.saveWorkspaceDraft()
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

func (c editor) commandDraft() bool {
	if !c.readsSlash() {
		return false
	}
	start := c.slashStart() + 1
	return !slices.Contains(c.text[start:slashTokenEnd(c, start)], '/')
}

func (m *model) writableDraftPath() (string, bool) {
	if m.input.panelDraft != nil || (m.thread.id == "" && m.input.composer.commandDraft()) {
		return "", false
	}
	return workspaceDraftPath(m.workDir())
}

func (m *model) saveWorkspaceDraft() {
	if m.input.mode != inputPrompt {
		return
	}
	path, ok := m.writableDraftPath()
	if !ok {
		return
	}
	text := m.input.composer.Expanded()
	if textinput.Blank(text) {
		m.removeWorkspaceDraft(path)
		return
	}
	err := writeFileAtomic(path, []byte(text))
	if err == nil {
		if m.thread.id == "" {
			m.input.draftRestored = m.workDir()
		}
		m.input.draftFailure = ""
		return
	}
	failure := draftFailureKey(path, err)
	if failure != m.input.draftFailure {
		m.input.draftFailure = failure
		m.errorf("Draft save failed: %s. Check cache permissions and disk space.", failureCause(err))
	}
}

func draftFailureKey(path string, err error) string {
	if e, ok := errors.AsType[*os.PathError](err); ok {
		return path + ":" + e.Op + ":" + e.Err.Error()
	}
	if e, ok := errors.AsType[*os.LinkError](err); ok {
		return path + ":" + e.Op + ":" + e.Err.Error()
	}
	return path + ":" + err.Error()
}

func (m *model) clearWorkspaceDraft() {
	if path, ok := m.writableDraftPath(); ok {
		m.removeWorkspaceDraft(path)
	}
}

func (m *model) removeWorkspaceDraft(path string) {
	if m.thread.id == "" && m.input.draftRestored != m.workDir() {
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		m.errorf("Draft removal failed: %s. Check cache permissions.", failureCause(err))
		return
	}
	m.input.draftFailure = ""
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
	priorEffort   string
	nextApproval  string
	nextEffort    string
}

func (m *model) captureModeCycle(kind string) modeCycleState {
	return modeCycleState{
		kind:          kind,
		threadID:      m.thread.id,
		priorApproval: m.thread.approvalMode,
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
	m.thread.approvalMode = next
	state.nextApproval = next
	m.noticef("mode set to %s", next)
	if m.conn.client == nil {
		return nil
	}
	params := rpc.ConfigValueWriteParams{KeyPath: "approval_policy", MergeStrategy: "replace", Value: approvalPolicy(next)}
	return m.callState("modeCycle", "config/value/write", params, state, "mode:"+next)
}

func (m *model) applyModeCycleResult(msg resultMsg) {
	state, hasState := msg.value.(modeCycleState)
	if msg.err != nil {
		if hasState && m.thread.id == state.threadID {
			m.rollbackModeCycle(state)
		}
		m.errorf("Mode change failed: %s. Check the current mode and try again.", failureCause(msg.err))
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
	if state.kind == "approval" && m.thread.approvalMode == state.nextApproval {
		m.thread.approvalMode = state.priorApproval
	}
}
