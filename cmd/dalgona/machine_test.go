package main

import (
	json "encoding/json/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	trustStatement = "A paired device gets full access to the daemon account."
	revokeLimits   = "it does not undo actions or remove other access."
	testCard       = `{"origin":"https://127.0.0.1:1","machineId":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","publicKeyPin":"fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"}`
)

type pairRun struct {
	code   int
	out    string
	errOut string
}

func runPair(t *testing.T, remote, stdin string, args ...string) pairRun {
	t.Helper()
	var out, errOut strings.Builder
	std := stdio{
		in: strings.NewReader(stdin), out: &out, errOut: &errOut,
		remote: remote,
	}
	code := runPairing(t.Context(), args, std)
	return pairRun{code: code, out: out.String(), errOut: errOut.String()}
}

func TestPairRefusesAConfiguredRemote(t *testing.T) {
	t.Setenv("DALGONA_HOME", t.TempDir())
	for _, args := range [][]string{
		{"issue", "https://127.0.0.1:1", "--trust-account"},
		{"join", "work", "laptop", "--trust-account"},
		{"list"},
		{"revoke", "device"},
	} {
		got := runPair(t, "work", testCard+"\ncode\n", args...)
		if got.code != 2 || got.out != "" || got.errOut != "dalgona: pair uses the local product home; omit --remote\n" {
			t.Errorf("pair %v with --remote = %+v, want exit 2 and the local-home refusal", args, got)
		}
	}
}

func TestPairNeedsExplicitAccountTrust(t *testing.T) {
	t.Setenv("DALGONA_HOME", t.TempDir())
	cases := []struct {
		args  []string
		usage string
	}{
		{[]string{"issue", "https://127.0.0.1:1"}, "usage: dalgona pair issue <https-origin> --trust-account\n"},
		{[]string{"issue", "https://127.0.0.1:1", "--yes"}, "usage: dalgona pair issue <https-origin> --trust-account\n"},
		{[]string{"join", "work", "laptop"}, "usage: dalgona pair join <name> <device-label> --trust-account\n"},
		{[]string{"join", "work", "laptop", "one-use-code", "--trust-account"}, "usage: dalgona pair join <name> <device-label> --trust-account\n"},
	}
	for _, c := range cases {
		got := runPair(t, "", testCard+"\none-use-code\n", c.args...)
		if got.code != 2 || got.out != "" || !strings.HasSuffix(got.errOut, c.usage) {
			t.Errorf("pair %v = %+v, want exit 2 and %q", c.args, got, c.usage)
		}
		if !strings.Contains(got.errOut, trustStatement) || !strings.Contains(got.errOut, revokeLimits) {
			t.Errorf("pair %v printed %q, want the full-access consent text", c.args, got.errOut)
		}
	}
}

func TestPairJoinReadsTheCodeFromStandardInput(t *testing.T) {
	home := t.TempDir()
	t.Setenv("DALGONA_HOME", home)
	const refusal = "dalgona: pairing code is missing or invalid; paste the separate code on the second line\n"
	cases := []struct {
		name    string
		code    string
		refused bool
	}{
		{"an absent code line", "", true},
		{"a blank code line", "  \n", true},
		{"a 65 byte code", strings.Repeat("k", 65) + "\n", true},
		{"a 64 byte code", strings.Repeat("k", 64) + "\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := runPair(t, "", testCard+"\n"+c.code, "join", "work", "laptop", "--trust-account")
			if got.code != 1 || got.out != "" || strings.HasSuffix(got.errOut, refusal) != c.refused {
				t.Fatalf("pair join = %+v, want exit 1 and code refusal %t", got, c.refused)
			}
			requireFailedJoinTraces(t, home, got, strings.TrimSpace(c.code))
		})
	}
}

func requireFailedJoinTraces(t *testing.T, home string, got pairRun, code string) {
	t.Helper()
	if !strings.Contains(got.errOut, trustStatement) {
		t.Fatalf("pair join printed %q, want the full-access consent text", got.errOut)
	}
	if code != "" && strings.Contains(got.errOut, code) {
		t.Fatalf("pair join printed the code: %q", got.errOut)
	}
	if _, err := os.Stat(filepath.Join(home, "settings.toml")); !os.IsNotExist(err) {
		t.Fatalf("a failed join wrote settings.toml: %v", err)
	}
}

func TestPairIssueListAndRevokeAgainstTheLocalDaemon(t *testing.T) {
	home, _ := startRealDaemon(t)
	certFile, keyFile, pin := pairingCertificate(t)
	web := "[web]\ncert_file = '" + certFile + "'\nkey_file = '" + keyFile + "'\n"
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(web), 0o600); err != nil {
		t.Fatal(err)
	}
	card, code := requireIssuedCard(t, pin)
	machineStream(t, home, rpc.MachineRequest{Action: rpc.MachineExchange, MachineID: card.MachineID, Credential: code, Label: "laptop"})
	requireListedThenRevoked(t)
}

func requireIssuedCard(t *testing.T, pin string) (rpc.PairingCard, string) {
	t.Helper()
	issued := runPair(t, "", "", "issue", "https://127.0.0.1:8443", "--trust-account")
	cardLine, rest, _ := strings.Cut(issued.out, "\n")
	code, tail, _ := strings.Cut(rest, "\n")
	if got, want := [3]string{strconv.Itoa(issued.code), strconv.Itoa(len(code)), tail}, [3]string{"0", "43", ""}; got != want {
		t.Fatalf("pair issue = %+v, want exit 0 and a card line then a 43 character code line", issued)
	}
	var card rpc.PairingCard
	if err := json.Unmarshal([]byte(cardLine), &card, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("card line %q: %v", cardLine, err)
	}
	if want := (rpc.PairingCard{Origin: "https://127.0.0.1:8443", MachineID: card.MachineID, PublicKeyPin: pin}); card != want || len(card.MachineID) != 64 {
		t.Fatalf("card = %+v, want the origin, the certificate pin and a 64 character machine identity", card)
	}
	if strings.Contains(cardLine, code) || strings.Contains(issued.errOut, code) || !strings.Contains(issued.errOut, trustStatement) {
		t.Fatalf("pair issue put the code in the card or the log, or printed no consent text: %+v", issued)
	}
	return card, code
}

func requireListedThenRevoked(t *testing.T) {
	t.Helper()
	listed := runPair(t, "", "", "list")
	id, rest, found := strings.Cut(listed.out, "\t")
	if listed.code != 0 || !found || !strings.HasPrefix(rest, "\"laptop\"\t") || strings.Count(listed.out, "\n") != 1 {
		t.Fatalf("pair list = %+v, want one laptop row", listed)
	}
	if missing := runPair(t, "", "", "revoke", id+"x"); missing != (pairRun{1, "", "dalgona: no paired device with that ID; run dalgona pair list\n"}) {
		t.Fatalf("pair revoke of an unknown device = %+v", missing)
	}
	const revokedNotice = "Device revoked. Its credential and connections are disabled. Prior effects and other access are not removed.\n"
	if revoked := runPair(t, "", "", "revoke", id); revoked != (pairRun{0, revokedNotice, ""}) {
		t.Fatalf("pair revoke = %+v", revoked)
	}
	if after := runPair(t, "", "", "list"); after != (pairRun{}) {
		t.Fatalf("pair list after revoke = %+v, want no rows", after)
	}
}
