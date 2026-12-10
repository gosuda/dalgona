//go:build gui

package composer

import (
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

type externalEditResult struct {
	target platform.PasteTarget
	saved  textinput.Draft
	text   string
	err    error
}

type externalEditor struct {
	active  bool
	results chan externalEditResult
}

func (e *externalEditor) start(d *Dock) {
	if e.active {
		return
	}
	if d.host.EditExternal == nil {
		d.notice.fail(platform.ErrNoExternalEditor.Error())
		return
	}
	saved := d.editor.Draft()
	target := d.pasteTarget()
	edit := d.host.EditExternal
	wake := d.host.wake
	ctx := d.attach.ctx
	e.active = true
	go func() {
		updated, err := edit(ctx, saved.Text)
		res := externalEditResult{target: target, saved: saved, text: updated, err: err}
		select {
		case e.results <- res:
			wake()
		case <-ctx.Done():
		}
	}()
}

func (e *externalEditor) drain(d *Dock, env frame) {
	for {
		select {
		case res := <-e.results:
			e.apply(d, env, res)
		default:
			return
		}
	}
}

func (e *externalEditor) apply(d *Dock, env frame, res externalEditResult) {
	e.active = false
	if res.err != nil {
		_ = d.setEditor(res.saved)
		d.notice.fail(res.err.Error())
		return
	}
	if err := res.target.Check(d.pasteTarget()); err != nil {
		d.notice.fail(err.Error())
		return
	}
	end := len(res.text)
	if d.setEditor(textinput.Draft{Text: res.text, Selection: textinput.Range{Start: end, End: end}}) != nil {
		_ = d.setEditor(res.saved)
		return
	}
	d.recall.reset()
	d.palette.reopen()
	d.notice.clear()
	d.push(env)
}
