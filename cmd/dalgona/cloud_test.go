package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dalgona/client"
	"github.com/gosuda/dalgona/internal/dalgona/sandboxsvc"
	"github.com/gosuda/dalgona/internal/dalgona/sandboxsvc/registry"
)

func cloudHome(t *testing.T, configBody string) {
	t.Helper()
	home := t.TempDir()
	for name, body := range map[string]string{"config.toml": configBody, "work.token": "relay-token\n"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DALGONA_HOME", home)
}

func runCLI(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), args, stdio{in: strings.NewReader(""), out: &stdout, errOut: &stderr})
	return code, stdout.String(), stderr.String()
}

func TestBoxCommandsRefuseADaemonRemote(t *testing.T) {
	cloudHome(t, "[remotes.work]\nkind = \"daemon\"\nurl = \"https://work.example\"\ntoken_file = \"work.token\"\n")
	refusal := "remote: work is a daemon remote and has no box; connect to it from the desktop client\n"
	for _, args := range [][]string{{"cloud", "up", "work", "--copy-auth"}, {"cloud", "down", "work", "--yes"}, {"cloud", "pull", "work"}} {
		if code, _, stderr := runCLI(t, args...); code != 1 || stderr != refusal {
			t.Fatalf("dalgona %s: exit %d, stderr %q; want 1 and %q", strings.Join(args, " "), code, stderr, refusal)
		}
	}
	if code, _, stderr := runCLI(t, "--remote", "work", "pull", "thread-1"); code != 1 || stderr != "dalgona: "+refusal {
		t.Fatalf("dalgona --remote work pull: exit %d, stderr %q", code, stderr)
	}
}

func TestCloudUpRefusesCloudflareBeforeAnyServiceCall(t *testing.T) {
	cloudHome(t, "[runners.edge]\nservice = \"cloudflare\"\nurl = \"https://worker.example\"\n")
	code, stdout, stderr := runCLI(t, "cloud", "up", "edge")
	wantErr := "cloudflare boxes lose their files when the container stops; use sandbox0, modal, sprites, or docker for fully cloud mode\n"
	if code != 1 || stderr != wantErr {
		t.Fatalf("exit %d, stderr %q; want 1 and %q", code, stderr, wantErr)
	}
	if want := "sign in inside the box with `dalgona --remote edge login`\n"; stdout != want {
		t.Fatalf("stdout %q, want %q", stdout, want)
	}
}

func TestCloudRejectsMalformedArguments(t *testing.T) {
	cloudHome(t, "")
	for _, args := range [][]string{{"cloud", "up"}, {"cloud", "down", "work", "--copy-auth"}, {"cloud", "sync", "work"}} {
		code, _, stderr := runCLI(t, args...)
		if want := "usage: dalgona cloud up <name> [--copy-auth] | down <name> [--yes] | pull <name>\n"; code != 2 || stderr != want {
			t.Fatalf("dalgona %s: exit %d, stderr %q", strings.Join(args, " "), code, stderr)
		}
	}
}

type failingCommandOutput struct {
	match string
	err   error
}

func (w failingCommandOutput) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(w.match)) {
		return 0, w.err
	}
	return len(p), nil
}

type localCloudStarter struct{ *sandboxsvc.FakeService }

func (s localCloudStarter) CloudUp(ctx context.Context, _ client.CloudUpRequest) (client.CloudBox, error) {
	id, err := s.Create(ctx, sandboxsvc.Spec{Name: "box-7"})
	return client.CloudBox{Service: "fake", BoxID: id}, err
}

func TestCloudUpReportsRunningBoxWhenIdentityWriteFails(t *testing.T) {
	boxes := localCloudStarter{sandboxsvc.NewFake()}
	out := failingCommandOutput{match: "box-7", err: errors.New("private output failure")}
	req := client.CloudUpRequest{Endpoint: "work"}

	err := cloudUp(t.Context(), boxes, req, stdio{out: out})
	if !errors.Is(err, out.err) {
		t.Fatalf("cloud up returned %v, want the identity write error", err)
	}
	if _, attachErr := boxes.Attach(t.Context(), "box-7"); attachErr != nil {
		t.Fatalf("box unavailable after the failed receipt: %v", attachErr)
	}
	if !strings.Contains(err.Error(), "box-7") || !strings.Contains(err.Error(), "already up") || strings.Contains(err.Error(), out.err.Error()) {
		t.Fatalf("expected a running box receipt without private write details, got %q", err)
	}
}

func TestCloudUpDoesNotStartBoxWhenLoginInstructionWriteFails(t *testing.T) {
	boxes := localCloudStarter{sandboxsvc.NewFake()}
	out := failingCommandOutput{match: "sign in inside the box", err: errors.New("private instruction failure")}
	req := client.CloudUpRequest{Endpoint: "work"}

	err := cloudUp(t.Context(), boxes, req, stdio{out: out})
	if !errors.Is(err, out.err) {
		t.Fatalf("cloud up returned %v, want the login instruction write error", err)
	}
	if strings.Contains(err.Error(), out.err.Error()) || strings.Contains(err.Error(), "already up") {
		t.Fatalf("expected a safe pre-start failure without a running-box claim, got %q", err)
	}
	if _, attachErr := boxes.Attach(t.Context(), "box-7"); attachErr == nil {
		t.Fatal("box-7 exists after the failed login instruction")
	}
	if boxes.CreateCount() != 0 {
		t.Fatalf("starter created %d boxes after the failed login instruction, want 0", boxes.CreateCount())
	}
}

func TestCloudDownSkipsConsentAndDestructionWhenPromptWriteFails(t *testing.T) {
	boxes := sandboxsvc.NewFake()
	id, err := boxes.Create(t.Context(), sandboxsvc.Spec{Name: "box-9"})
	if err != nil {
		t.Fatal(err)
	}
	services := registry.New(registry.Options{Build: func(context.Context, config.RunnerSpec) (sandboxsvc.Service, error) {
		return boxes, nil
	}})
	remotes := client.NewRemotes(config.Config{Home: t.TempDir()}, services)
	if err = remotes.SaveRemote("work", client.RemoteSpec{Service: "fake", BoxID: id}); err != nil {
		t.Fatal(err)
	}
	req := client.CloudRequest{Endpoint: "work", Progress: func(client.Progress) {
		t.Error("cloud down started without a visible prompt")
	}}
	in := strings.NewReader("yes\n")
	out := failingCommandOutput{match: id, err: errors.New("private prompt failure")}

	err = cloudDown(t.Context(), remotes, req, false, stdio{in: in, out: out})
	if !errors.Is(err, out.err) || strings.Contains(err.Error(), out.err.Error()) {
		t.Errorf("cloud down returned %v, want the prompt write error without private details", err)
	}
	if in.Len() != len("yes\n") {
		t.Error("cloud down read consent after the prompt failed")
	}
	if _, err := boxes.Attach(t.Context(), id); err != nil {
		t.Fatalf("box unavailable after the failed prompt: %v", err)
	}
}
