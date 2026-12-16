//go:build gui

package management

import (
	"context"
	"fmt"
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func endpointCases() []cases.Case {
	remote := panel{45, "remote", "Endpoints"}
	var out []cases.Case
	for _, phase := range []struct {
		phase client.Phase
		word  string
		live  bool
	}{
		{client.PhaseIdle, "Idle", false},
		{client.PhaseConnecting, "Connecting", true},
		{client.PhaseConnected, "Connected", true},
		{client.PhaseReconnecting, "Reconnecting", true},
		{client.PhaseOffline, "Offline", false},
		{client.PhaseIncompatible, "Incompatible", false},
		{client.PhaseFailed, "Failed", false},
	} {
		row := phase.word + " · Remote daemon · lab"
		out = append(out, remote.at(phase.phase.String(), "daemon", row, labDaemon, func(t *testing.T, r *guitest.Rig) {
			setLabPhase(t, r, phase.phase)
			must(t, r.Wait(row, "Connected · Local daemon · local"))
			if button(t, r, "Connect lab").Disabled != phase.live || button(t, r, "Disconnect lab").Disabled == phase.live || button(t, r, "Disconnect Local").Disabled {
				t.Fatalf("%s: wrong connection actions for lab or the independent local daemon", phase.word)
			}
		}))
	}
	return append(out,
		remote.at("disabled", "capacity", "32-endpoint limit is reached", fullInventory, func(t *testing.T, r *guitest.Rig) {
			if len(r.View.Endpoints()) != 32 || !button(t, r, "Add remote").Disabled {
				t.Fatal("a full inventory must preserve 32 endpoints and disable Add remote")
			}
		}),
		remote.at("dirty", "add-box", "Save writes [remotes.staging]", nil, func(t *testing.T, r *guitest.Rig) {
			must(t, r.Click("Add remote"))
			edit(t, r, "Remote name", "staging")
			edit(t, r, "Box service", "docker")
			if !button(t, r, "Add remote").Disabled || button(t, r, "Discard changes").Disabled {
				t.Fatal("dirty remote form must offer discard instead of a second new form")
			}
		}),
		remote.at("resolved", "edit-daemon", "Saved remote lab.", labDaemon, saveLabDaemon),
		remote.at("confirm", "remove-box", "Removal destroys the remote daemon's journal", buildBox, confirmBoxRemoval),
		remote.at("disabled", "choose-folder", "No folder chosen", buildBox, requireBoxFolder),
		remote.at("unavailable", "choose-folder", "this build has no native folder dialog", buildBox, missingPullFolder),
		remote.at("ready", "pull-destination", "Folder: /workspace/dalgona", chooseDestination, selectPullFolder),
		remote.at("cancelled", "back-from-pull", "Cloud pull build", buildBox, backFromPull),
		remote.at("unavailable", "restart", "Restart failed:", nil, failedRestart),
	)
}

func setLabPhase(t *testing.T, r *guitest.Rig, phase client.Phase) {
	if phase == client.PhaseConnected || phase == client.PhaseOffline {
		must(t, r.Click("Connect lab"))
		must(t, r.Until("lab connected and loaded", func() bool {
			return r.HasLabel("Connected · Remote daemon · lab") && r.View.Lane("lab").Loaded
		}))
		if phase == client.PhaseOffline {
			must(t, r.Click("Disconnect lab"))
		}
	} else {
		must(t, r.Fixture.Phase("lab", phase))
	}
}

func failedRestart(t *testing.T, r *guitest.Rig) {
	must(t, r.Click("Restart Local"))
	must(t, r.Wait("desktop-fixture as process 24", "Keep the daemon running"))
	must(t, r.Click("Interrupt turns and restart Local"))
	must(t, r.Wait("Restart failed:", "Connected · Local daemon · local"))
	if button(t, r, "Restart Local").Disabled {
		t.Fatal("the failed restart blocked recovery")
	}
}

func saveLabDaemon(t *testing.T, r *guitest.Rig) {
	must(t, r.Click("Edit lab"))
	if !r.Access.Find(t, "Remote name", platform.RoleTextField).Disabled {
		t.Fatal("editing a daemon must not retarget it")
	}
	edit(t, r, "Daemon URL (https or wss)", "wss://build.example.invalid")
	must(t, r.Click("Save remote"))
	must(t, r.Wait("Saved remote lab.", "Idle · Remote daemon · lab"))
	spec, err := r.Fixture.Remote("lab")
	must(t, err)
	if spec.Kind != client.RemoteDaemon || spec.URL != "wss://build.example.invalid" || spec.TokenFile != "/fixture/lab" {
		t.Fatalf("saved the wrong daemon settings: %+v", spec)
	}
}

func confirmBoxRemoval(t *testing.T, r *guitest.Rig) {
	must(t, r.Click("Remove box of build"))
	must(t, r.Wait("Remove box ci-17 on docker for build?"))
	if button(t, r, "Keep box").Disabled || button(t, r, "Remove box ci-17").Disabled {
		t.Fatal("box confirmation must offer both choices for the selected box")
	}
}

func requireBoxFolder(t *testing.T, r *guitest.Rig) {
	must(t, r.Click("Cloud up build"))
	copyAuth := r.Access.Find(t, "Copy this computer's provider credentials into the box", platform.RoleCheckBox)
	if copyAuth.Checked || !button(t, r, "Start box").Disabled {
		t.Fatal("box creation defaulted to copying credentials or bypassed the folder choice")
	}
}

func missingPullFolder(t *testing.T, r *guitest.Rig) {
	must(t, r.Click("Cloud pull build"))
	must(t, r.Click("Choose folder"))
	must(t, r.Wait("this build has no native folder dialog"))
	if !button(t, r, "Pull into folder").Disabled || button(t, r, "Back").Disabled {
		t.Fatal("missing chooser must leave a way back and prevent pulling to an unknown folder")
	}
}

func selectPullFolder(t *testing.T, r *guitest.Rig) {
	must(t, r.Click("Cloud pull build"))
	must(t, r.Click("Choose folder"))
	must(t, r.Wait("Folder: /workspace/dalgona"))
	if button(t, r, "Pull into folder").Disabled || r.HasLabel("No folder chosen") {
		t.Fatal("selected destination did not enable confirmation")
	}
}

func backFromPull(t *testing.T, r *guitest.Rig) {
	must(t, r.Click("Cloud pull build"))
	must(t, r.Click("Choose folder"))
	must(t, r.Wait("this build has no native folder dialog"))
	must(t, r.Click("Back"))
	if r.HasLabel("Pull into folder") || r.HasLabel("Choose folder") || button(t, r, "Cloud pull build").Disabled {
		t.Fatal("Back did not leave the failed folder choice and restore the pull action")
	}
}

func labDaemon(f *guitest.Fixture) error {
	return f.SaveRemote("lab", client.RemoteSpec{Kind: client.RemoteDaemon, URL: "https://lab.example.invalid", TokenFile: "/fixture/lab"})
}

func buildBox(f *guitest.Fixture) error {
	return f.SaveRemote("build", client.RemoteSpec{Kind: client.RemoteBox, Service: "docker", BoxID: "ci-17"})
}

func chooseDestination(f *guitest.Fixture) error {
	f.Choose = func(_ context.Context, req platform.DialogRequest) (platform.DialogResult, error) {
		if req.Kind != platform.DialogChooseFolder {
			return platform.DialogResult{}, fmt.Errorf("expected destination folder chooser, got %v", req.Kind)
		}
		return platform.DialogResult{Files: []string{"/workspace/dalgona"}}, nil
	}
	return buildBox(f)
}

func fullInventory(f *guitest.Fixture) error {
	for i := 1; i < 32; i++ {
		if err := f.SaveRemote(fmt.Sprintf("builder-%02d", i), client.RemoteSpec{Kind: client.RemoteBox, Service: "docker"}); err != nil {
			return err
		}
	}
	return nil
}
