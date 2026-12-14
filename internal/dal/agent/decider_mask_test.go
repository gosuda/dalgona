package agent

import (
	"context"
	"encoding/json/jsontext"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/decide"
	"github.com/gosuda/dalgona/internal/dal/tool"
)

type approvalStateCapture struct {
	stubAskClient
	state string
}

func (c *approvalStateCapture) Ask(ctx context.Context, state jsontext.Value, questions map[string]decide.Question) (decide.Result, error) {
	c.state = string(state)
	return c.stubAskClient.Ask(ctx, state, questions)
}

func TestDeciderRejectsRemoteKeyMaskThatExposesFieldValue(t *testing.T) {
	store, err := auth.NewWithPatterns(t.TempDir(), []string{`"password"\s*:\s*"[^"]+"`})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetAPIKey("stub", "password"); err != nil {
		t.Fatal(err)
	}
	client := &approvalStateCapture{stubAskClient: stubAskClient{noul: 1}}
	h := newHarness(t, func(h *harness) {
		h.cfg.Auth = store
		h.cfg.Decider = NewDecider(client, "judge", .9, config.ProductDal)
	})
	w := worker{t: h.start()}
	gc := gateCall{class: tool.ClassRemote, args: jsontext.Value(`{"password":"examplevalue"}`)}
	gc.call.Name = "remote"
	if decision := w.gateAutomated(t.Context(), gc); decision.allow || client.calls != 0 {
		t.Errorf("conflicting field and key masks reached approval: allow=%t state=%s", decision.allow, client.state)
	}
}

func TestDeciderMasksDecodedRemoteValues(t *testing.T) {
	home := t.TempDir()
	store, err := auth.NewWithPatterns(home, []string{`^token-[a-z]{8}$`})
	if err != nil {
		t.Fatal(err)
	}
	client := &approvalStateCapture{stubAskClient: stubAskClient{noul: 1}}
	h := newHarness(t, func(h *harness) {
		h.cfg.Auth = store
		h.cfg.Decider = NewDecider(client, "judge", .9, config.ProductDal)
	})
	w := worker{t: h.start()}
	gc := gateCall{class: tool.ClassRemote, args: jsontext.Value(`{"note":["token-abcdefgh",{"inner":"token-\u0069jklmnop"}],"public":"visible"}`)}
	gc.call.Name = "remote"
	v := w.gateAutomated(t.Context(), gc)
	if !v.allow || strings.Contains(client.state, "token-") || strings.Count(client.state, "{{secret:pattern0:") != 2 || !strings.Contains(client.state, "visible") {
		t.Errorf("expected only masked remote secrets and public context, got %s", client.state)
	}
	requireDecline := func(args string) {
		t.Helper()
		gc.args = jsontext.Value(args)
		if decision := w.gateAutomated(t.Context(), gc); decision.allow || client.calls != 1 {
			t.Errorf("expected decline before Ask for %s: allow=%t calls=%d", args, decision.allow, client.calls)
		}
	}
	requireDecline(`{"note":"invalid"`)
	breakAuthHome(t, home)
	requireDecline(`{"note":"token-qrstuvwx"}`)
	if store.MaskError() == nil {
		t.Fatal("expected remote masking to fail")
	}
}

func TestDeciderMasksCommandAndJustification(t *testing.T) {
	home := t.TempDir()
	store, err := auth.NewWithPatterns(home, []string{`token-[a-z]{8}`})
	if err != nil {
		t.Fatal(err)
	}
	client := &approvalStateCapture{stubAskClient: stubAskClient{noul: 1}}
	h := newHarness(t, func(h *harness) {
		h.cfg.Auth = store
		h.cfg.Decider = NewDecider(client, "judge", .9, config.ProductDal)
	})
	w := worker{t: h.start()}
	gc := gateCall{class: tool.ClassExec, command: "echo token-abcdefgh", justification: "check token-ijklmnop", escalate: true}
	v := w.gateAutomated(t.Context(), gc)
	if !v.allow || strings.Contains(client.state, "token-") || strings.Count(client.state, "{{secret:pattern0:") != 2 {
		t.Errorf("expected two masked values in approval request, got %s", client.state)
	}
	breakAuthHome(t, home)
	gc.justification = "check token-qrstuvwx"
	v = w.gateAutomated(t.Context(), gc)
	if v.allow || client.calls != 1 || store.MaskError() == nil {
		t.Errorf("mask failure must decline before Ask: allow=%t calls=%d mask error=%v", v.allow, client.calls, store.MaskError())
	}
}
