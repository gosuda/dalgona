package main

import (
	"slices"
	"strings"
	"testing"
)

func TestRemovedCodexCommandsAreAbsentFromDispatch(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"app-server", "codex"} {
		if _, ok := commands[name]; ok {
			t.Fatalf("commands[%q] is still registered", name)
		}
		if _, ok := hidden[name]; ok {
			t.Fatalf("hidden[%q] is still registered", name)
		}
	}
}

func TestRemovedCodexCommandsFailAsClientArgs(t *testing.T) {
	t.Setenv("DALGONA_HOME", t.TempDir())
	t.Setenv("HERDR_ENV", "")
	for _, tc := range []struct {
		args       []string
		wantStderr string
	}{
		{[]string{"app-server"}, `dalgona: unexpected argument "app-server"`},
		{[]string{"app-server", "--listen", "stdio://"}, `dalgona: unexpected argument "app-server"`},
		{[]string{"--config", "approval_policy=untrusted", "app-server"}, `flag provided but not defined: -config`},
		{[]string{"-c", "model=x", "app-server"}, `dalgona: unexpected argument "model=x"`},
		{[]string{"codex"}, `dalgona: unexpected argument "codex"`},
		{[]string{"codex", "install"}, `dalgona: unexpected argument "codex"`},
	} {
		code, stdout, stderr := runCLI(t, tc.args...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, tc.wantStderr) {
			t.Fatalf("dalgona %s: exit %d, stdout %q, stderr %q; want exit 2 and %q",
				strings.Join(tc.args, " "), code, stdout, stderr, tc.wantStderr)
		}
	}
}

func TestMachineFlagsOverrideOnlyTheDefaultSelection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, remote string
		flags        []string
	}{
		{name: "configured default", remote: "default-remote"},
		{name: "explicit local", flags: []string{"--local"}},
		{name: "explicit named endpoint", remote: "another", flags: []string{"--remote", "another"}},
		{name: "empty remote unchanged", remote: "default-remote", flags: []string{"--remote="}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resume := []string{"--resume", "same-thread"}
			selection, rest, err := splitMachineFlags(append(tc.flags, resume...))
			if err != nil {
				t.Fatal(err)
			}
			if got := selection.remoteName("default-remote"); got != tc.remote || !slices.Equal(rest, resume) {
				t.Fatalf("selected remote %q, remaining args %q; want %q, %q", got, rest, tc.remote, resume)
			}
		})
	}
	for _, args := range [][]string{{"--local", "--remote="}, {"--remote", "another", "--local"}} {
		if code, _, stderr := runCLI(t, args...); code != 2 || !strings.Contains(stderr, "--local cannot be combined with --remote") {
			t.Fatalf("conflicting flags %q: exit %d, stderr %q", args, code, stderr)
		}
	}
}
