//go:build gui

package transcript

import (
	"bytes"
	"cmp"
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"gioui.org/widget"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	viewerWindow = 8 << 20
	itemField    = "\x00field\x00"
)

var (
	errStillLoading = errors.New("the full text is still loading; try again when every section has loaded")
	errNoSave       = errors.New("saving files is unavailable in this window")
)

type viewField struct {
	id       document.Identity
	title    string
	meta     string
	thread   state.ThreadKey
	item     state.ItemKey
	ref      rpc.ContentReference
	live     liveTail
	hasRef   bool
	suffix   string
	convert  func(string) string
	pretty   bool
	format   document.Format
	total    uint64
	base     uint64
	next     uint64
	data     []byte
	err      error
	asked    uint64
	more     widget.Clickable
	retry    widget.Clickable
	restart  widget.Clickable
	pull     bool
	shown    uint64
	deferred bool
}

func (f *viewField) complete() bool { return f.err == nil && (!f.hasRef || f.next == f.total) }

func (f *viewField) text() string {
	data := f.data
	if !f.complete() {
		data = validPrefix(data)
	}
	text := strings.ToValidUTF8(string(data), "\uFFFD")
	if f.complete() {
		text += f.suffix
		if f.convert != nil {
			text = f.convert(text)
		}
	}
	return text
}

func (f *viewField) displayText(l *loader) (string, error) {
	text := f.text()
	if f.pretty && f.complete() {
		return prettyJSON(text, 0, l)
	}
	return text, nil
}

func (f *viewField) state() string {
	switch {
	case !f.hasRef && f.suffix == "":
		return "No content was recorded for this item."
	case f.hasRef && f.total == 0 && f.suffix == "":
		return "Empty output."
	case f.err != nil:
		return "Loading stopped at byte " + strconv.FormatUint(f.next, 10) + ": " + f.err.Error()
	case f.base > 0:
		return "Showing from byte " + strconv.FormatUint(f.base, 10) + " of " + strconv.FormatUint(f.total, 10) + "; earlier output was released from memory."
	case !f.complete():
		return "Showing " + byteSize(f.next) + " of " + byteSize(f.total) + "."
	}
	return ""
}

type fieldSpec struct {
	name    string
	label   string
	convert func(string) string
	pretty  bool
	format  document.Format
}

func (t *Transcript) viewFields(e Entry) []*viewField {
	title, meta := t.sectionTitle(e)
	var out []*viewField
	for _, spec := range spillSpecs(e, fieldSpecs(e)) {
		f := &viewField{
			id:     identity(e.Thread, e.Turn, e.Item.Key.Item+itemField+spec.name),
			title:  title + " · " + spec.label,
			meta:   meta,
			thread: e.Thread,
			item:   e.Item.Key,
			format: spec.format,
		}
		f.bindSource(e.Item, spec)
		if !f.hasRef && spec.name == "error" && e.Facts.errText != "" {
			f.suffix = e.Facts.errText
		}
		out = append(out, f)
	}
	return out
}

func (f *viewField) bindSource(item state.ItemView, spec fieldSpec) {
	if ref, ok := refNamed(item.Header, spec.name); ok {
		f.ref, f.hasRef = ref, true
		f.total, f.err = rpc.ParseDecimal(ref.Total)
	}
	if item.Field == spec.name && len(item.Tail) > 0 {
		live := captureTail(item)
		if live.size > math.MaxUint64-f.total {
			f.err = errMismatch
			return
		}
		f.live, f.total, f.hasRef = live, f.total+live.size, true
	}
	if f.hasRef && f.total <= inlineLimit {
		f.convert, f.pretty = spec.convert, spec.pretty
	}
}

func (f *viewField) recordedBytes() uint64 { return f.total - f.live.size }

func (t *Transcript) sectionTitle(e Entry) (string, string) {
	meta := strings.Join(nonEmpty([]string{stateWord(t.displayStatus(e)), exitWord(e), durationWord(e)}), " · ")
	if !toolKind(e.Kind) {
		meta = ""
	}
	switch e.Kind {
	case KindCommand:
		return "Command", meta
	case KindThinking:
		return "Thinking", meta
	case KindUser, KindAssistant, KindFileChange, KindTool, KindAdvisor, KindPlanItem, KindCompaction, KindOther:
	}
	return cmp.Or(headerTitle(&row{entry: e, synth: synthNone}), kindLabel(e.Item.Header.Type)), meta
}

func fieldSpecs(e Entry) []fieldSpec {
	switch e.Kind {
	case KindUser:
		return []fieldSpec{{name: "text", label: "Message", format: document.FormatNotice}}
	case KindAssistant:
		return []fieldSpec{{name: "text", label: "Message", format: document.FormatMarkdown}}
	case KindThinking:
		return []fieldSpec{{name: "content", label: "Thinking", format: document.FormatNotice}}
	case KindCommand, KindFileChange, KindTool, KindAdvisor:
		return toolSpecs(e)
	case KindPlanItem, KindCompaction, KindOther:
	}
	specs := make([]fieldSpec, 0, len(e.Item.Header.Contents))
	for _, ref := range e.Item.Header.Contents {
		specs = append(specs, fieldSpec{name: ref.Field, label: ref.Field, format: document.FormatNotice})
	}
	return specs
}

func toolSpecs(e Entry) []fieldSpec {
	code := document.FormatCode
	switch {
	case e.privateAsk():
		return nil
	case e.Kind == KindCommand:
		return []fieldSpec{{name: "command", label: "Command", format: code}, {name: "aggregatedOutput", label: "Output", format: code}}
	case e.Kind == KindFileChange:
		if e.status() == rpc.StatusDeclined {
			return []fieldSpec{{name: "arguments", label: "Proposed paths", format: code, pretty: true}, {name: "aggregatedOutput", label: "Reason", format: code}}
		}
		return []fieldSpec{{name: "changes", label: "Diffs", format: document.FormatPatch, convert: fullDiff}}
	}
	args := fieldSpec{name: "arguments", label: "Arguments", format: code, pretty: true}
	switch e.Item.Header.Type {
	case rpc.KindMCP:
		return []fieldSpec{args, {name: "result", label: "Result", format: code, convert: contentText}, {name: "error", label: "Error", format: code}}
	case rpc.KindDynamic:
		return []fieldSpec{args, {name: "contentItems", label: "Output", format: code, convert: itemsText}}
	}
	return []fieldSpec{args, {name: "output", label: "Output", format: code, convert: tailored}}
}

var outputFields = map[string]bool{"aggregatedOutput": true, "output": true, "result": true, "contentItems": true}

func spillSpecs(e Entry, specs []fieldSpec) []fieldSpec {
	if _, ok := refNamed(e.Item.Header, fieldSpill); !ok {
		return specs
	}
	for i, spec := range specs {
		if outputFields[spec.name] {
			specs[i] = fieldSpec{name: fieldSpill, label: spec.label, format: spec.format}
		}
	}
	return specs
}

func contentText(raw string) string {
	return tailored(partsText(fieldText{text: raw, ready: true}, "content").text)
}

func itemsText(raw string) string {
	return tailored(partsText(fieldText{text: raw, ready: true}, "").text)
}

func fullDiff(raw string) string {
	changes, err := parseChanges([]byte(raw))
	if err != nil {
		return raw
	}
	source, _ := presentChanges(changes, diffView{}).source()
	return source
}

func (r *reviewer) step(v *state.View, epoch uint64, submit func(state.Intent)) {
	tv, ok := v.Thread(r.thread)
	if !ok {
		return
	}
	for _, f := range r.fields {
		if !f.hasRef || f.complete() || f.err != nil {
			continue
		}
		if f.live.size > 0 && f.next >= f.recordedBytes() {
			r.stepLive(tv, f)
		} else {
			r.stepRecorded(tv, f, epoch, submit)
		}
	}
}

func (r *reviewer) stepRecorded(tv *state.ThreadView, f *viewField, epoch uint64, submit func(state.Intent)) {
	key := state.ContentKey{Item: f.item, ContentID: f.ref.ContentID, Offset: f.next}
	if page, ok := tv.Content(key); ok {
		f.receive(key, page, submit)
		return
	}
	if f.asked != 0 && epoch-f.asked < settleEpochs {
		return
	}
	f.asked = 0
	if f.wanted(r) {
		f.asked, f.pull = epoch, false
		submit(state.ReadContent{Thread: f.thread, Item: key.Item, ContentID: key.ContentID, Offset: key.Offset})
	}
}

func (r *reviewer) stepLive(tv *state.ThreadView, f *viewField) {
	if !f.wanted(r) {
		return
	}
	f.pull = false
	data, err := f.live.page(tv, f.item, f.next-f.recordedBytes(), inlineLimit)
	if err != nil {
		f.err = err
		return
	}
	f.accept(state.ContentPage{Data: data, Next: f.next + uint64(len(data)), Total: f.total})
}

func (f *viewField) receive(key state.ContentKey, page state.ContentPage, submit func(state.Intent)) {
	if page.Loading {
		return
	}
	submit(state.ReleaseContentPage{Thread: f.thread, Key: key})
	switch {
	case page.Err == nil:
		if page.Total != f.recordedBytes() || page.Next > page.Total {
			f.err = errMismatch
			return
		}
		page.Total = f.total
		f.accept(page)
	case !f.pull:
		f.err = page.Err
	default:
		f.asked = 0
	}
}

func (f *viewField) wanted(r *reviewer) bool {
	if f.pull || f.next == f.base && !f.deferred {
		return true
	}
	for _, pl := range r.pane.placed {
		if pl.row.id == f.id && (f.deferred || f.shown == f.next && pl.last) {
			return true
		}
	}
	return false
}

func (f *viewField) accept(page state.ContentPage) {
	f.asked = 0
	if page.Next <= f.next || page.Next > f.total || page.Total != f.total {
		f.err = errMismatch
		return
	}
	f.deferred = false
	if f.next == f.base && f.base != 0 {
		for len(page.Data) > 0 && !utf8.RuneStart(page.Data[0]) {
			page.Data = page.Data[1:]
			f.base++
		}
	}
	f.data = append(f.data, page.Data...)
	f.next = page.Next
	f.trimWindow()
}

func (f *viewField) trimWindow() {
	if len(f.data) <= viewerWindow {
		return
	}
	drop := len(f.data) - viewerWindow/2
	if f.data[drop-1] != '\n' {
		if next := bytes.IndexByte(f.data[drop:], '\n') + 1; next < len(f.data)-drop {
			drop += next
		}
	}
	for drop < len(f.data) && !utf8.RuneStart(f.data[drop]) {
		drop++
	}
	f.data = bytes.Clone(f.data[drop:])
	f.base = f.next - uint64(len(f.data))
}

func (f *viewField) reset() {
	f.base, f.next, f.data, f.err, f.asked = 0, 0, nil, nil, 0
	f.deferred = false
}

func (m *matchSpot) fitsWindow(base, size uint64) bool {
	if m.offset < base {
		return false
	}
	start := m.offset - base
	return start <= size && uint64(max(m.length, 0)) <= size-start
}

func (f *viewField) seekMatch(m *matchSpot) bool {
	if !f.hasRef || f.convert != nil || f.pretty {
		return false
	}
	if m.offset < f.base {
		start := m.offset - m.offset%uint64(document.PageBytes)
		f.data, f.base, f.next, f.err, f.asked = nil, start, start, nil, 0
		f.pull = true
		return true
	}
	if f.complete() || m.fitsWindow(f.base, f.next-f.base) {
		return false
	}
	if f.asked == 0 && f.err == nil {
		f.pull = true
	}
	return true
}

func (f *viewField) viewSelection(doc *document.Document, m *matchSpot) (document.Selection, bool) {
	if !m.fitsWindow(f.base, uint64(len(doc.Source()))) {
		return document.Selection{}, false
	}
	start := int(m.offset - f.base) //nolint:gosec // offset is bounded by the length of a Go string
	from, err1 := doc.Position(start, document.After)
	to, err2 := doc.Position(start+m.length, document.Before)
	return document.Caret(from).Extend(to), err1 == nil && err2 == nil
}
