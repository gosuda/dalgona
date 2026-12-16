//go:build gui

package transcript

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"gioui.org/io/clipboard"
	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func (r *reviewer) startCopy() {
	l, err := r.logical(reviewTransfer)
	if err != nil {
		r.setStatus("Copy all failed: " + err.Error())
		return
	}
	r.setStatus("Copying the full text")
	r.stageCopy(l, l.write)
}

func (r *reviewer) stageCopy(l *logical, write func(context.Context, document.Pager, io.Writer) error) {
	r.start("copy", func(ctx context.Context, gen uint64) {
		defer l.releaseInline()
		copy, err := stageReviewCopy(ctx, l, logicalPager{r: r, l: l}, write)
		if !r.commit(gen, func() { r.copied, r.copyErr = copy, err }) && copy != nil {
			_ = copy.Close()
		}
	})
}

type reviewCopy struct {
	file *os.File
	size int
	tail [utf8.UTFMax]byte
	used int
}

func stageReviewCopy(ctx context.Context, l *logical, pager document.Pager, write func(context.Context, document.Pager, io.Writer) error) (*reviewCopy, error) {
	if err := l.checkCopyExtent(); err != nil {
		return nil, err
	}
	file, err := os.CreateTemp("", "dalgona-clipboard-*")
	if err != nil {
		return nil, fmt.Errorf("stage clipboard data: %w", err)
	}
	c := &reviewCopy{file: file}
	err = write(ctx, pager, c)
	if err == nil && c.used != 0 {
		err = textinput.InvalidEncoding
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		_, err = file.Seek(0, io.SeekStart)
	}
	if err != nil {
		return nil, errors.Join(err, c.Close())
	}
	return c, nil
}

func (l *logical) checkCopyExtent() error {
	if l.scope.Len() == 0 {
		return document.ErrNoPosition
	}
	size := 0
	for i := range l.scope.Len() {
		ref := l.scope.Ref(i)
		if ref.Header.Format == document.FormatPatch {
			continue
		}
		if ref.Length > document.MaxCopyBytes-size {
			return platform.ErrTransferTooLarge
		}
		size += ref.Length
	}
	return nil
}

func (c *reviewCopy) Write(data []byte) (int, error) {
	return c.WriteString(string(data))
}

func (c *reviewCopy) WriteString(text string) (int, error) {
	if len(text) > document.MaxCopyBytes-c.size {
		return 0, platform.ErrTransferTooLarge
	}
	if strings.IndexByte(text, 0) >= 0 {
		return 0, textinput.DisallowedControl
	}
	if err := c.checkEncoding(text); err != nil {
		return 0, err
	}
	n, err := c.file.WriteString(text)
	c.size += n
	return n, err
}

func (c *reviewCopy) checkEncoding(text string) error {
	text, err := c.consumeTail(text)
	if err != nil {
		return err
	}
	if utf8.ValidString(text) {
		return nil
	}
	for start := len(text) - 1; start >= 0 && start > len(text)-utf8.UTFMax; start-- {
		if utf8.RuneStart(text[start]) && !utf8.FullRuneInString(text[start:]) && utf8.ValidString(text[:start]) {
			c.used = copy(c.tail[:], text[start:])
			return nil
		}
	}
	return textinput.InvalidEncoding
}

func (c *reviewCopy) consumeTail(text string) (string, error) {
	if c.used == 0 {
		return text, nil
	}
	for len(text) > 0 && !utf8.FullRune(c.tail[:c.used]) {
		c.tail[c.used] = text[0]
		c.used++
		text = text[1:]
	}
	if !utf8.FullRune(c.tail[:c.used]) {
		return "", nil
	}
	if _, width := utf8.DecodeRune(c.tail[:c.used]); width == 1 {
		return "", textinput.InvalidEncoding
	}
	c.used = 0
	return text, nil
}

func (c *reviewCopy) Read(data []byte) (int, error) { return c.file.Read(data) }

func (c *reviewCopy) Close() error {
	return errors.Join(c.file.Close(), os.Remove(c.file.Name()))
}

func (r *reviewer) flushCopy(gtx layout.Context) {
	if !gtx.Enabled() {
		return
	}
	r.mu.Lock()
	copy, err := r.copied, r.copyErr
	r.copied, r.copyErr = nil, nil
	r.mu.Unlock()
	if copy == nil && err == nil {
		return
	}
	if copy != nil {
		gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: copy})
	}
	if r.spill != nil {
		r.spill, r.t.pendingCopy = nil, nil
		r.t.notice = "Copied the selection."
		if err != nil {
			r.t.notice = "Copy failed: " + err.Error()
		}
		return
	}
	if err != nil {
		r.setStatus("Copy all failed: " + err.Error())
		return
	}
	r.setStatus("Copied the full text: " + byteSize(uint64(copy.size))) //nolint:gosec // size is a count of bytes successfully written.
}

func (r *reviewer) startExport() {
	save := r.t.deps.Save
	if save == nil {
		r.setStatus("Export failed: " + errNoSave.Error())
		return
	}
	l, err := r.logical(reviewTransfer)
	if err != nil {
		r.setStatus("Export failed: " + err.Error())
		return
	}
	r.setStatus("Choose where to save the full text")
	r.start("export", func(ctx context.Context, gen uint64) {
		defer l.releaseInline()
		choice, err := save(ctx, platform.DialogRequest{Kind: platform.DialogSaveFile, Title: "Export full text", SuggestedName: "full-text.txt"})
		if err != nil || choice.Cancelled || len(choice.Files) != 1 {
			r.commit(gen, func() { r.status = exportOutcome(err, choice) })
			return
		}
		err = document.SaveFile(ctx, choice.Files[0], func(w io.Writer) error {
			return l.write(ctx, logicalPager{r: r, l: l}, w)
		})
		if err != nil {
			r.commit(gen, func() { r.status = "Export failed; the destination was not replaced: " + err.Error() })
			return
		}
		r.commit(gen, func() { r.status = "Exported the full text to " + choice.Files[0] })
	})
}

func exportOutcome(err error, choice platform.DialogResult) string {
	switch {
	case err != nil:
		return "Export failed: " + err.Error()
	case choice.Cancelled:
		return "Export stopped."
	}
	return "Export failed: choose exactly one destination file."
}

func (r *reviewer) startFind() {
	query := r.find.Draft().Text
	if query == "" {
		r.setStatus("Type text to find.")
		return
	}
	l, err := r.logical(reviewDisplay)
	if err != nil {
		r.setStatus("Find failed: " + err.Error())
		return
	}
	fields := len(r.fields)
	r.start("find", func(ctx context.Context, gen uint64) {
		defer l.releaseInline()
		count, first, err := l.find(ctx, logicalPager{r: r, l: l}, query)
		if err != nil {
			r.commit(gen, func() { r.status = "Find stopped: " + err.Error() })
			return
		}
		scope := "in " + countLabel(fields, "section", "sections") + " of the full text"
		status := countLabel(count, "match", "matches") + " " + scope
		r.commit(gen, func() {
			r.status = status
			if first != nil {
				r.match = first
			}
		})
	})
}

func (r *reviewer) revealMatch(p *pane) {
	r.mu.Lock()
	m := r.match
	r.mu.Unlock()
	if m == nil || m.field >= len(r.fields) {
		return
	}
	f := r.fields[m.field]
	pending := f.pull
	if f.seekMatch(m) {
		if f.pull && !pending {
			r.wake()
		}
		return
	}
	if !p.scrollToMatch(f, m) {
		return
	}
	r.mu.Lock()
	if r.match == m {
		r.match = nil
	}
	r.mu.Unlock()
}

func (p *pane) scrollToMatch(f *viewField, m *matchSpot) bool {
	e, ok := p.scope.Index(f.id)
	if !ok {
		return false
	}
	doc, ok := p.scope.Loaded(e)
	if !ok {
		return false
	}
	selection, ok := f.viewSelection(doc, m)
	if !ok {
		return false
	}
	if row, ok := p.vp.Locate(p.scope, selection.Anchor); ok {
		p.scrolled = p.vp.RowTop(row) - p.vp.Offset()
	}
	return true
}

func (l *logical) find(ctx context.Context, pager document.Pager, query string) (int, *matchSpot, error) {
	count := 0
	var first *matchSpot
	for i := range l.scope.Len() {
		match, err := findField(ctx, pager, l.scope.Ref(i), query)
		if err != nil {
			return 0, nil, err
		}
		if first == nil && match.count > 0 {
			first = &matchSpot{field: i, offset: uint64(match.first), length: len(query)} //nolint:gosec // the match offset counts bytes from the start of the field
		}
		count += match.count
	}
	return count, first, nil
}

type fieldMatch struct {
	count int
	first int
}

func findField(ctx context.Context, pager document.Pager, ref document.Ref, query string) (fieldMatch, error) {
	var match fieldMatch
	pending := ""
	for offset := 0; offset < ref.Length; {
		page, err := pager.Page(ctx, ref, offset, document.PageBytes)
		if err != nil {
			return fieldMatch{}, err
		}
		if page == "" {
			return fieldMatch{}, errNoProgress
		}
		window := pending + page
		base := offset - len(pending)
		final := offset+len(page) >= ref.Length
		bound := len(window)
		if !final {
			bound = max(len(window)-(len(query)-1), 0)
		}
		pending = match.scanWindow(window, query, base, bound)
		offset += len(page)
		if ctx.Err() != nil {
			return fieldMatch{}, ctx.Err()
		}
	}
	return match, nil
}

func (m *fieldMatch) scanWindow(window, query string, base, bound int) string {
	pos := 0
	for pos < bound {
		at := strings.Index(window[pos:], query)
		if at < 0 || pos+at >= bound {
			break
		}
		if m.count == 0 {
			m.first = base + pos + at
		}
		m.count++
		pos += at + len(query)
	}
	return window[min(max(pos, bound), len(window)):]
}
