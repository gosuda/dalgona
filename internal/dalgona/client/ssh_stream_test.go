package client

import (
	"slices"
	"strings"
	"testing"
)

func TestSSHArgsVerifyHostKeysWithoutPromptsTerminalOrAgentForwarding(t *testing.T) {
	for _, test := range []struct{ destination, command string }{
		{"dev@build.example", "dalgona bridge"},
		{"-oProxyCommand=touch owned", "-oStrictHostKeyChecking=no"},
	} {
		args := sshArgs(test.destination, test.command)
		if len(args) < 3 || !slices.Equal(args[len(args)-3:], []string{"--", test.destination, test.command}) {
			t.Fatalf("ssh arguments %q do not end with --, the destination, and the command", args)
		}
		requireSafeSSHOptions(t, args[:len(args)-3])
	}
}

func requireSafeSSHOptions(t *testing.T, options []string) {
	t.Helper()
	for key, value := range map[string]string{"-oBatchMode=": "yes", "-oStrictHostKeyChecking=": "yes", "-oForwardAgent=": "no"} {
		set := slices.DeleteFunc(slices.Clone(options), func(option string) bool { return !strings.HasPrefix(option, key) })
		if !slices.Equal(set, []string{key + value}) {
			t.Fatalf("ssh options set %s as %q, want only %q", key, set, key+value)
		}
	}
	if !slices.Contains(options, "-T") {
		t.Fatalf("ssh options %q allocate a terminal", options)
	}
	for _, option := range options {
		if !strings.HasPrefix(option, "-") || slices.Contains([]string{"-t", "-tt", "-A"}, option) {
			t.Fatalf("ssh option %q requests a terminal, forwards the agent, or reads as a destination", option)
		}
	}
}
