//go:build gui

package history

import (
	"testing"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest"
	"github.com/gosuda/dalgona/internal/dalgona/gui/guitest/cases"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

type picker struct {
	request platform.DialogRequest
}

func (p *picker) ShowDialog(req platform.DialogRequest) error {
	p.request = req
	return req.Check()
}

func newThreadCases() []cases.Case {
	local := guitest.Scene{Panel: "new", Label: "Start thread", Draft: draft}
	remote := local
	remote.Setup = func(f *guitest.Fixture) error {
		f.Statuses = append(f.Statuses, client.EndpointStatus{ID: "builder", Label: "Builder", Kind: client.EndpointDaemon, Phase: client.PhaseIdle})
		return nil
	}
	return []cases.Case{
		{Component: 28, Route: "new", State: "unavailable", Step: "no-folder-picker", Scene: local, Exercise: func(t *testing.T, r *guitest.Rig) {
			chosen(t, r, "Local Connected")
			reveal(t, r, "Start thread", "This window has no folder chooser")
			if _, ok := r.Button("Choose folder"); ok {
				t.Fatal("offered a folder chooser without a dialog adapter")
			}
			button(t, r, "Start thread", false)
		}},
		{Component: 28, Route: "new", State: "remote", Step: "enter-path", Scene: remote, Exercise: func(t *testing.T, r *guitest.Rig) {
			expose(t, r, "Start thread", "Builder Idle")
			activate(t, r, control(t, r, "Builder Idle", platform.RoleRadioButton))
			chosen(t, r, "Builder Idle")
			const label = "Working directory path"
			expose(t, r, "Start thread", label)
			field := control(t, r, label, platform.RoleTextField)
			r.Access.Request(t, field, platform.ActionFocus)
			require(t, r.Advance(0))
			require(t, r.Input(key.EditEvent{Text: "/srv/release"}))
			if got := control(t, r, label, platform.RoleTextField).Value; got != "/srv/release" || r.Shell.Open() != source {
				t.Fatalf("remote path %q, current thread %+v", got, r.Shell.Open())
			}
			button(t, r, "Start thread", false)
		}},
		folderCase("accepted", platform.DialogResult{Files: []string{createdAt}}, createdAt),
		folderCase("cancelled", platform.DialogResult{Cancelled: true}, "the daemon's default"),
	}
}

func folderCase(outcome string, reply platform.DialogResult, want string) cases.Case {
	return cases.Case{
		Component: 28, Route: "new", State: outcome, Step: "choose-folder",
		Scene: guitest.Scene{Panel: "new", Label: "Start thread", Draft: draft, Setup: func(f *guitest.Fixture) error {
			f.Dialogs = &picker{}
			return nil
		}},
		Exercise: func(t *testing.T, r *guitest.Rig) {
			reveal(t, r, "Start thread", "Working directory: the daemon's default")
			chooseFolder(t, r, reply)
			require(t, r.Wait("Working directory: "+want))
			button(t, r, "Start thread", false)
			checkDraft(t, r)
		},
	}
}

func chooseFolder(t *testing.T, r *guitest.Rig, reply platform.DialogResult) {
	t.Helper()
	expose(t, r, "Start thread", "Choose folder")
	activate(t, r, control(t, r, "Choose folder", platform.RoleButton))
	p := r.Fixture.Dialogs.(*picker)
	if p.request.Kind != platform.DialogChooseFolder || p.request.Check() != nil {
		t.Fatalf("wrong dialog request: %+v", p.request)
	}
	p.request = platform.DialogRequest{}
	r.Panels.FolderChosen(reply, nil)
	require(t, r.Advance(0))
}
