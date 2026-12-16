package main

import (
	"slices"
	"strings"
	"testing"
)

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
			t.Parallel()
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

func TestPresetAndWorktreeFlagsPassThrough(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		args       []string
		wantRemote string
		wantRest   []string
	}{
		{
			name:       "model before local",
			args:       []string{"-m", "openai/gpt", "--local"},
			wantRemote: "",
			wantRest:   []string{"-m", "openai/gpt"},
		},
		{
			name:       "prompt consumes selector text",
			args:       []string{"-p", "--remote", "box"},
			wantRemote: "default-remote",
			wantRest:   []string{"-p", "--remote", "box"},
		},
		{
			name:       "preset and worktree with local",
			args:       []string{"--preset", "Deep", "--worktree", "--local", "-p", "hi"},
			wantRemote: "",
			wantRest:   []string{"--preset", "Deep", "--worktree", "-p", "hi"},
		},
		{
			name:       "inline preset and worktree with remote",
			args:       []string{"--preset=Balanced", "--worktree=true", "--remote", "box", "-p", "hi"},
			wantRemote: "box",
			wantRest:   []string{"--preset=Balanced", "--worktree=true", "-p", "hi"},
		},
		{
			name:       "preset value resembling remote is not consumed as machine flag",
			args:       []string{"--preset", "--remote", "--worktree"},
			wantRemote: "default-remote",
			wantRest:   []string{"--preset", "--remote", "--worktree"},
		},
		{
			name:       "gate command does not trip positional before local",
			args:       []string{"--gate", "just test", "--local", "-p", "hi"},
			wantRemote: "",
			wantRest:   []string{"--gate", "just test", "-p", "hi"},
		},
		{
			name:       "inline gate with remote",
			args:       []string{"--gate=echo ok", "--remote", "box", "-p", "hi"},
			wantRemote: "box",
			wantRest:   []string{"--gate=echo ok", "-p", "hi"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			selection, rest, err := splitMachineFlags(tc.args)
			if err != nil {
				t.Fatalf("splitMachineFlags(%q) = %v", tc.args, err)
			}
			if got := selection.remoteName("default-remote"); got != tc.wantRemote || !slices.Equal(rest, tc.wantRest) {
				t.Fatalf("remote=%q rest=%q, want remote=%q rest=%q", got, rest, tc.wantRemote, tc.wantRest)
			}
		})
	}
	for _, tc := range []struct {
		flag, want string
	}{
		{"--preset", "--preset needs a name"},
		{"--gate", "--gate needs a command"},
	} {
		if code, _, stderr := runCLI(t, tc.flag); code != 2 || !strings.Contains(stderr, tc.want) {
			t.Fatalf("missing %s value: exit %d, stderr %q", tc.flag, code, stderr)
		}
	}
}
