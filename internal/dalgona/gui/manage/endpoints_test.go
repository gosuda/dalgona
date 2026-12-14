//go:build gui

package manage

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

const boxEndpoint client.EndpointID = "boxy"

func endpointsRig(t *testing.T, service string) *rig {
	r := newRig(t)
	r.daemon.mu.Lock()
	r.daemon.statuses = append(r.daemon.statuses, client.EndpointStatus{ID: boxEndpoint, Label: "boxy", Kind: client.EndpointBox})
	r.daemon.mu.Unlock()
	r.life.specs[string(boxEndpoint)] = client.RemoteSpec{Kind: client.RemoteBox, Service: service, BoxID: "box-1"}
	watchPoint(t)
	r.connect(localEndpoint, remoteEndpoint)
	r.panels.Endpoints.Opened(shell.Route{Panel: "remote"})
	r.frame(r.panels.Endpoints)
	return r
}

func TestEndpointsShowEachPhaseAndActOnlyOnTheirTarget(t *testing.T) {
	r := endpointsRig(t, "e2b")
	p := r.panels.Endpoints
	r.mustShow("Connected · Local daemon · " + string(localEndpoint))
	r.mustShow("Connected · Remote daemon · builder")
	r.mustShow("Idle · Daemon in a box · boxy")
	r.click(p, "Connect boxy")
	if want := state.Intent(state.Connect{Endpoint: boxEndpoint}); !slices.Equal(r.submitted, []state.Intent{want}) {
		t.Fatalf("Connect submitted %v, want only %v", r.submitted, want)
	}
	r.click(p, "Disconnect builder")
	r.settle(p, &p.work)
	if !slices.Equal(r.life.disc, []client.EndpointID{remoteEndpoint}) {
		t.Fatalf("Disconnect reached %v, want only builder", r.life.disc)
	}
	r.await(func(v *state.View) bool { return bind(v, remoteEndpoint).phase == client.PhaseOffline })
	r.frame(p)
	r.mustShow("Offline · Remote daemon · builder")
	r.mustShow("Connected · Local daemon · " + string(localEndpoint))
}

func TestEndpointsAddRemoteKeepsFieldsUntilTheLifecycleAccepts(t *testing.T) {
	r := endpointsRig(t, "e2b")
	p := r.panels.Endpoints
	refusal := errors.New("remotes.edge.url must use https or wss")
	r.life.saveFn = func(name string, spec client.RemoteSpec) error {
		if spec.URL != "wss://edge.example" {
			return refusal
		}
		return nil
	}
	r.click(p, "Add remote")
	r.typeInto(p, "Remote name", "edge")
	r.click(p, "Remote daemon (url and token file) instead of a daemon in a box")
	r.typeInto(p, "Daemon URL (https or wss)", "ftp://edge.example")
	r.typeInto(p, "Token file path", "/home/test/edge.token")
	r.click(p, "Save remote")
	r.settle(p, &p.work)
	r.mustShow("Not saved: " + refusal.Error())
	if p.form.url.text() != "ftp://edge.example" || !p.form.open {
		t.Fatal("a refused save must keep the form and its fields")
	}
	r.typeInto(p, "Daemon URL (https or wss)", "wss://edge.example")
	r.click(p, "Save remote")
	r.settle(p, &p.work)
	spec := r.life.specs["edge"]
	if spec.Kind != client.RemoteDaemon || spec.URL != "wss://edge.example" || spec.TokenFile != "/home/test/edge.token" || spec.Service != "" {
		t.Fatalf("saved spec %+v", spec)
	}
	r.mustShow("Idle · Remote daemon · edge")
	r.mustShow("Saved remote edge.")
}

func TestCloudUpLeavesCredentialsUncopiedAndOffersLogin(t *testing.T) {
	r := endpointsRig(t, "e2b")
	p := r.panels.Endpoints
	r.chosen = "/work/seed"
	r.click(p, "Cloud up boxy")
	if !r.button("Start box").Desc.Disabled {
		t.Fatal("Cloud up must wait for a chosen workspace")
	}
	r.click(p, "Choose folder")
	r.settle(p, &p.work)
	r.mustShow("Folder: /work/seed")
	r.click(p, "Start box")
	r.settle(p, &p.work)
	if len(r.life.ups) != 1 {
		t.Fatalf("CloudUp ran %d times", len(r.life.ups))
	}
	up := r.life.ups[0]
	if up.Endpoint != boxEndpoint || up.Workspace != "/work/seed" || up.CopyAuth || up.OperationID == "" {
		t.Fatalf("CloudUp request %+v; want boxy, the chosen folder, no copied credentials, an operation id", up)
	}
	r.mustShow("Box box-9 on e2b is ready for boxy.")
	r.click(p, "Sign in on boxy")
	want := shell.Route{Panel: "login", Thread: state.ThreadKey{Endpoint: boxEndpoint}}
	if !slices.Contains(r.opened, want) {
		t.Fatalf("login route %v, want %v", r.opened, want)
	}
}

func TestEndpointsPointOneActionWithTheFormAndACloudConfirmationOpen(t *testing.T) {
	r := endpointsRig(t, "e2b")
	p := r.panels.Endpoints
	r.chosen = "/work/seed"
	r.click(p, "Add remote")
	for _, kind := range []struct{ open, confirm string }{{"Cloud up boxy", "Start box"}, {"Cloud pull boxy", "Pull into folder"}} {
		r.click(p, kind.open)
		r.click(p, "Choose folder")
		r.settle(p, &p.work)
		if r.button(kind.confirm).Desc.Disabled || r.button("Save remote").Desc.Disabled {
			t.Fatalf("%s and Save remote must both be enabled", kind.confirm)
		}
		r.click(p, "Back")
	}
}

func TestCloudUpShowsProgressAndCancelsOnlyOnRequest(t *testing.T) {
	r := endpointsRig(t, "e2b")
	p := r.panels.Endpoints
	r.life.upGate = make(chan struct{})
	r.chosen = "/work/seed"
	r.click(p, "Cloud up boxy")
	r.click(p, "Choose folder")
	r.settle(p, &p.work)
	r.click(p, "Start box")
	for range 1000 {
		r.frame(p)
		if r.shows("Cloud up: connecting (0 of 2)") {
			break
		}
		sleepBriefly()
	}
	r.mustShow("Cloud up: connecting (0 of 2)")
	r.click(p, "Stop Cloud up")
	r.settle(p, &p.work)
	r.mustShow("Cloud up stopped on request.")
}

func TestBoxRemovalNamesServiceAndBoxThenSendsTheConfirmedBox(t *testing.T) {
	r := endpointsRig(t, "e2b")
	p := r.panels.Endpoints
	r.click(p, "Remove box of boxy")
	r.mustShow("Remove box box-1 on e2b for boxy?")
	r.mustShow("destroys the remote daemon's journal and every thread stored in that box")
	r.click(p, "Remove box box-1")
	r.settle(p, &p.work)
	if len(r.life.downs) != 1 || r.life.downs[0].Box != "box-1" || r.life.downs[0].Endpoint != boxEndpoint {
		t.Fatalf("CloudDown requests %+v; want box-1 on boxy", r.life.downs)
	}
	r.mustShow("The box was removed")
}

func TestCloudflareBoxesRefuseCloudOperations(t *testing.T) {
	r := endpointsRig(t, "cloudflare")
	p := r.panels.Endpoints
	r.click(p, "Cloud up boxy")
	r.mustShow(cloudflareRefusal)
	if _, ok := r.find("Start box"); ok {
		t.Fatal("a cloudflare box must not offer Cloud up")
	}
}

var runningDaemon = client.Info{Build: "build-old", PID: 4242, Version: "1.2.3", StartedAt: time.Unix(1_799_000_000, 0)}

const (
	restartLocal   = "Restart local"
	confirmRestart = "Interrupt turns and restart local"
	restartWarning = "Restart the daemon at /home/test/.dalgona? It runs build build-old as process 4242. Running turns on local stop and recover when the daemon starts again. Every window and client of this daemon reconnects."
)

func TestRestartIsOfferedOnlyForTheLocalDaemonAndWaitsForConfirmation(t *testing.T) {
	r := endpointsRig(t, "e2b")
	p := r.panels.Endpoints
	r.life.identity = runningDaemon
	for _, absent := range []string{"Restart builder", "Restart boxy", confirmRestart} {
		r.mustHide(absent)
	}
	r.click(p, restartLocal)
	r.settle(p, &p.work)
	r.mustShow(restartWarning)
	if !slices.Equal(r.life.probes, []client.EndpointID{localEndpoint}) || len(r.life.restarts) != 0 {
		t.Fatalf("before confirmation the lifecycle saw probes %v and restarts %v", r.life.probes, r.life.restarts)
	}
	r.click(p, "Keep the daemon running")
	r.settle(p, &p.work)
	r.mustHide(restartWarning)
	if len(r.life.restarts) != 0 || len(r.submitted) != 0 {
		t.Fatalf("declining restarted %v or submitted %v", r.life.restarts, r.submitted)
	}
}

func TestConfirmedRestartReplacesTheShownIdentityThenReconnects(t *testing.T) {
	r := endpointsRig(t, "e2b")
	p := r.panels.Endpoints
	r.life.identity = runningDaemon
	r.click(p, restartLocal)
	r.settle(p, &p.work)
	r.life.mu.Lock()
	r.life.identity = client.Info{Build: "build-other", PID: 7}
	r.life.mu.Unlock()
	r.click(p, confirmRestart)
	r.settle(p, &p.work)
	r.frame(p)
	if want := []restartCall{{endpoint: localEndpoint, running: runningDaemon}}; !slices.Equal(r.life.restarts, want) {
		t.Fatalf("restart calls %+v, want the identity the user confirmed: %+v", r.life.restarts, want)
	}
	if want := state.Intent(state.Connect{Endpoint: localEndpoint}); !slices.Equal(r.submitted, []state.Intent{want}) {
		t.Fatalf("after the restart the panel submitted %v, want only %v", r.submitted, want)
	}
	r.mustShow("The daemon at /home/test/.dalgona restarted. local reconnects now.")
	r.mustHide(restartWarning)
}

func TestRefusedRestartStaysVisibleAndDoesNotReconnect(t *testing.T) {
	r := endpointsRig(t, "e2b")
	p := r.panels.Endpoints
	r.life.identity = runningDaemon
	r.life.restartErr = &client.ReplacedError{Seen: runningDaemon, Running: client.Info{Build: "build-new", PID: 4300}}
	r.click(p, restartLocal)
	r.settle(p, &p.work)
	r.click(p, confirmRestart)
	r.settle(p, &p.work)
	r.frame(p)
	r.mustShow("Restart failed: daemon changed before restart: saw pid 4242 build build-old, now pid 4300 build build-new; reconnect and retry")
	r.mustHide("restarted.")
	if len(r.submitted) != 0 {
		t.Fatalf("a refused restart submitted %v", r.submitted)
	}
}

func TestRestartOfAnAbsentDaemonSaysThatItStartsOne(t *testing.T) {
	r := endpointsRig(t, "e2b")
	p := r.panels.Endpoints
	r.click(p, restartLocal)
	r.settle(p, &p.work)
	r.mustShow("No daemon answers at /home/test/.dalgona. Restart starts the selected backend there.")
	r.mustHide("Running turns")
}
