//go:build gui

package panel

import (
	"fmt"
	"strings"

	"gioui.org/layout"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

type bugPanel struct {
	thread      state.ThreadKey
	endpoint    client.EndpointID
	openLink    func(string) error
	note        field
	call        pending
	hasResult   bool
	submitted   bool
	result      rpc.BugBundleResult
	errText     string
	statusMsg   string
	consent     bool
	consentChk  Check
	bundleBtn   Button
	submitBtn   Button
	copyPathBtn Button
	issueBtn    Button
	failuresBtn Button
}

func (b *bugPanel) open(r shell.Route) {
	openLink := b.openLink
	*b = bugPanel{
		thread:   r.Thread,
		openLink: openLink,
		note:     newField("Short problem note (optional)", linePolicy),
	}
}

func (b *bugPanel) release(out *[]state.Intent) {
	b.call.release(out)
}

func (b *bugPanel) textInputFocused(gtx layout.Context) bool {
	return b.note.editor != nil && gtx.Focused(b.note.editor.Tag())
}

func (b *bugPanel) runBundle(s *scene, submit bool) {
	b.errText, b.statusMsg = "", ""
	b.endpoint = defaultEndpoint(s.env, b.thread.Endpoint)
	b.submitted = submit
	b.call.startCall(s, func(id state.CallID) state.Call {
		return state.BugBundleCall(id, b.endpoint, rpc.BugBundleParams{
			ThreadID: b.thread.Thread,
			Submit:   submit,
			Note:     strings.TrimSpace(b.note.text()),
		})
	})
}

func (b *bugPanel) settle(s *scene) {
	v, done := b.call.settle(s)
	if !done {
		return
	}
	res, err := decodeCall[rpc.BugBundleResult](v)
	if err != nil {
		b.errText = err.Error()
		s.announce(platform.AnnounceFailure, b.errText)
		return
	}
	b.hasResult, b.result = true, res
	if b.submitted {
		b.statusMsg = "Diagnostic bundle submitted with consent."
	} else {
		b.statusMsg = "Masked diagnostic bundle created locally."
	}
	s.announce(platform.AnnounceCompletion, b.statusMsg)
}

func (b *bugPanel) handleClicks(gtx layout.Context, s *scene) {
	b.note.update(gtx, s.frame)
	if b.consentChk.Clicked(gtx) {
		b.consent = !b.consent
	}
	if b.bundleBtn.Clicked(gtx) && !b.call.running() {
		b.runBundle(s, false)
	}
	if b.submitBtn.Clicked(gtx) && b.consent && !b.call.running() {
		b.runBundle(s, true)
	}
	b.handleResultActions(gtx, s)
}

func (b *bugPanel) handleResultActions(gtx layout.Context, s *scene) {
	if b.copyPathBtn.Clicked(gtx) && b.result.BundlePath != "" {
		if err := platform.WriteText(gtx.Source, b.result.BundlePath); err != nil {
			b.errText = err.Error()
		} else {
			b.statusMsg = "Copied bundle path to clipboard."
		}
	}
	if b.issueBtn.Clicked(gtx) && b.result.IssueURL != "" {
		b.openIssueURL(gtx)
	}
	if b.failuresBtn.Clicked(gtx) && s.env.Open != nil {
		s.env.Open(shell.Route{Panel: "failures", Thread: b.thread})
	}
}

func (b *bugPanel) openIssueURL(gtx layout.Context) {
	if b.openLink != nil {
		if err := b.openLink(b.result.IssueURL); err != nil {
			b.errText = err.Error()
		} else {
			b.statusMsg = "Opened issue draft in browser."
		}
		return
	}
	if err := platform.WriteText(gtx.Source, b.result.IssueURL); err != nil {
		b.errText = err.Error()
	} else {
		b.statusMsg = "Copied issue URL to clipboard."
	}
}

func (b *bugPanel) layout(gtx layout.Context, s *scene) layout.Dimensions {
	b.endpoint = defaultEndpoint(s.env, b.thread.Endpoint)
	b.settle(s)
	b.handleClicks(gtx, s)
	content := b.body(s)
	n, row := rows(content)
	b.bundleBtn.Busy, b.submitBtn.Busy = "", ""
	if b.call.running() {
		if b.submitted {
			b.submitBtn.Busy = "Submitting"
		} else {
			b.bundleBtn.Busy = "Creating"
		}
	}
	b.submitBtn.Disabled = !b.consent
	actions := []layout.Widget{
		func(gtx layout.Context) layout.Dimensions {
			return b.bundleBtn.Layout(gtx, s.frame, s.env, "Create masked bundle", Point)
		},
		func(gtx layout.Context) layout.Dimensions {
			return b.submitBtn.Layout(gtx, s.frame, s.env, "Submit with consent", Secondary)
		},
		func(gtx layout.Context) layout.Dimensions {
			return b.failuresBtn.Layout(gtx, s.frame, s.env, "Inspect failures", Quiet)
		},
	}
	return s.show(gtx, Content{
		Title:   titles["bug"],
		Context: presetContext(s, b.thread, b.endpoint),
		Rows:    n,
		Row:     row,
		Actions: actions,
		Wide:    true,
	})
}

func (b *bugPanel) body(s *scene) []layout.Widget {
	out := []layout.Widget{
		s.legend("Tier 1 · Local secret-masked bundle"),
		s.note("Creates a local diagnostic bundle with secrets masked and a pre-filled issue URL without sending data."),
		func(gtx layout.Context) layout.Dimensions { return b.note.layout(gtx, s) },
		s.legend("Tier 2 · Consented submission"),
		func(gtx layout.Context) layout.Dimensions {
			return b.consentChk.Layout(gtx, s.frame, s.env, Option{
				Label:       "I consent to sending the masked diagnostic bundle",
				Description: "Required before Submit with consent is enabled.",
				Selected:    b.consent,
			})
		},
	}
	if b.errText != "" {
		out = append(out, s.alert(b.errText))
	}
	if b.statusMsg != "" {
		out = append(out, s.note(b.statusMsg))
	}
	if b.hasResult {
		out = append(out, b.resultWidgets(s)...)
	}
	return out
}

func (b *bugPanel) resultWidgets(s *scene) []layout.Widget {
	out := []layout.Widget{
		s.legend(fmt.Sprintf("Bundle ready · %d secrets masked", b.result.RedactedCount)),
		s.code(b.result.BundlePath),
	}
	var rowBtns []layout.Widget
	if b.result.BundlePath != "" {
		rowBtns = append(rowBtns, func(gtx layout.Context) layout.Dimensions {
			return b.copyPathBtn.Layout(gtx, s.frame, s.env, "Copy bundle path", Secondary)
		})
	}
	if b.result.IssueURL != "" {
		out = append(out, s.code(b.result.IssueURL))
		rowBtns = append(rowBtns, func(gtx layout.Context) layout.Dimensions {
			return b.issueBtn.Layout(gtx, s.frame, s.env, "Open issue draft", Secondary)
		})
	}
	if len(rowBtns) > 0 {
		out = append(out, func(gtx layout.Context) layout.Dimensions { return flow(gtx, rowBtns) })
	}
	return out
}
