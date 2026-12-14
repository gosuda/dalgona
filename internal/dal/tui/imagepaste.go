package tui

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/textinput"
)

func (m *model) imageRefusal() string {
	if !slices.Contains(m.thread.inputModalities[m.thread.modelName], "image") {
		return "this model does not accept images"
	}
	if len(m.input.composer.images()) >= imageCountLimit {
		return "at most 10 images per prompt"
	}
	return ""
}

func (m *model) imagePasteCmd(content string, at int) tea.Cmd {
	text := textinput.NewlinesToLF(content)
	path, ok := imagePath(strings.TrimSuffix(text, "\n"))
	if !ok {
		return nil
	}
	if refusal := m.imageRefusal(); refusal != "" {
		m.noticef("%s", refusal)
		return nil
	}
	return m.conn.link.scope(pastedImage(text, at, path))
}

func (m *model) clipboardImage() tea.Cmd {
	if m.textMode() != inputPrompt {
		return nil
	}
	if refusal := m.imageRefusal(); refusal != "" {
		m.noticef("%s", refusal)
		return nil
	}
	argv, ok := clipboardTool(runtime.GOOS, os.Getenv, exec.LookPath)
	if !ok {
		m.noticef("image paste needs wl-paste, xclip or pngpaste")
		return nil
	}
	if runtime.GOOS == "windows" || isBase64ClipboardTool(argv) {
		return m.conn.link.scope(clipboardBase64(argv))
	}
	return m.conn.link.scope(clipboardBinary(argv))
}

func overLimitSize(bytes, limit int) string {
	size := fmt.Sprintf("%.3g MiB", float64(bytes)/(1<<20))
	if size == fmt.Sprintf("%d MiB", limit>>20) {
		return "just over " + size
	}
	return size
}

func (m *model) applyImage(msg imageMsg) {
	if msg.err != nil {
		m.noticef("%v", msg.err)
		return
	}
	if refusal := m.imageRefusal(); refusal != "" {
		m.noticef("%s", refusal)
		return
	}
	size := decodedBytes(msg.data)
	if total := m.input.composer.imageBytes() + size; total > imageRequestLimit {
		m.noticef("images total %s; the limit is 10 MiB per request", overLimitSize(total, imageRequestLimit))
		return
	}
	ch := chip{
		image: "data:" + msg.mime + ";base64," + msg.data,
		size:  fmt.Sprintf("%dx%d", msg.width, msg.height),
		bytes: size,
	}
	m.input.composer.attach(msg.text, msg.at, ch)
	m.input.composer.settleVerbatim()
}
