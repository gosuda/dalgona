package tui

import (
	"crypto/sha256"
	"encoding/hex"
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
	raw := strings.TrimSpace(m.envValue("VISUAL"))
	if raw == "" {
		raw = strings.TrimSpace(m.envValue("EDITOR"))
	}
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
	content := m.input.composer.Expanded()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(path)
		m.errorf("cannot write draft temp file: %v", err)
		return nil
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(path)
		m.errorf("cannot close draft temp file: %v", err)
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
	if err := writeFileAtomic(path, []byte(text)); err != nil {
		return
	}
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

func writeFileAtomic(dst string, data []byte) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".draft-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

var approvalCycleOrder = []string{"ask", "auto", "yolo"}

func (m *model) cyclePromptMode() tea.Cmd {
	if levels := m.thread.levels[m.thread.modelName]; len(levels) >= 2 {
		return m.cyclePromptEffort(levels)
	}
	return m.cycleApprovalMode()
}

func (m *model) cyclePromptEffort(levels []string) tea.Cmd {
	idx := slices.Index(levels, m.thread.effort)
	next := levels[(idx+1)%len(levels)]
	m.thread.effort = next
	m.noticef("effort set to %s", next)
	if m.conn.client == nil {
		return nil
	}
	params := rpc.ConfigValueWriteParams{KeyPath: "model_reasoning_effort", MergeStrategy: "replace", Value: next}
	return m.call("modeCycle", "config/value/write", params, nil, "effort:"+next)
}

func (m *model) cycleApprovalMode() tea.Cmd {
	idx := slices.Index(approvalCycleOrder, m.thread.approvalMode)
	next := approvalCycleOrder[(idx+1)%len(approvalCycleOrder)]
	m.thread.approvalMode = next
	if next == "yolo" {
		m.thread.sandbox = "off"
	} else {
		m.thread.sandbox = "workspace-write"
	}
	m.noticef("mode set to %s", next)
	if m.conn.client == nil {
		return nil
	}
	params := rpc.ConfigValueWriteParams{KeyPath: "approval_policy", MergeStrategy: "replace", Value: approvalPolicy(next)}
	return m.call("modeCycle", "config/value/write", params, nil, "mode:"+next)
}

func (m *model) applyModeCycleResult(msg resultMsg) {
	if msg.err != nil {
		m.errorf("mode change failed: %v", msg.err)
	}
}
