package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	typesafeSpec = "decisions:typesafe/jev-latest"
	naceSpec     = "decisions:nace/drex-latest"
	smolSpec     = "llm:smol"
)

type deciderCaller struct {
	humaneCaller
	list       rpc.DeciderListResponse
	setErr     error
	failMethod string
	checks     map[string]rpc.DeciderCheckResponse
}

func newDeciderCaller() *deciderCaller {
	return &deciderCaller{
		humaneCaller: humaneCaller{presets: rpc.PresetListResult{
			Active:  "Balanced",
			Presets: []rpc.PresetItem{{Name: "Balanced", Default: "sonnet", Active: true, Builtin: true}},
		}},
		list: rpc.DeciderListResponse{
			Resolved: typesafeSpec,
			Candidates: []rpc.DeciderCandidate{
				{Spec: typesafeSpec, Label: "TypeSafe", Provider: "typesafe", Authenticated: true},
				{Spec: naceSpec, Label: "Nace", Provider: "nace"},
				{Spec: smolSpec, Label: "Smol model", Authenticated: true},
			},
		},
		checks: map[string]rpc.DeciderCheckResponse{},
	}
}

func (c *deciderCaller) Call(ctx context.Context, method string, params, result any) error {
	if method == c.failMethod {
		return errors.New("offline")
	}
	switch method {
	case rpc.MethodDeciderList:
		c.calls = append(c.calls, callRecord{method: method, params: params})
		*result.(*rpc.DeciderListResponse) = c.list
	case rpc.MethodDeciderSet:
		c.calls = append(c.calls, callRecord{method: method, params: params})
		if c.setErr != nil {
			return c.setErr
		}
		spec := params.(rpc.DeciderSetParams).Spec
		c.list.Selected = spec
		c.list.Resolved = spec
		*result.(*rpc.DeciderListResponse) = c.list
	case rpc.MethodDeciderCheck:
		c.calls = append(c.calls, callRecord{method: method, params: params})
		*result.(*rpc.DeciderCheckResponse) = c.checks[params.(rpc.DeciderCheckParams).Spec]
	default:
		return c.humaneCaller.Call(ctx, method, params, result)
	}
	return nil
}

func (c *deciderCaller) deciderCalls() []callRecord {
	var out []callRecord
	for _, call := range c.calls {
		if strings.HasPrefix(call.method, "dalgona/decider/") {
			out = append(out, call)
		}
	}
	return out
}

func openDeciderPanel(t *testing.T, caller *deciderCaller) (model, int) {
	t.Helper()
	m := humaneModel(t, caller, "")
	m, cmd := submitSlash(t, m, "/preset")
	m, cmd = drive(t, m, cmd())
	loadingRows := len(m.dockLines())
	assertContains(t, dockText(m), "Decider", "Loading")
	if cmd == nil {
		t.Fatal("opening /preset did not read the decider list")
	}
	m, _ = drive(t, m, cmd())
	m, _ = drive(t, m, press(tea.KeyUp, 0, ""))
	return m, loadingRows
}

func pickDecider(t *testing.T, m model, downs int) (model, tea.Cmd) {
	t.Helper()
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if m.list == nil || m.list.kind != deciderKind {
		t.Fatalf("Enter on the Decider row did not open the decider picker: %#v", m.list)
	}
	m.list.cursor = 0
	for range downs {
		m, _ = drive(t, m, press(tea.KeyDown, 0, ""))
	}
	return drive(t, m, press(tea.KeyEnter, 0, ""))
}

func TestDeciderChoiceSavesThenChecksWithoutMovingRows(t *testing.T) {
	t.Parallel()
	caller := newDeciderCaller()
	caller.checks[smolSpec] = rpc.DeciderCheckResponse{OK: true, Model: smolSpec, ElapsedMs: 40}
	m, loadingRows := openDeciderPanel(t, caller)
	assertContains(t, dockText(m), "Automatic · TypeSafe · Not checked")

	m, cmd := pickDecider(t, m, 3)
	if m.list == nil || m.list.kind != presetKind {
		t.Fatalf("choosing a candidate did not return to the /preset panel: %#v", m.list)
	}
	if view := dockText(m); !strings.Contains(view, "Saving") || strings.Contains(view, "Smol model") {
		t.Fatalf("the Decider row does not read Saving while the set runs:\n%s", view)
	}
	m, cmd = drive(t, m, cmd())
	assertContains(t, dockText(m), "Smol model · Checking")
	m, _ = drive(t, m, cmd())
	assertContains(t, dockText(m), "Smol model · Ready")

	got := caller.deciderCalls()
	want := []callRecord{
		{method: rpc.MethodDeciderList, params: struct{}{}},
		{method: rpc.MethodDeciderSet, params: rpc.DeciderSetParams{Spec: smolSpec}},
		{method: rpc.MethodDeciderCheck, params: rpc.DeciderCheckParams{Spec: smolSpec}},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("decider calls = %#v, want %#v", got, want)
	}
	if rows := len(m.dockLines()); rows != loadingRows {
		t.Fatalf("panel height moved from %d to %d rows while the decider loaded and checked", loadingRows, rows)
	}
}

func TestDeciderUnauthenticatedCandidateOpensLoginInsteadOfSaving(t *testing.T) {
	t.Parallel()
	caller := newDeciderCaller()
	m, _ := openDeciderPanel(t, caller)
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	assertContains(t, dockText(m), "Nace", "Sign in with /login nace")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))

	m, cmd := pickDecider(t, m, 2)
	if m.login == nil || m.login.want != "nace" {
		t.Fatalf("choosing an unauthenticated candidate did not open /login nace: %#v", m.login)
	}
	if m.list != nil {
		t.Fatal("the /preset panel stayed open over the login flow")
	}
	runCommand(t, m, cmd, "login flow sent no command")
	m, _ = drive(t, m, newNotification(rpc.MethodAuthCompleted, []byte(`{"transactionId":"tx-1","target":{"kind":"provider","id":"nace"},"provider":"nace","state":"succeeded","success":true}`)))
	assertShown(t, m, "/preset")
	assertShown(t, m, "Decider")
	assertShown(t, m, "choose nace")
	for _, call := range caller.deciderCalls() {
		if call.method == rpc.MethodDeciderSet {
			t.Fatalf("an unauthenticated candidate was saved: %#v", call)
		}
	}
}

func TestDeciderReopeningPresetsCannotBypassPendingSave(t *testing.T) {
	t.Parallel()
	caller := newDeciderCaller()
	caller.list.Selected = typesafeSpec
	caller.checks[smolSpec] = rpc.DeciderCheckResponse{OK: true}
	m, _ := openDeciderPanel(t, caller)
	m, save := pickDecider(t, m, 3)
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m, open := submitSlash(t, m, "/preset")
	m, load := drive(t, m, open())
	assertContains(t, dockText(m), "Saving")
	m, _ = drive(t, m, load())
	m, _ = drive(t, m, press(tea.KeyUp, 0, ""))
	m, reset := drive(t, m, press(tea.KeyDelete, 0, ""))
	if reset != nil {
		t.Fatal("Delete replaced the outstanding save after reopening")
	}
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	assertContains(t, dockText(m), "Choose a preset", "Saving")
	m, check := drive(t, m, save())
	assertContains(t, dockText(m), "Smol model · Checking")
	m, _ = drive(t, m, check())
	assertContains(t, dockText(m), "Smol model · Ready")
}

func TestDeciderPendingSaveBlocksReentryAndReset(t *testing.T) {
	t.Parallel()
	caller := newDeciderCaller()
	caller.list.Selected = typesafeSpec
	m, _ := openDeciderPanel(t, caller)
	m, save := pickDecider(t, m, 3)
	m, reset := drive(t, m, press(tea.KeyDelete, 0, ""))
	if reset != nil {
		t.Error("Delete started a second write while saving")
	}
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	if m.list.kind != presetKind {
		t.Error("Enter reopened the picker while saving")
	}
	m, _ = drive(t, m, save())
	assertContains(t, dockText(m), "Smol model · Checking")
}

func TestDeciderFilteredEscapeKeepsDeleteOnDecider(t *testing.T) {
	t.Parallel()
	caller := newDeciderCaller()
	caller.list.Selected = typesafeSpec
	m, _ := openDeciderPanel(t, caller)
	for _, key := range "decider" {
		m, _ = drive(t, m, press(key, 0, string(key)))
	}
	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	assertContains(t, dockText(m), "Choose a decider")
	m, _ = drive(t, m, press(tea.KeyEscape, 0, ""))
	m, reset := drive(t, m, press(tea.KeyDelete, 0, ""))
	runCommand(t, m, reset, "Delete did not restore automatic")
	if caller.list.Selected != "" {
		t.Fatalf("Delete after filtered Escape left %q selected", caller.list.Selected)
	}
}

func TestDeciderFailedSetKeepsPreviousValue(t *testing.T) {
	t.Parallel()
	caller := newDeciderCaller()
	caller.setErr = errors.New("unknown decider vendor")
	m, _ := openDeciderPanel(t, caller)

	m, cmd := pickDecider(t, m, 3)
	m, next := drive(t, m, cmd())
	if next != nil {
		t.Fatal("a failed set still started a check")
	}
	view := dockText(m)
	assertContains(t, view, "Automatic · TypeSafe · Not checked", "Could not save the decider: unknown decider vendor")
	if strings.Contains(view, "Smol model · ") {
		t.Fatalf("a failed set replaced the shown value:\n%s", view)
	}
}

func TestDeciderSlowCheckKeepsInputAndOlderResultIsDropped(t *testing.T) {
	t.Parallel()
	caller := newDeciderCaller()
	caller.checks[smolSpec] = rpc.DeciderCheckResponse{Error: &rpc.DeciderCheckError{Kind: "timeout", Message: "older check timed out"}}
	caller.checks[typesafeSpec] = rpc.DeciderCheckResponse{OK: true, Model: typesafeSpec}
	m, _ := openDeciderPanel(t, caller)

	m, cmd := pickDecider(t, m, 3)
	m, slowCheck := drive(t, m, cmd())
	assertContains(t, dockText(m), "Smol model · Checking")

	m, cmd = pickDecider(t, m, 1)
	m, newCheck := drive(t, m, cmd())
	assertContains(t, dockText(m), "TypeSafe · Checking")

	m, _ = drive(t, m, slowCheck())
	view := dockText(m)
	if strings.Contains(view, "older check timed out") || strings.Contains(view, "Unavailable") {
		t.Fatalf("the check result of an older choice overwrote the newer one:\n%s", view)
	}
	assertContains(t, view, "TypeSafe · Checking")
	m, _ = drive(t, m, newCheck())
	assertContains(t, dockText(m), "TypeSafe · Ready")

	m, cmd = pickDecider(t, m, 3)
	m, failing := drive(t, m, cmd())
	m, _ = drive(t, m, failing())
	assertContains(t, dockText(m), "Smol model · Unavailable", "older check timed out")
	m, cmd = pickDecider(t, m, 1)
	m, _ = drive(t, m, cmd())
	if view := dockText(m); strings.Contains(view, "TypeSafe · Ready") || !strings.Contains(view, "TypeSafe · Checking") {
		t.Fatalf("Ready shows for a value that has not passed a check since it was saved again:\n%s", view)
	}
}

func TestDeciderTransportFailuresOfferRetry(t *testing.T) {
	for _, method := range []string{rpc.MethodDeciderList, rpc.MethodDeciderCheck} {
		caller := newDeciderCaller()
		caller.failMethod = method
		m, _ := openDeciderPanel(t, caller)
		if method == rpc.MethodDeciderCheck {
			m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
			var cmd tea.Cmd
			m, cmd = drive(t, m, press(tea.KeyEnter, 0, ""))
			m, _ = drive(t, m, cmd())
		}
		assertContains(t, dockText(m), "offline", "Retry in /preset")
	}
}

func TestDeciderEnterWithoutChangeChecksAgain(t *testing.T) {
	t.Parallel()
	caller := newDeciderCaller()
	caller.checks[""] = rpc.DeciderCheckResponse{Error: &rpc.DeciderCheckError{Kind: "signin", Message: "Sign in with /login typesafe or select decisions:openrouter/typesafe/jev-1.14"}}
	m, _ := openDeciderPanel(t, caller)

	m, _ = drive(t, m, press(tea.KeyEnter, 0, ""))
	m, cmd := drive(t, m, press(tea.KeyEnter, 0, ""))
	if m.list == nil || m.list.kind != presetKind {
		t.Fatalf("Enter on the current decider did not return to the /preset panel: %#v", m.list)
	}
	m, _ = drive(t, m, cmd())
	assertContains(t, dockText(m), "Automatic · TypeSafe · Sign in with /login typesafe", "decisions:openrouter/typesafe/jev-1.14")
	got := caller.deciderCalls()
	last := got[len(got)-1]
	if len(got) != 2 || last.method != rpc.MethodDeciderCheck || last.params != (rpc.DeciderCheckParams{}) {
		t.Fatalf("Enter with no change made calls %#v, want only a check of the resolved value", got)
	}
}
