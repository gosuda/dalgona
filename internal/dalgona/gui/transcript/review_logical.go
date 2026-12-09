//go:build gui

package transcript

import (
	"cmp"
	"context"
	"errors"
	"io"
	"math"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type logical struct {
	scope   *document.Scope
	fields  map[document.Identity]logicalField
	release []func()
}

type logicalField struct {
	thread     state.ThreadKey
	item       state.ItemKey
	ref        rpc.ContentReference
	live       liveTail
	inline     string
	suffix     string
	bytes      int
	start      int
	recorded   uint64
	projection *selectionProjection
}

type reviewRead uint8

const (
	reviewDisplay reviewRead = iota
	reviewTransfer
)

func (r *reviewer) logical(mode reviewRead) (*logical, error) {
	l := &logical{scope: document.NewScope(string(r.thread.Endpoint), r.thread.Thread), fields: map[document.Identity]logicalField{}}
	refs := make([]document.Ref, 0, len(r.fields))
	for _, f := range r.fields {
		lf, ref, err := f.logicalRef(mode, r.t.loader)
		if err != nil {
			return nil, err
		}
		l.fields[f.id] = lf
		refs = append(refs, ref)
	}
	if err := l.scope.Prepend(refs...); err != nil {
		return nil, err
	}
	if err := l.holdInline(r.t.loader); err != nil {
		l.releaseInline()
		return nil, err
	}
	return l, nil
}

func (l *logical) holdInline(loader *loader) error {
	for _, field := range l.fields {
		text := cmp.Or(field.inline, field.suffix)
		if text == "" {
			continue
		}
		drop, ok := loader.holdText(text)
		if !ok {
			return errSourceBudget
		}
		l.release = append(l.release, drop)
	}
	return nil
}

func (l *logical) releaseInline() {
	for _, drop := range l.release {
		drop()
	}
}

func (f *viewField) logicalRef(mode reviewRead, l *loader) (logicalField, document.Ref, error) {
	switch {
	case !f.hasRef:
		return f.inlineSuffixRef()
	case mode == reviewDisplay && (f.convert != nil || f.pretty):
		return f.displayInlineRef(l)
	default:
		return f.recordedSourceRef(mode)
	}
}

func (f *viewField) inlineSuffixRef() (logicalField, document.Ref, error) {
	lf := logicalField{thread: f.thread, item: f.item}
	ref := document.Ref{Header: document.Header{Identity: f.id, Format: document.FormatCode}, Revision: 1}
	lf.inline, ref.Length = f.suffix, len(f.suffix)
	return lf, ref, nil
}

func (f *viewField) displayInlineRef(l *loader) (logicalField, document.Ref, error) {
	lf := logicalField{thread: f.thread, item: f.item}
	ref := document.Ref{Header: document.Header{Identity: f.id, Format: document.FormatCode}, Revision: 1}
	if !f.complete() {
		return lf, ref, errStillLoading
	}
	text, err := f.displayText(l)
	if err != nil {
		return lf, ref, err
	}
	lf.inline = text
	ref.Length = len(lf.inline)
	return lf, ref, nil
}

func (f *viewField) recordedSourceRef(mode reviewRead) (logicalField, document.Ref, error) {
	lf := logicalField{thread: f.thread, item: f.item}
	ref := document.Ref{Header: document.Header{Identity: f.id, Format: document.FormatCode}, Revision: 1}
	if f.total > uint64(math.MaxInt-len(f.suffix)) { //nolint:gosec // len is nonnegative and no greater than MaxInt.
		return lf, ref, errors.New("the full text is too large for this platform")
	}
	lf.ref, lf.live, lf.suffix, lf.recorded = f.ref, f.live, f.suffix, f.recordedBytes()
	lf.bytes = int(f.total) //nolint:gosec // the source and suffix fit in int.
	ref.Length = lf.bytes + len(lf.suffix)
	if mode == reviewTransfer && f.format == document.FormatPatch {
		ref.Header.Format = document.FormatPatch
	}
	return lf, ref, nil
}

type logicalPager struct {
	r *reviewer
	l *logical
}

func (p logicalPager) Page(ctx context.Context, ref document.Ref, offset, limit int) (string, error) {
	lf, ok := p.l.fields[ref.Header.Identity]
	if !ok {
		return "", document.ErrUnknown
	}
	if offset < 0 || offset > ref.Length || limit < 0 {
		return "", textinput.InvalidOffset
	}
	return p.r.readLogical(ctx, lf, offset, min(limit, ref.Length-offset))
}

func (r *reviewer) readLogical(ctx context.Context, lf logicalField, offset, limit int) (string, error) {
	if offset < len(lf.inline) {
		return lf.inline[offset:min(offset+limit, len(lf.inline))], nil
	}
	offset -= len(lf.inline)
	if offset >= lf.bytes {
		at := offset - lf.bytes
		return lf.suffix[at:min(at+limit, len(lf.suffix))], nil
	}
	res := r.bridge.fetch(ctx, lf.request(offset, min(limit, lf.bytes-offset)))
	return res.data, res.err
}

func (f logicalField) request(offset, limit int) pageRequest {
	req := pageRequest{thread: f.thread, item: f.item, ref: f.ref, offset: uint64(f.start + offset), limit: uint64(limit)} //nolint:gosec // Page and capture validate all offsets.
	if f.live.size > 0 && req.offset >= f.recorded {
		req.live, req.offset = f.live, req.offset-f.recorded
		req.limit = min(req.limit, inlineLimit)
	}
	return req
}

func (l *logical) write(ctx context.Context, pager document.Pager, out io.Writer) error {
	if l.scope.Len() == 0 {
		return document.ErrNoPosition
	}
	w := &reviewOutput{out: out, tail: '\n'}
	for i := range l.scope.Len() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if i > 0 {
			if err := w.separate(); err != nil {
				return err
			}
		}
		if err := l.writeField(ctx, i, pager, w); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (l *logical) writeSelection(ctx context.Context, r *reviewer, pager document.Pager, out io.Writer) error {
	for i := range l.scope.Len() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if i > 0 {
			if _, err := io.WriteString(out, "\n\n"); err != nil {
				return err
			}
		}
		if err := l.writeSelectionRow(ctx, r, pager, out, i); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (l *logical) writeSelectionRow(ctx context.Context, r *reviewer, pager document.Pager, out io.Writer, i int) error {
	if projection := l.fields[l.scope.Ref(i).Header.Identity].projection; projection != nil {
		return projection.write(ctx, r, out)
	}
	return l.writeField(ctx, i, pager, out)
}

func (l *logical) writeField(ctx context.Context, i int, pager document.Pager, out io.Writer) error {
	ref := l.scope.Ref(i)
	if ref.Header.Format == document.FormatPatch {
		source := reviewSourceReader{size: ref.Length, page: func(offset, limit int) (string, error) {
			return pager.Page(ctx, ref, offset, limit)
		}}
		return streamReviewPatch(ctx, &source, out)
	}
	sel := document.Selection{Anchor: l.scope.Edge(i, false), Focus: l.scope.Edge(i, true)}
	return l.scope.WriteMarkdown(ctx, sel, pager, out)
}

type reviewOutput struct {
	out  io.Writer
	tail byte
}

func (w *reviewOutput) separate() error {
	separator := "\n\n"
	if w.tail == '\n' {
		separator = "\n"
	}
	_, err := w.WriteString(separator)
	return err
}

func (w *reviewOutput) Write(p []byte) (int, error) {
	n, err := w.out.Write(p)
	if n != 0 {
		w.tail = p[n-1]
	}
	return n, err
}

func (w *reviewOutput) WriteString(s string) (int, error) {
	n, err := io.WriteString(w.out, s)
	if n != 0 {
		w.tail = s[n-1]
	}
	return n, err
}

type reviewSourceReader struct {
	size, offset int
	page         func(offset, limit int) (string, error)
	buf          string
}

func (r *reviewSourceReader) Read(p []byte) (int, error) {
	if r.buf == "" {
		if r.offset == r.size {
			return 0, io.EOF
		}
		limit := min(document.PageBytes, r.size-r.offset)
		page, err := r.page(r.offset, limit)
		if err != nil {
			return 0, err
		}
		if len(page) == 0 || len(page) > limit {
			return 0, errNoProgress
		}
		r.buf, r.offset = page, r.offset+len(page)
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}
