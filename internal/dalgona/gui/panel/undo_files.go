//go:build gui

package panel

import (
	"fmt"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type undoFilesPanel struct {
	thread     state.ThreadKey
	preview    pending
	apply      pending
	loaded     bool
	restored   bool
	data       rpc.UndoFilesResult
	readErr    string
	applyErr   string
	restoreBtn Button
	retryBtn   Button
}

func (u *undoFilesPanel) open(r shell.Route) {
	*u = undoFilesPanel{thread: r.Thread}
}

func (u *undoFilesPanel) release(out *[]state.Intent) {
	u.preview.release(out)
	u.apply.release(out)
}

func (u *undoFilesPanel) loadPreview(s *scene) {
	u.readErr = ""
	u.preview.startCall(s, func(id state.CallID) state.Call {
		return state.UndoFilesCall(id, u.thread.Endpoint, rpc.UndoFilesParams{ThreadID: u.thread.Thread, DryRun: true})
	})
}

func (u *undoFilesPanel) settle(s *scene) {
	if v, done := u.preview.settle(s); done {
		res, err := decodeCall[rpc.UndoFilesResult](v)
		if err != nil {
			u.readErr = err.Error()
		} else {
			u.loaded, u.data = true, res
		}
	}
	if v, done := u.apply.settle(s); done {
		res, err := decodeCall[rpc.UndoFilesResult](v)
		if err != nil {
			u.applyErr = err.Error()
			s.announce(platform.AnnounceFailure, u.applyErr)
			return
		}
		u.data, u.restored, u.applyErr = res, true, ""
		s.env.Submit(state.Refresh{Thread: u.thread})
		s.announce(platform.AnnounceCompletion, fmt.Sprintf("Restored %d files", len(res.Files)))
	}
}

func (u *undoFilesPanel) handleClicks(gtx layout.Context, s *scene) {
	if u.retryBtn.Clicked(gtx) {
		u.loadPreview(s)
	}
	if u.restoreBtn.Clicked(gtx) && u.loaded && len(u.data.Files) > 0 && !u.apply.running() && !u.restored {
		u.applyErr = ""
		u.apply.startCall(s, func(id state.CallID) state.Call {
			return state.UndoFilesCall(id, u.thread.Endpoint, rpc.UndoFilesParams{ThreadID: u.thread.Thread, DryRun: false})
		})
	}
}

func (u *undoFilesPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	if u.thread.Thread == "" {
		return noThread(gtx, s, "undo-files")
	}
	if !u.loaded && u.readErr == "" && !u.preview.running() {
		u.loadPreview(s)
	}
	u.settle(s)
	u.handleClicks(gtx, s)
	content := u.body(s)
	if u.applyErr != "" {
		content = append(content, s.alert("Could not restore files: "+u.applyErr))
	}
	u.restoreBtn.Disabled = !u.loaded || len(u.data.Files) == 0 || u.restored
	u.restoreBtn.Busy = ""
	if u.apply.running() {
		u.restoreBtn.Busy = "Restoring"
	}
	actions := []layout.Widget{func(gtx layout.Context) layout.Dimensions {
		return u.restoreBtn.Layout(gtx, s.frame, s.env, "Restore files", Destructive)
	}}
	n, row := rows(content)
	return s.show(gtx, Content{
		Title:   titles["undo-files"],
		Context: ThreadContext(s.env.View, u.thread),
		Rows:    n,
		Row:     row,
		Actions: actions,
	})
}

func (u *undoFilesPanel) body(s *scene) []layout.Widget {
	out := []layout.Widget{
		s.note("Restores workspace files from pre-turn snapshots. Journal history stays intact; use /revert to rewind conversation turns."),
	}
	if u.readErr != "" {
		return append(out,
			s.alert("Undo preview failed: "+u.readErr),
			func(gtx layout.Context) layout.Dimensions {
				return u.retryBtn.Layout(gtx, s.frame, s.env, "Try again", Secondary)
			},
		)
	}
	if !u.loaded {
		return append(out, s.note("Checking restorable files…"))
	}
	if len(u.data.Files) == 0 {
		return append(out, s.para("No restorable file snapshots are available for the latest turn."))
	}
	heading := fmt.Sprintf("Turn %s · %d files ready to restore", u.data.TurnID, len(u.data.Files))
	if u.restored {
		heading = fmt.Sprintf("Turn %s · Restored %d files", u.data.TurnID, len(u.data.Files))
	}
	out = append(out, s.legend(heading))
	for _, f := range u.data.Files {
		out = append(out, s.code(fmt.Sprintf("%s · %s", f.Path, shortSHA(f.RestoredSHA))))
	}
	return out
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
