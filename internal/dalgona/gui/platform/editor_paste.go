//go:build gui

package platform

import (
	"context"

	"gioui.org/io/clipboard"
	"gioui.org/io/event"
	"gioui.org/io/input"
	"gioui.org/io/transfer"

	"github.com/gosuda/dalgona/internal/dalgona/gui/editinput"
)

type pasteTransaction struct {
	waiting        bool
	transferTarget editinput.Target
	nativeTarget   editinput.Target
	result         <-chan editinput.Paste
	cancel         context.CancelFunc
}

func (e *EditorInput) RequestPaste(src input.Source, tag event.Tag, target editinput.Target) {
	var reader ClipboardReader
	if e.Clipboard != nil {
		reader = e.Clipboard()
	}
	if reader == nil {
		e.paste.transferTarget, e.paste.waiting = target, true
		src.Execute(clipboard.ReadCmd{Tag: tag})
		return
	}
	if e.paste.cancel != nil {
		e.paste.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan editinput.Paste, 1)
	e.paste.nativeTarget, e.paste.result, e.paste.cancel = target, result, cancel
	go readNativeClipboard(ctx, reader, e.Wake, result)
}

func readNativeClipboard(ctx context.Context, reader ClipboardReader, wake func(), result chan<- editinput.Paste) {
	content, err := reader.ReadClipboard(ctx, PasteOrdinary)
	var paste editinput.Paste
	switch {
	case err != nil:
		paste.Err = err
	case len(content.Image) > 0 || len(content.Files) > 0:
		paste.Err = ErrUnsupportedPaste
	default:
		paste.Text = content.Text
	}
	result <- paste
	if wake != nil {
		wake()
	}
}

func (e *EditorInput) PollPaste(target editinput.Target) (editinput.Paste, bool) {
	select {
	case paste := <-e.paste.result:
		e.paste.cancel()
		e.paste.result, e.paste.cancel = nil, nil
		return checkedPaste(e.paste.nativeTarget, target, paste), true
	default:
		return editinput.Paste{}, false
	}
}

func (e *EditorInput) transferred(ev transfer.DataEvent, target editinput.Target) editinput.Paste {
	e.paste.waiting = false
	text, err := ReadPaste(ev)
	return checkedPaste(e.paste.transferTarget, target, editinput.Paste{Text: text, Err: err})
}

func checkedPaste(bound, target editinput.Target, paste editinput.Paste) editinput.Paste {
	if paste.Err == nil && (target.Composing || bound != target) {
		return editinput.Paste{Err: ErrPasteStale}
	}
	return paste
}
