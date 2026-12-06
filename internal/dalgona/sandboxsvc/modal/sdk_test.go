package modal

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/modal-labs/modal-client/go"
)

type fakeApps struct {
	sdk.AppService
	names  []string
	create []bool
}

func (a *fakeApps) FromName(_ context.Context, name string, params *sdk.AppFromNameParams) (*sdk.App, error) {
	a.names = append(a.names, name)
	a.create = append(a.create, params != nil && params.CreateIfMissing)
	return &sdk.App{}, nil
}

type fakeVolumes struct {
	sdk.VolumeService
	names    []string
	versions []int
}

func (v *fakeVolumes) FromName(_ context.Context, name string, params *sdk.VolumeFromNameParams) (*sdk.Volume, error) {
	v.names = append(v.names, name)
	if params != nil && params.CreateIfMissing {
		v.versions = append(v.versions, params.Version)
	}
	return &sdk.Volume{}, nil
}

type fakeImages struct {
	sdk.ImageService
}

func (fakeImages) FromRegistry(string, *sdk.ImageFromRegistryParams) *sdk.Image { return &sdk.Image{} }

type fakeSandboxes struct {
	sdk.SandboxService
	taken   int
	names   []string
	created *sdk.Sandbox
}

func (s *fakeSandboxes) Create(_ context.Context, _ *sdk.App, _ *sdk.Image, params *sdk.SandboxCreateParams) (*sdk.Sandbox, error) {
	s.names = append(s.names, params.Name)
	if len(s.names) <= s.taken {
		return nil, sdk.AlreadyExistsError{Exception: params.Name}
	}
	return s.created, nil
}

func newFakeSDK(sandboxes *fakeSandboxes) (*sdkAPI, *fakeApps, *fakeVolumes) {
	apps := &fakeApps{}
	volumes := &fakeVolumes{}
	return &sdkAPI{client: &sdk.Client{Apps: apps, Volumes: volumes, Images: fakeImages{}, Sandboxes: sandboxes}}, apps, volumes
}

func boxRequest() CreateRequest {
	return CreateRequest{Name: "box", Sequence: 1, Volume: "box", Image: "registry.example/image:tag", Timeout: 24 * time.Hour, IdleTimeout: time.Hour}
}

func TestCreateStopsAfterOneHundredNameCollisions(t *testing.T) {
	sandboxes := &fakeSandboxes{taken: 1000}
	api, _, _ := newFakeSDK(sandboxes)
	box, id, err := api.Create(t.Context(), boxRequest())
	if box != nil || id != "" {
		t.Fatalf("Create returned box %v and id %q after collisions", box, id)
	}
	if _, ok := errors.AsType[sdk.AlreadyExistsError](err); !ok {
		t.Fatalf("Create error = %v, want the last name collision", err)
	}
	if want := "create sandbox after 100 name collisions"; !strings.Contains(err.Error(), want) {
		t.Fatalf("Create error = %v, want text %q", err, want)
	}
	if len(sandboxes.names) != 100 {
		t.Fatalf("create attempts = %d, want 100", len(sandboxes.names))
	}
	for index, name := range sandboxes.names {
		if want := fmt.Sprintf("box-%d", index+1); name != want {
			t.Fatalf("attempt %d used name %q, want %q", index+1, name, want)
		}
	}
}

func TestCreateUsesDalgonaAppAndVersionTwoVolume(t *testing.T) {
	api, apps, volumes := newFakeSDK(&fakeSandboxes{taken: 1000})
	if _, _, err := api.Create(t.Context(), boxRequest()); err == nil {
		t.Fatal("Create succeeded without a free sandbox name")
	}
	if !slices.Equal(apps.names, []string{"dalgona"}) || !slices.Equal(apps.create, []bool{true}) {
		t.Fatalf("app lookups = %q, create = %v, want one creating lookup of dalgona", apps.names, apps.create)
	}
	if !slices.Equal(volumes.names, []string{"box"}) || !slices.Equal(volumes.versions, []int{2}) {
		t.Fatalf("volume lookups = %q, versions = %v, want one version 2 volume named box", volumes.names, volumes.versions)
	}
}

func TestCreateAdvancesPastNameCollisions(t *testing.T) {
	sandboxes := &fakeSandboxes{taken: 99, created: &sdk.Sandbox{SandboxID: "sb-new"}}
	api, _, _ := newFakeSDK(sandboxes)
	_, _, err := api.Create(t.Context(), boxRequest())
	if len(sandboxes.names) != 100 || sandboxes.names[99] != "box-100" {
		t.Fatalf("create attempts = %q, want the 100th attempt to use box-100", sandboxes.names)
	}
	if _, ok := errors.AsType[sdk.AlreadyExistsError](err); ok {
		t.Fatalf("Create error = %v, want no collision error after a free name", err)
	}
}

func TestCreateStopsOnOtherCreateError(t *testing.T) {
	createErr := errors.New("quota exceeded")
	sandboxes := &failingSandboxes{err: createErr}
	api := &sdkAPI{client: &sdk.Client{Apps: &fakeApps{}, Volumes: &fakeVolumes{}, Images: fakeImages{}, Sandboxes: sandboxes}}
	_, _, err := api.Create(t.Context(), boxRequest())
	if !errors.Is(err, createErr) {
		t.Fatalf("Create error = %v, want %v", err, createErr)
	}
	if sandboxes.calls != 1 {
		t.Fatalf("create attempts = %d, want 1", sandboxes.calls)
	}
}

type failingSandboxes struct {
	sdk.SandboxService
	err   error
	calls int
}

func (s *failingSandboxes) Create(context.Context, *sdk.App, *sdk.Image, *sdk.SandboxCreateParams) (*sdk.Sandbox, error) {
	s.calls++
	return nil, s.err
}

func TestCreateTerminatesSandboxWhenWorkspaceInitFails(t *testing.T) {
	sandboxes := &fakeSandboxes{created: &sdk.Sandbox{SandboxID: "sb-new"}}
	api, _, _ := newFakeSDK(sandboxes)
	box, id, err := api.Create(t.Context(), boxRequest())
	if box != nil || id != "" {
		t.Fatalf("Create returned box %v and id %q after a failed workspace init", box, id)
	}
	if err == nil {
		t.Fatal("Create succeeded with a failed workspace init")
	}
	for _, want := range []string{"modal: initialize workspace: ", "modal: terminate failed sandbox: "} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Create error = %q, want text %q", err, want)
		}
	}
}
