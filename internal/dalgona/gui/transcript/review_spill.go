//go:build gui

package transcript

import (
	"bytes"
	"context"
	"io"
	"math"
	"strings"

	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func (t *Transcript) copySpilledSelection(gtx layout.Context, p *pane) bool {
	span, ok := spillSelection(p)
	if !ok {
		return false
	}
	tv, ok := t.env.View.Thread(p.key)
	if !ok {
		t.notice = "Copy failed: " + errThreadClosed.Error()
		return true
	}
	if t.review == nil {
		t.review = t.newReviewer()
	}
	r := t.review
	if r.spill != nil {
		return true
	}
	l, err := span.capture(t, p)
	if err != nil {
		t.notice = "Copy failed: " + err.Error()
		return true
	}
	r.spill, r.link = p, tv.Link
	t.pendingCopy = &pendingCopy{pane: p, all: coversAll(p, p.sel.Selection)}
	t.notice = "Loading the full selection for copy."
	r.stageCopy(l, func(ctx context.Context, pager document.Pager, out io.Writer) error {
		return l.writeSelection(ctx, r, pager, out)
	})
	gtx.Execute(op.InvalidateCmd{})
	return true
}

type spillSpan struct {
	from, to    document.Position
	first, last int
	all         bool
}

func spillSelection(p *pane) (spillSpan, bool) {
	sel := p.sel.Selection
	a, aOK := p.scope.Index(sel.Anchor.Document)
	b, bOK := p.scope.Index(sel.Focus.Document)
	if !aOK || !bOK {
		return spillSpan{}, false
	}
	if a > b || (a == b && sel.Anchor.Offset > sel.Focus.Offset) {
		a, b, sel.Anchor, sel.Focus = b, a, sel.Focus, sel.Anchor
	}
	for i := a; i <= b; i++ {
		if selectedNeedsStaging(p.rows[p.scope.Ref(i).Header.Identity]) {
			return spillSpan{from: sel.Anchor, to: sel.Focus, first: a, last: b, all: coversAll(p, sel)}, true
		}
	}
	return spillSpan{}, false
}

func selectedNeedsStaging(r *row) bool {
	return r != nil && (r.sheet.projectionErr != nil || rowSpill(r) != nil)
}

func rowSpill(r *row) *body {
	if r != nil {
		for _, b := range r.sheet.sources {
			if b.ref.Field == fieldSpill {
				return b
			}
		}
	}
	return nil
}

func (s spillSpan) capture(t *Transcript, p *pane) (*logical, error) {
	l := &logical{
		scope:  document.NewScope(string(p.key.Endpoint), p.key.Thread),
		fields: make(map[document.Identity]logicalField, s.last-s.first+1),
	}
	refs := make([]document.Ref, 0, s.last-s.first+1)
	remaining := document.MaxCopyBytes
	for i := s.first; i <= s.last; i++ {
		selected, err := s.row(t, p, i)
		if err != nil {
			return nil, err
		}
		length := len(selected.inline) + selected.bytes
		if i != s.first {
			remaining -= len("\n\n")
		}
		if length > remaining {
			return nil, platform.ErrTransferTooLarge
		}
		remaining -= length
		selected.inline = strings.Clone(selected.inline)
		id := p.scope.Ref(i).Header.Identity
		l.fields[id] = selected
		refs = append(refs, document.Ref{
			Header:   document.Header{Identity: id, Format: document.FormatCode},
			Revision: 1,
			Length:   length,
		})
	}
	if err := l.scope.Prepend(refs...); err != nil {
		return nil, err
	}
	if err := l.holdInline(t.loader); err != nil {
		l.releaseInline()
		return nil, err
	}
	return l, nil
}

func (s spillSpan) row(t *Transcript, p *pane, i int) (logicalField, error) {
	r := p.rows[p.scope.Ref(i).Header.Identity]
	if r == nil {
		return logicalField{}, errRecordedSourceChanged
	}
	span := s.bounds(p.scope, i)
	if r.sourceEvicted {
		return t.captureOrdinaryRow(p, r, span)
	}
	if r.sheet.projectionErr != nil {
		return logicalField{}, r.sheet.projectionErr
	}
	if b := rowSpill(r); b != nil && r.doc != nil {
		args := p.expanded[r.id] && r.sheet.args
		if !args || !r.sheet.wait {
			return r.spillField(b, span, args)
		}
	}
	return t.captureOrdinaryRow(p, r, span)
}

type spillBounds struct {
	from, to                 document.Position
	partialStart, partialEnd bool
}

func (s spillSpan) bounds(scope *document.Scope, i int) spillBounds {
	b := spillBounds{
		from: scope.Edge(i, false), to: scope.Edge(i, true),
		partialStart: !s.all && i == s.first, partialEnd: !s.all && i == s.last,
	}
	if b.partialStart {
		b.from = s.from
	}
	if b.partialEnd {
		b.to = s.to
	}
	return b
}

func (r *row) spillField(b *body, span spillBounds, args bool) (logicalField, error) {
	if b.total > uint64(math.MaxInt) {
		return logicalField{}, platform.ErrTransferTooLarge
	}
	f := logicalField{thread: b.key.thread, item: b.key.item, ref: b.ref, bytes: int(b.total)}
	if span.partialStart || span.partialEnd || args {
		window, err := r.spillWindow(b, args)
		if err != nil {
			return logicalField{}, err
		}
		if err := window.clip(&f, r.doc.Source(), span); err != nil {
			return logicalField{}, err
		}
	}
	if f.bytes > document.MaxCopyBytes-len(f.inline) {
		return logicalField{}, platform.ErrTransferTooLarge
	}
	return f, nil
}

type spillWindow struct {
	raw                   []byte
	base, leading, prefix int
	kind                  Kind
}

func (w spillWindow) clip(f *logicalField, shown string, span spillBounds) error {
	from, to := span.from.Offset, span.to.Offset
	if from < 0 || to < from || to > len(shown) {
		return textinput.InvalidOffset
	}
	start, end := 0, f.bytes
	if span.partialStart && from >= w.prefix {
		start = w.offset(from)
	}
	if span.partialEnd {
		end = start
		if to > w.prefix {
			end = max(start, w.offset(to))
		}
	}
	f.start, f.bytes = start, end-start
	f.inline = shown[min(from, w.prefix):min(to, w.prefix)]
	return nil
}

func (r *row) spillWindow(b *body, args bool) (spillWindow, error) {
	if !b.complete() {
		return spillWindow{}, errStillLoading
	}
	w := spillWindow{raw: b.data, base: int(b.start), kind: r.entry.Kind} //nolint:gosec // spillField validates total, which bounds start.
	if w.base > 0 {
		cut := bytes.IndexByte(w.raw, '\n') + 1
		w.base += cut
		w.raw = w.raw[cut:]
	}
	shown := r.doc.Source()
	if r.pres.Mode == ModeTail && !b.full {
		w.leading = w.tailLength() - len(shown)
	} else if args {
		w.prefix = len(shown) - w.projectedLength()
	}
	if w.leading < 0 || w.prefix < 0 || !w.matches(shown[w.prefix:]) {
		return spillWindow{}, errMismatch
	}
	return w, nil
}

func (w spillWindow) tailLength() int {
	n := w.projectedLength()
	if n > 0 && w.raw[w.rawOffset(n-1)] == '\n' {
		return n - 1
	}
	return n
}

func (w spillWindow) lines(yield func(int, []byte) bool) {
	n := 0
	for line := range bytes.Lines(w.raw) {
		if (w.kind != KindTool || !anchorLine.Match(bytes.TrimSuffix(line, []byte("\n")))) && !yield(n, line) {
			return
		}
		n += len(line)
	}
}

func (w spillWindow) projectedLength() int {
	size, end := 0, 0
	for at, line := range w.lines {
		size += len(line)
		end = at + len(line)
	}
	if end > 0 && end < len(w.raw) && w.raw[len(w.raw)-1] != '\n' {
		size--
	}
	return size
}

func (w spillWindow) matches(shown string) bool {
	skip := w.leading
	for _, line := range w.lines {
		if skip >= len(line) {
			skip -= len(line)
			continue
		}
		line = line[skip:min(len(line), skip+len(shown))]
		if !bytes.HasPrefix([]byte(shown), line) {
			return false
		}
		shown = shown[len(line):]
		if shown == "" {
			return true
		}
		skip = 0
	}
	return shown == ""
}

func (w spillWindow) offset(at int) int {
	return w.base + w.rawOffset(w.leading+at-w.prefix)
}

func (w spillWindow) rawOffset(at int) int {
	end := 0
	for raw, line := range w.lines {
		if at < len(line) {
			return raw + at
		}
		at -= len(line)
		end = raw + len(line)
	}
	return end
}

func (r *reviewer) settleSpill(gtx layout.Context, env shell.Env, tv *state.ThreadView) {
	if r.spill == nil {
		return
	}
	if tv == nil || r.spill.key != env.Thread || tv.Link != r.link {
		r.cancelJobs()
		r.spill, r.t.pendingCopy = nil, nil
		r.t.notice = "Copy stopped because the thread changed. Reopen the original thread to copy its text."
		return
	}
	if !env.Modal {
		r.flushCopy(gtx)
	}
}
