package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestSelectedRemoteRemainsVisibleWhenThreadStartFails(t *testing.T) {
	t.Parallel()
	m, err := newMachineModel(machineViewCatalog{}, Options{InitialMachine: "proof"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.active.model.screen.width, m.active.model.screen.height = 100, 30
	m.active.model = playTerminal(m.active.model)
	link := Link{Endpoint: "proof", Generation: 1}
	m.Update(MachinePhase{Link: link, Phase: "connected", Initialized: rpc.InitializeResult{UserAgent: "dalgona/test"}})
	m.Update(machineMsg{link: link, body: resultMsg{op: "new", err: &rpc.RPCError{Code: -32600, Message: "agent: no model is configured; pick one with /model"}}})
	m.active.model = settleFrames(m.active.model)
	assertShown(t, m.active.model, "no model is configured")
	m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	assertContains(t, stripANSI(m.View().Content), "@proof [connected]", "› x")
}

type machineViewCatalog struct {
	Machines
	MachineOnboarding
}

func (machineViewCatalog) Endpoints() []Machine {
	return []Machine{
		{ID: "local", Label: "local", Kind: "local", Phase: "idle"},
		{ID: "proof", Label: "Proof machine", Kind: "SSH daemon", Phase: "idle"},
	}
}

func (machineViewCatalog) Attach(string) (func(), error) { return nil, nil }

func TestEscapeCancelsSetupWithoutConnectingLateSavedMachine(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		set := &lateSetupCatalog{entered: make(chan context.Context), finish: make(chan struct{})}
		release := sync.OnceFunc(func() { close(set.finish) })
		defer release()
		m, err := newMachineModel(set, Options{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		m.active.model.screen.width, m.active.model.screen.height = 104, 30
		m.active.model.input.composer.SetValue("local draft stays")
		m.openMachineForm("pair")
		m.panel.form.values = [len(pairingFields)]string{
			"paired", "https://loopback.invalid", strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("a", 43), "test device",
		}
		m.panel.form.step = len(pairingFields)
		start := m.machineFormKey(tea.KeyPressMsg{Code: tea.KeyEnter})
		if start == nil {
			t.Fatal("consent did not start pairing")
		}
		result := make(chan tea.Msg, 1)
		go func() { result <- start() }()
		ctx := <-set.entered
		m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatalf("Escape did not cancel the in-flight setup: %v", ctx.Err())
		}
		assertContains(t, strings.Join(m.active.model.panelLines(), "\n"), "Canceling setup")
		release()
		_, follow := m.Update(<-result)
		commandMsgs(follow)
		assertSavedWithoutSelecting(t, m, set)
	})
}

func assertSavedWithoutSelecting(t *testing.T, m *machineModel, set *lateSetupCatalog) {
	t.Helper()
	if m.active.model.conn.link.Endpoint != "local" || m.active.model.input.composer.Value() != "local draft stays" {
		t.Fatal("late setup completion changed machine focus or edited the current draft")
	}
	if len(set.actions) != 0 {
		t.Fatalf("canceled setup performed lifecycle actions: %v", set.actions)
	}
	panel := strings.Join(m.active.model.panelLines(), "\n")
	assertContains(t, panel, "local · connected · selected", "paired · idle", "machine was saved")
}

type lateSetupCatalog struct {
	Machines
	MachineOnboarding
	entered   chan context.Context
	finish    chan struct{}
	published bool
	actions   []string
}

func (s *lateSetupCatalog) Endpoints() []Machine {
	endpoints := []Machine{{ID: "local", Label: "local", Kind: "local", Phase: "connected"}}
	if s.published {
		endpoints = append(endpoints, Machine{ID: "paired", Label: "paired", Kind: "paired device", Phase: "idle"})
	}
	return endpoints
}

func (s *lateSetupCatalog) PairDevice(ctx context.Context, _ string, _ rpc.PairingCard, _, _ string) error {
	s.published = true
	s.entered <- ctx
	<-s.finish
	return nil
}

func (s *lateSetupCatalog) Connect(id string) error {
	s.actions = append(s.actions, "connect "+id)
	return errors.New("unexpected connection during the cancellation scenario")
}

func (s *lateSetupCatalog) Disconnect(id string) error {
	s.actions = append(s.actions, "disconnect "+id)
	return errors.New("unexpected disconnection during the cancellation scenario")
}

type labeledCatalog struct {
	Machines
	MachineOnboarding
	actions []string
	pairErr func(code string) error
}

func (*labeledCatalog) Endpoints() []Machine {
	return []Machine{
		{ID: "/home/u/.dalgona", Label: "local", Kind: "local", Phase: "connected"},
		{ID: "proof", Label: "proof", Kind: "SSH daemon", Phase: "idle"},
	}
}

func (*labeledCatalog) Attach(string) (func(), error) { return nil, nil }

func (s *labeledCatalog) Connect(id string) error {
	s.actions = append(s.actions, "connect "+id)
	return nil
}

func (s *labeledCatalog) Disconnect(id string) error {
	s.actions = append(s.actions, "disconnect "+id)
	return nil
}

func (s *labeledCatalog) PairDevice(_ context.Context, _ string, _ rpc.PairingCard, code, _ string) error {
	return s.pairErr(code)
}

func labeledModel(t *testing.T, set *labeledCatalog, initial string) *machineModel {
	t.Helper()
	m, err := newMachineModel(set, Options{InitialMachine: initial}, nil)
	if err != nil {
		t.Fatal(err)
	}
	m.active.model.screen.width, m.active.model.screen.height = 104, 30
	return m
}

func slashMachines(t *testing.T, m *machineModel, argument string) {
	t.Helper()
	command := m.active.model.executeSlash("machines", argument)
	if command == nil {
		t.Fatalf("/machines %s produced no action", argument)
	}
	_, follow := m.Update(command())
	for _, msg := range commandMsgs(follow) {
		if result, ok := msg.(machineActionResult); ok {
			m.Update(result)
		}
	}
}

func TestMachinesSlashFormAcceptsTheDisplayLabel(t *testing.T) {
	t.Parallel()
	set := new(labeledCatalog)
	m := labeledModel(t, set, "proof")
	slashMachines(t, m, "connect local")
	slashMachines(t, m, "disconnect local")
	slashMachines(t, m, "connect")
	slashMachines(t, m, "select local")
	want := []string{"connect /home/u/.dalgona", "disconnect /home/u/.dalgona", "connect proof"}
	if !slices.Equal(set.actions, want) {
		t.Fatalf("lifecycle actions = %q, want %q", set.actions, want)
	}
	if got := m.active.model.conn.link.Endpoint; got != "/home/u/.dalgona" {
		t.Fatalf("selected endpoint = %q, want the local machine that the label local names", got)
	}
	if notice := m.active.model.notice; strings.Contains(notice, "not configured") {
		t.Fatalf("notice = %q, want the label accepted", notice)
	}
}

func TestMachinesSlashFormRefusesAnUnknownName(t *testing.T) {
	t.Parallel()
	set := new(labeledCatalog)
	m := labeledModel(t, set, "proof")
	slashMachines(t, m, "connect elsewhere")
	if len(set.actions) != 0 {
		t.Fatalf("lifecycle actions = %q, want none for an unknown name", set.actions)
	}
	assertContains(t, m.active.model.notice, `Machine "elsewhere" is not configured`)
}

func TestPairingFailureNeverShowsTheCode(t *testing.T) {
	t.Parallel()
	const code = "one-use-pairing-code-0123456789"
	set := &labeledCatalog{pairErr: func(got string) error {
		return errors.New("pair https://loopback.invalid?code=" + got + ": the server refused " + got)
	}}
	m := labeledModel(t, set, "proof")
	m.openMachineForm("pair")
	m.panel.form.values = [len(pairingFields)]string{"paired", "https://loopback.invalid", strings.Repeat("1", 64), strings.Repeat("2", 64), code, "test device"}
	m.panel.form.step = len(pairingFields)
	form := m.panel.form
	start := m.machineFormKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if start == nil {
		t.Fatal("consent did not start pairing")
	}
	if form.values != [len(pairingFields)]string{} {
		t.Fatalf("form values after submit = %q, want every field cleared", form.values)
	}
	m.Update(start())
	shown := []string{strings.Join(m.active.model.panelLines(), "\n"), m.active.model.notice, stripANSI(m.View().Content)}
	for _, entry := range m.active.model.out.entries {
		shown = append(shown, entry.text)
	}
	for _, text := range shown {
		if strings.Contains(text, code) {
			t.Fatalf("the pairing code is shown after a failed pairing:\n%s", text)
		}
	}
	flatPanel := strings.Join(strings.Fields(stripANSI(shown[0])), " ")
	assertContains(t, flatPanel, "Could not add machine: pair https://loopback.invalid?code=[redacted]: the server refused [redacted]")
	for _, line := range m.active.model.panelLines() {
		if cells := m.active.model.screen.cells(line); cells > panelRowCells {
			t.Fatalf("machine panel row exceeds %d cells (%d): %q", panelRowCells, cells, stripANSI(line))
		}
	}
}

func TestNarrowMachineFormEscapeGoesBackAndOnlyWorkingCanStop(t *testing.T) {
	t.Parallel()
	m := labeledModel(t, new(labeledCatalog), "proof")
	screen := &m.active.model.screen
	screen.width, screen.height = 40, 30
	m.openMachineForm("ssh")
	form := m.panel.form
	assertContains(t, strings.Join(m.panel.view(screen).actions, " "), "Esc back", "Enter continue")
	form.step = len(form.fields())
	assertContains(t, strings.Join(m.panel.view(screen).actions, " "), "Esc back", "Enter confirm")
	screen.height = 6
	actions := strings.Join(m.panel.view(screen).actions, " ")
	if strings.Contains(actions, "confirm") || m.machineKey(press(tea.KeyEnter, 0, "")) != nil {
		t.Fatal("invisible consent was offered or accepted")
	}
	assertContains(t, actions, "Esc back")
	m.panel.working = true
	assertContains(t, strings.Join(m.panel.view(screen).actions, " "), "Esc stop setup")
	m.panel.working = false
	m.machineKey(press(tea.KeyEscape, 0, ""))
	if m.panel == nil || m.panel.form != nil || m.panel.view(screen).title != "Machines" {
		t.Fatal("Esc did not return to Machines")
	}
}

func TestDalgonaMachineGoingOfflineNamesTheMachineAndTheCause(t *testing.T) {
	t.Parallel()
	m := labeledModel(t, new(labeledCatalog), "proof")
	m.Update(MachinePhase{Link: Link{Endpoint: "proof", Generation: 1}, Phase: "connected", Initialized: rpc.InitializeResult{UserAgent: "dalgona/test"}})
	m.active.model.input.composer.SetValue("draft stays")
	m.Update(MachinePhase{Link: Link{Endpoint: "proof", Generation: 1}, Phase: "offline", Err: errors.New("EOF")})
	view := m.active.model
	if view.thread.state != stateDisconnected || view.input.composer.Value() != "draft stays" {
		t.Fatalf("state = %q and draft = %q, want disconnected with the draft kept", view.thread.state, view.input.composer.Value())
	}
	assertContains(t, view.notice, "Machine proof offline", "EOF", "/machines to connect", "draft")
}

func filteredResumeMachines(t *testing.T) *machineModel {
	t.Helper()
	m := labeledModel(t, &labeledCatalog{}, "")
	var recent rpc.ThreadListResponse
	for i := range 3 {
		recent.Data = append(recent.Data, rpc.Thread{ID: fmt.Sprintf("recent-%d", i), Name: fmt.Sprintf("Deploy %d", i)})
	}
	m.Update(resultMsg{op: "threads", value: &recent})
	m.active.model.conn.lost = ""
	for _, r := range "deploy" {
		m.Update(press(r, 0, string(r)))
	}
	list := m.active.model.list
	if list == nil || m.active.model.input.field.value() != "deploy" || list.search == nil {
		t.Fatalf("setup: list %v, filter %q", list, m.active.model.input.field.value())
	}
	return m
}

func TestMachinesPanelClearsTheListFilterBelowIt(t *testing.T) {
	t.Parallel()
	m := filteredResumeMachines(t)
	list := m.active.model.list
	m.Update(press('g', tea.ModCtrl, ""))
	if m.panel == nil {
		t.Fatal("ctrl+g did not open the Machines panel")
	}
	if got := m.active.model.input.field.value(); got != "" {
		t.Fatalf("list filter %q survived the Machines panel opening above it", got)
	}
	if list.search != nil || m.active.model.resumeQuery() != "" {
		t.Fatalf("resume search still runs under the Machines panel: %+v", list.search)
	}
}

func TestSelectingAnIdleMachineConnectsAndDisconnectsNothing(t *testing.T) {
	t.Parallel()
	set := new(labeledCatalog)
	m := labeledModel(t, set, "/home/u/.dalgona")
	for _, key := range []tea.KeyPressMsg{press('g', tea.ModCtrl, ""), press(tea.KeyDown, 0, ""), press(tea.KeyEnter, 0, "")} {
		_, follow := m.Update(key)
		for _, msg := range commandMsgs(follow) {
			m.Update(msg)
		}
	}
	if got := m.active.model.conn.link.Endpoint; got != "proof" {
		t.Fatalf("selected endpoint = %q, want proof", got)
	}
	if len(set.actions) != 0 {
		t.Fatalf("selecting a machine performed lifecycle actions: %q", set.actions)
	}
}

func TestThreadStartSendsTheClientDirectoryOnlyWhereItMeansSomething(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		initial  string
		explicit bool
		machine  string
		want     string
	}{
		{"local machine", "proof", false, "local", "/work"},
		{"initial remote without -C", "proof", false, "proof", ""},
		{"initial remote with -C", "proof", true, "proof", "/work"},
		{"other remote with -C", "local", true, "proof", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, err := newMachineModel(machineViewCatalog{}, Options{InitialMachine: tc.initial, Cwd: "/work", ExplicitCwd: tc.explicit}, nil)
			if err != nil {
				t.Fatal(err)
			}
			machine, _ := m.machine(tc.machine)
			view := &m.session(machine).model
			caller := new(fakeCaller)
			view.conn.client = caller
			commandMsgs(view.newThread())
			if len(caller.calls) != 1 {
				t.Fatalf("calls = %+v, want one thread/start", caller.calls)
			}
			if params := caller.calls[0].params.(rpc.ThreadStartParams); params.Cwd != tc.want {
				t.Fatalf("thread/start cwd = %q, want %q", params.Cwd, tc.want)
			}
		})
	}
}
