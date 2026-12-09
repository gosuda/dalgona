//go:build gui

package panel

import (
	"strings"
	"time"

	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/textinput"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const (
	apiKeyLimit = 4096
	pastedLimit = 16384
	pollEvery   = time.Second
)

var (
	callbackModes = map[string]string{
		rpc.AuthFlowBrowserCallback: rpc.AuthCallbackLoopback,
		rpc.AuthFlowManualCode:      rpc.AuthCallbackManual,
		rpc.AuthFlowDeviceCode:      rpc.AuthCallbackDevice,
	}
	flowLabels = map[string]string{
		rpc.AuthFlowAPIKey:          "API key",
		rpc.AuthFlowBrowserCallback: "Sign in with the browser",
		rpc.AuthFlowManualCode:      "Sign in and paste the code",
		rpc.AuthFlowDeviceCode:      "Device code",
		rpc.AuthFlowCursorDeepLink:  "Cursor app",
	}
	keyPolicy   = textinput.Policy{Lines: textinput.SingleLine, Limit: textinput.Limit{Unit: textinput.Bytes, Max: apiKeyLimit}}
	pastePolicy = textinput.Policy{Lines: textinput.SingleLine, Limit: textinput.Limit{Unit: textinput.Bytes, Max: pastedLimit}}
)

func liveAuth(state string) bool {
	return state == rpc.AuthStateAwaitingInput || state == rpc.AuthStateWaiting || state == rpc.AuthStateExchanging
}

type authFlow struct {
	endpoint   client.EndpointID
	target     rpc.AuthTarget
	flow       string
	key        string
	start      pending
	submit     pending
	poll       pending
	id         string
	generation client.Generation
	status     rpc.AuthStatus
	began      bool
	ended      bool
	uncertain  bool
	fault      string
	nextPoll   time.Time
}

func (f *authFlow) begin(s *scene, endpoint client.EndpointID, target rpc.AuthTarget, flow string) {
	*f = authFlow{endpoint: endpoint, target: target, flow: flow, began: true}
	f.start.start(s, request{
		endpoint: endpoint, method: rpc.MethodAuthStart, operation: true,
		params: rpc.AuthStartParams{Target: target, Flow: flow, CallbackMode: callbackModes[flow]},
	})
}

func (f *authFlow) live() bool {
	return f.began && !f.ended
}

func (f *authFlow) update(gtx layout.Context, s *scene) {
	f.settleStart(s)
	f.settleSubmit(s)
	f.settlePoll(s)
	if !f.live() || f.id == "" || f.status.State == rpc.AuthStateAwaitingInput {
		return
	}
	if !f.poll.running() && !gtx.Now.Before(f.nextPoll) {
		f.poll.start(s, request{endpoint: f.endpoint, method: rpc.MethodAuthStatus, params: rpc.AuthTransactionParams{TransactionID: f.id}})
	}
	if f.nextPoll.IsZero() || !gtx.Now.Before(f.nextPoll) {
		f.nextPoll = gtx.Now.Add(pollEvery)
	}
	gtx.Execute(op.InvalidateCmd{At: f.nextPoll})
}

func (f *authFlow) settleStart(s *scene) {
	if f.start.unknown(s) {
		f.uncertain = true
	}
	v, done := f.start.settle(s)
	if !done {
		return
	}
	status, err := decodeCall[rpc.AuthStatus](v)
	if err != nil {
		f.ended, f.fault = true, err.Error()
		return
	}
	f.id, f.generation = status.TransactionID, v.Generation
	f.apply(status)
	if f.flow == rpc.AuthFlowAPIKey && status.State == rpc.AuthStateAwaitingInput && f.key != "" {
		f.send(s, rpc.AuthResponse{Kind: rpc.AuthResponseAPIKey, Value: f.key})
		f.key = ""
	}
}

func (f *authFlow) send(s *scene, response rpc.AuthResponse) {
	f.fault = ""
	f.submit.start(s, request{
		endpoint: f.endpoint, method: rpc.MethodAuthSubmit, operation: true,
		params: rpc.AuthSubmitParams{TransactionID: f.id, Response: response},
	})
}

func (f *authFlow) settleSubmit(s *scene) {
	if f.submit.unknown(s) {
		f.uncertain = true
	}
	v, done := f.submit.settle(s)
	if !done {
		return
	}
	status, err := decodeCall[rpc.AuthStatus](v)
	if err != nil {
		f.fault = err.Error()
		if data, coded := rpc.ErrorDataOf(err); coded && data.Kind == rpc.ErrorExpired {
			f.ended = true
		}
		return
	}
	f.apply(status)
}

func (f *authFlow) settlePoll(s *scene) {
	v, done := f.poll.settle(s)
	if !done || f.ended {
		return
	}
	if v.Endpoint != f.endpoint || v.Generation != f.generation {
		f.ended, f.fault = true, "The connection to the endpoint changed, so this sign-in ended. Start it again."
		return
	}
	status, err := decodeCall[rpc.AuthStatus](v)
	if err != nil {
		f.ended, f.fault = true, err.Error()
		return
	}
	if status.TransactionID == f.id {
		f.apply(status)
	}
}

func (f *authFlow) apply(status rpc.AuthStatus) {
	f.status = status
	if !liveAuth(status.State) {
		f.ended = true
	}
}

func (f *authFlow) succeeded() bool {
	return f.ended && f.status.State == rpc.AuthStateSucceeded
}

func (f *authFlow) abandon(out *[]state.Intent, orphans *[]orphan) {
	f.submit.release(out)
	f.poll.release(out)
	switch {
	case f.start.running():
		*orphans = append(*orphans, orphan{call: f.start, endpoint: f.endpoint, start: true})
		f.start = pending{}
	case f.live() && f.id != "":
		*orphans = append(*orphans, cancelTransaction(out, f.endpoint, f.id))
	}
	f.ended, f.key = true, ""
}

type orphan struct {
	call     pending
	endpoint client.EndpointID
	start    bool
}

func cancelTransaction(out *[]state.Intent, endpoint client.EndpointID, id string) orphan {
	call := pending{id: mint()}
	*out = append(*out, state.Call{ID: call.id, Endpoint: endpoint, Method: rpc.MethodAuthCancel, Params: rpc.AuthTransactionParams{TransactionID: id}})
	return orphan{call: call, endpoint: endpoint}
}

func settleOrphans(s *scene, orphans []orphan) []orphan {
	kept := orphans[:0]
	var follow []orphan
	for _, o := range orphans {
		if o.call.unknown(s) {
			kept = append(kept, o)
			continue
		}
		v, done := o.call.settle(s)
		if !done {
			kept = append(kept, o)
			continue
		}
		if status, err := decodeCall[rpc.AuthStatus](v); o.start && err == nil && liveAuth(status.State) {
			follow = append(follow, cancelTransaction(s.out, o.endpoint, status.TransactionID))
		}
	}
	return append(kept, follow...)
}

func expiry(at string) string {
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return ""
	}
	return "Expires at " + t.Local().Format("15:04") + "."
}

func pasteKind(value string) string {
	if strings.Contains(value, "://") {
		return rpc.AuthResponseRedirectURL
	}
	return rpc.AuthResponseAuthorizationCode
}
