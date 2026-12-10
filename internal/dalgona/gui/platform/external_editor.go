package platform

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	ErrNoExternalEditor  = errors.New("set $VISUAL or $EDITOR to edit drafts in an external editor")
	ErrInvalidEditorUTF8 = errors.New("external editor saved invalid UTF-8; restored previous draft")
)

func EditExternal(ctx context.Context, text string) (string, error) {
	spec := strings.TrimSpace(os.Getenv("VISUAL"))
	if spec == "" {
		spec = strings.TrimSpace(os.Getenv("EDITOR"))
	}
	if spec == "" {
		return text, ErrNoExternalEditor
	}
	argv, err := splitEditorCommand(spec)
	if err != nil || len(argv) == 0 {
		return text, fmt.Errorf("invalid $EDITOR command: %w", err)
	}
	return runExternalEditor(ctx, argv[0], argv[1:], text)
}

func runExternalEditor(ctx context.Context, bin string, args []string, text string) (string, error) {
	f, err := os.CreateTemp("", "dalgona-draft-*.md")
	if err != nil {
		return text, err
	}
	path := f.Name()
	defer func() { _ = os.Remove(path) }()
	if writeErr := writeEditorTemp(f, text); writeErr != nil {
		return text, writeErr
	}
	cmdArgs := append(append([]string(nil), args...), path)
	cmd := exec.CommandContext(ctx, bin, cmdArgs...)
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return text, fmt.Errorf("external editor failed: %w (%s)", runErr, msg)
		}
		return text, fmt.Errorf("external editor failed: %w", runErr)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return text, err
	}
	if !utf8.Valid(data) {
		return text, ErrInvalidEditorUTF8
	}
	return string(data), nil
}

func writeEditorTemp(f *os.File, text string) error {
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

type editorArgSplitter struct {
	args    []string
	cur     strings.Builder
	quote   rune
	inToken bool
}

func (s *editorArgSplitter) step(r rune) {
	if s.quote != 0 {
		if r == s.quote {
			s.quote = 0
			return
		}
		s.cur.WriteRune(r)
		return
	}
	if r == '\'' || r == '"' {
		s.quote, s.inToken = r, true
		return
	}
	if unicode.IsSpace(r) {
		s.flush()
		return
	}
	s.cur.WriteRune(r)
	s.inToken = true
}

func (s *editorArgSplitter) flush() {
	if s.inToken {
		s.args = append(s.args, s.cur.String())
		s.cur.Reset()
		s.inToken = false
	}
}

func splitEditorCommand(spec string) ([]string, error) {
	var s editorArgSplitter
	for _, r := range spec {
		s.step(r)
	}
	if s.quote != 0 {
		return nil, errors.New("unclosed quote")
	}
	s.flush()
	return s.args, nil
}
