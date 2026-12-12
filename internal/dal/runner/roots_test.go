package runner

import (
	"slices"
	"strings"
	"testing"
)

func TestRunnerEnvironment_rootsRoundTripWithSeparator(t *testing.T) {
	env, err := runnerEnvironment(nil, "/tmp/x:/etc", Sandbox{Mode: SandboxWorkspaceWrite, WritableRoots: []string{"/tmp/y:z", "/tmp/x:/etc"}})
	if err != nil {
		t.Fatal(err)
	}
	var raw string
	for _, item := range env {
		if value, ok := strings.CutPrefix(item, "DALGONA_SANDBOX_ROOTS="); ok {
			raw = value
		}
	}
	if raw == "" {
		t.Fatal("DALGONA_SANDBOX_ROOTS not set")
	}
	got, err := splitRoots(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/tmp/y:z", "/tmp/x:/etc"}
	if !slices.Equal(got, want) {
		t.Fatalf("splitRoots = %v, want %v", got, want)
	}
}

func TestRunnerEnvironment_emptyRoots(t *testing.T) {
	env, err := runnerEnvironment(nil, "", Sandbox{Mode: SandboxOff})
	if err != nil {
		t.Fatal(err)
	}
	var raw string
	for _, item := range env {
		if value, ok := strings.CutPrefix(item, "DALGONA_SANDBOX_ROOTS="); ok {
			raw = value
		}
	}
	got, err := splitRoots(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("splitRoots = %v, want empty", got)
	}
}

func TestSplitRoots_failsClosedOnMalformedJSON(t *testing.T) {
	if _, err := splitRoots("{not-an-array"); err == nil {
		t.Fatal("splitRoots accepted malformed JSON")
	}
}

func TestRunnerEnvironment_stripsBoxToken(t *testing.T) {
	base := []string{"PATH=/usr/bin", boxEnvironmentKey + "=secret-token-value", "HOME=/root"}
	env, err := runnerEnvironment(base, "/tmp/work", Sandbox{Mode: SandboxWorkspaceWrite, WritableRoots: []string{"/tmp/work"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range env {
		if strings.HasPrefix(item, boxEnvironmentKey+"=") {
			t.Fatalf("box token leaked into child environment: %q", item)
		}
	}
}

func TestRunnerEnvironment_deniedSocketsRoundTrip(t *testing.T) {
	env, err := runnerEnvironment(nil, "/tmp/work", Sandbox{Mode: SandboxWorkspaceWrite, DeniedSockets: []string{"/tmp/home/dalgona.sock"}})
	if err != nil {
		t.Fatal(err)
	}
	var raw string
	for _, item := range env {
		if value, ok := strings.CutPrefix(item, "DALGONA_SANDBOX_DENIED="); ok {
			raw = value
		}
	}
	if raw == "" {
		t.Fatal("DALGONA_SANDBOX_DENIED not set")
	}
	got, err := splitRoots(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/tmp/home/dalgona.sock"}
	if !slices.Equal(got, want) {
		t.Fatalf("splitRoots = %v, want %v", got, want)
	}
}
