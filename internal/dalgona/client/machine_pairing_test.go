package client

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

func TestPairingSendsNoSecretBeforeSamePeerVerification(t *testing.T) {
	files := writeRelayFiles(t)
	pinDigest := sha256.Sum256(files.pair.Leaf.RawSubjectPublicKeyInfo)
	machine := strings.Repeat("1", 64)
	for _, test := range []struct {
		name           string
		wrongPin       bool
		wrongMachine   bool
		dropConnection bool
	}{
		{name: "wrong relay key", wrongPin: true},
		{name: "wrong machine", wrongMachine: true},
		{name: "no reuse of unverified second connection", dropConnection: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			actual := machine
			if test.wrongMachine {
				actual = strings.Repeat("2", 64)
			}
			peer, traffic := startRelayServer(t, files, tls.VersionTLS13, unverifiedPairingHandler(t, actual, test.dropConnection))
			pin := hex.EncodeToString(pinDigest[:])
			if test.wrongPin {
				pin = strings.Repeat("0", 64)
			}
			card := rpc.PairingCard{Origin: peer.URL, MachineID: machine, PublicKeyPin: pin}
			remotes := NewRemotes(config.Config{Home: t.TempDir(), TLSCAFile: files.cert}, nil)
			_, err := remotes.PairDevice(t.Context(), "work", card, "test-only-grant", "workstation")
			refuseUnverifiedPairing(t, err, test.wrongMachine, machine, actual)
			assertPairingTraffic(t, traffic, rpc.MachineIdentityPath, test.wrongPin)
		})
	}
}

func TestPairedDeviceRequiresVerifiedChallengeBeforeSendingBearer(t *testing.T) {
	files := writeRelayFiles(t)
	pin := sha256.Sum256(files.pair.Leaf.RawSubjectPublicKeyInfo)
	machine, other := strings.Repeat("1", 64), strings.Repeat("2", 64)
	tokenFile := filepath.Join(t.TempDir(), "device.json")
	if err := auth.WriteSecure(tokenFile, func(e *jsontext.Encoder) error {
		return e.WriteToken(jsontext.String(strings.Repeat("A", 43)))
	}); err != nil {
		t.Fatal(err)
	}
	t.Run("wrong machine", func(t *testing.T) {
		peer, traffic := startRelayServer(t, files, tls.VersionTLS13, deviceChallenge(other, ""))
		spec := config.RemoteSpec{URL: peer.URL, MachineID: machine, PublicKeyPin: hex.EncodeToString(pin[:]), TokenFile: tokenFile}
		remotes := NewRemotes(config.Config{TLSCAFile: files.cert}, nil)
		if _, err := remotes.dialDevice(t.Context(), spec); !matchesMachineMismatch(err, machine, other) {
			t.Fatalf("wrong device challenge did not reach typed refusal: %v", err)
		}
		assertPairingTraffic(t, traffic, rpc.MachineDevicePath, false)
	})
	t.Run("peer closes after challenge", func(t *testing.T) {
		peer, traffic := startRelayServer(t, files, tls.VersionTLS13, deviceChallenge(machine, "close"))
		spec := config.RemoteSpec{URL: peer.URL, MachineID: machine, PublicKeyPin: hex.EncodeToString(pin[:]), TokenFile: tokenFile}
		remotes := NewRemotes(config.Config{TLSCAFile: files.cert}, nil)
		if _, err := remotes.dialDevice(t.Context(), spec); err == nil {
			t.Fatal("closed verified connection was replaced")
		}
		assertPairingTraffic(t, traffic, rpc.MachineDevicePath, false)
	})
}

func unverifiedPairingHandler(t *testing.T, actual string, dropConnection bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != rpc.MachineIdentityPath {
			t.Error("secret-bearing route reached without preflight trust")
			http.Error(w, "unexpected route", http.StatusInternalServerError)
			return
		}
		if dropConnection {
			w.Header().Set("Connection", "close")
		}
		w.Header().Set(rpc.MachineIDHeader, actual)
		w.WriteHeader(http.StatusNoContent)
	}
}

func refuseUnverifiedPairing(t *testing.T, err error, wrongMachine bool, machine, actual string) {
	t.Helper()
	if err == nil {
		t.Fatal("pairing succeeded without verified peer and identity")
	}
	if wrongMachine && !matchesMachineMismatch(err, machine, actual) {
		t.Fatalf("wrong machine did not reach typed refusal: %v", err)
	}
}

func deviceChallenge(machine, connection string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if connection != "" {
			w.Header().Set("Connection", connection)
		}
		w.Header().Set(rpc.MachineIDHeader, machine)
		w.WriteHeader(http.StatusUnauthorized)
	}
}

func assertPairingTraffic(t *testing.T, traffic <-chan relayRequest, path string, noTraffic bool) {
	t.Helper()
	if !noTraffic {
		select {
		case event := <-traffic:
			if event.uri != path || event.authorization != "" {
				t.Fatal("identity discovery carried a credential or wrong path")
			}
		default:
			t.Fatal("preflight never reached the relay")
		}
	}
	select {
	case <-traffic:
		t.Fatal("unexpected traffic after refusing identity or TLS")
	default:
	}
}

func matchesMachineMismatch(err error, expected, actual string) bool {
	mismatch, ok := errors.AsType[*MachineMismatchError](err)
	return ok && mismatch.Expected == expected && mismatch.Actual == actual
}

func bareStatus(w http.ResponseWriter, status int, machine, location string) {
	if machine != "" {
		w.Header().Set(rpc.MachineIDHeader, machine)
	}
	if location != "" {
		w.Header().Set("Location", location)
	}
	w.WriteHeader(status)
}

func drainRelayTraffic(traffic <-chan relayRequest) []relayRequest {
	var seen []relayRequest
	for {
		select {
		case request := <-traffic:
			seen = append(seen, request)
		default:
			return seen
		}
	}
}

func requireRelayTraffic(t *testing.T, traffic <-chan relayRequest, want ...relayRequest) {
	t.Helper()
	got := drainRelayTraffic(traffic)
	if len(got) != len(want) {
		t.Fatalf("relay saw %d requests, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("relay request %d reached %q with a different credential state than %q requires", i, got[i].uri, want[i].uri)
		}
	}
}

func writeDeviceCredential(t *testing.T, path, credential string) {
	t.Helper()
	if err := auth.WriteSecure(path, func(e *jsontext.Encoder) error { return e.WriteToken(jsontext.String(credential)) }); err != nil {
		t.Fatal(err)
	}
}

func TestPairingRefusesARedirectedIdentityRoute(t *testing.T) {
	files := writeRelayFiles(t)
	pin := sha256.Sum256(files.pair.Leaf.RawSubjectPublicKeyInfo)
	machine := strings.Repeat("1", 64)
	peer, traffic := startRelayServer(t, files, tls.VersionTLS13, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == rpc.MachineIdentityPath {
			bareStatus(w, http.StatusFound, "", "/elsewhere")
			return
		}
		bareStatus(w, http.StatusNoContent, machine, "")
	})
	card := rpc.PairingCard{Origin: peer.URL, MachineID: machine, PublicKeyPin: hex.EncodeToString(pin[:])}
	remotes := NewRemotes(config.Config{Home: t.TempDir(), TLSCAFile: files.cert}, nil)
	if _, err := remotes.PairDevice(t.Context(), "work", card, "test-only-grant", "workstation"); err == nil {
		t.Fatal("pairing trusted an identity that a redirect supplied")
	}
	requireRelayTraffic(t, traffic, relayRequest{uri: rpc.MachineIdentityPath})
}

func TestPairedDeviceDoesNotCarryItsBearerAcrossARedirect(t *testing.T) {
	files := writeRelayFiles(t)
	pin := sha256.Sum256(files.pair.Leaf.RawSubjectPublicKeyInfo)
	machine, credential := strings.Repeat("1", 64), strings.Repeat("A", 43)
	tokenFile := filepath.Join(t.TempDir(), "device.json")
	writeDeviceCredential(t, tokenFile, credential)
	peer, traffic := startRelayServer(t, files, tls.VersionTLS13, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == rpc.MachineDevicePath && r.Header.Get("Authorization") != "" {
			bareStatus(w, http.StatusFound, machine, "/elsewhere")
			return
		}
		bareStatus(w, http.StatusUnauthorized, machine, "")
	})
	spec := config.RemoteSpec{URL: peer.URL, MachineID: machine, PublicKeyPin: hex.EncodeToString(pin[:]), TokenFile: tokenFile}
	if _, err := NewRemotes(config.Config{TLSCAFile: files.cert}, nil).dialDevice(t.Context(), spec); err == nil {
		t.Fatal("a redirected device connection opened")
	}
	requireRelayTraffic(t, traffic,
		relayRequest{uri: rpc.MachineDevicePath},
		relayRequest{uri: rpc.MachineDevicePath, authorization: "Bearer " + credential})
}

func TestPairedDeviceRereadsItsCredentialAtEveryDial(t *testing.T) {
	files := writeRelayFiles(t)
	pin := sha256.Sum256(files.pair.Leaf.RawSubjectPublicKeyInfo)
	machine := strings.Repeat("1", 64)
	first, rotated := strings.Repeat("A", 43), strings.Repeat("E", 43)
	tokenFile := filepath.Join(t.TempDir(), "device.json")
	peer, traffic := startRelayServer(t, files, tls.VersionTLS13, deviceChallenge(machine, ""))
	spec := config.RemoteSpec{URL: peer.URL, MachineID: machine, PublicKeyPin: hex.EncodeToString(pin[:]), TokenFile: tokenFile}
	remotes := NewRemotes(config.Config{TLSCAFile: files.cert}, nil)
	for _, credential := range []string{first, rotated} {
		writeDeviceCredential(t, tokenFile, credential)
		if _, err := remotes.dialDevice(t.Context(), spec); err == nil {
			t.Fatal("a refused device credential connected")
		}
	}
	requireRelayTraffic(t, traffic,
		relayRequest{uri: rpc.MachineDevicePath},
		relayRequest{uri: rpc.MachineDevicePath, authorization: "Bearer " + first},
		relayRequest{uri: rpc.MachineDevicePath},
		relayRequest{uri: rpc.MachineDevicePath, authorization: "Bearer " + rotated})
}

func TestPairingExchangeWithAnUnknownOutcomeIsNotSentAgain(t *testing.T) {
	files := writeRelayFiles(t)
	pin := sha256.Sum256(files.pair.Leaf.RawSubjectPublicKeyInfo)
	machine := strings.Repeat("1", 64)
	peer, traffic := startRelayServer(t, files, tls.VersionTLS13, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == rpc.MachineIdentityPath {
			bareStatus(w, http.StatusNoContent, machine, "")
			return
		}
		var body bytes.Buffer
		_, _ = body.ReadFrom(r.Body)
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("hijack the exchange: %v", err)
			return
		}
		_ = conn.Close()
	})
	home := t.TempDir()
	card := rpc.PairingCard{Origin: peer.URL, MachineID: machine, PublicKeyPin: hex.EncodeToString(pin[:])}
	remotes := NewRemotes(config.Config{Home: home, TLSCAFile: files.cert}, nil)
	_, err := remotes.PairDevice(t.Context(), "work", card, "test-only-grant", "workstation")
	if err == nil || !strings.Contains(err.Error(), "pairing exchange outcome is unknown") {
		t.Fatalf("a lost exchange reply = %v, want an unknown outcome", err)
	}
	requireRelayTraffic(t, traffic, relayRequest{uri: rpc.MachineIdentityPath}, relayRequest{uri: rpc.MachineExchangePath})
	if _, statErr := os.Stat(filepath.Join(home, "devices")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("an unknown outcome stored a credential: %v", statErr)
	}
	if _, specErr := remotes.Spec("work"); specErr == nil {
		t.Fatal("an unknown outcome published the endpoint")
	}
}

func TestPairingRefusesAnotherMachineProtocolVersion(t *testing.T) {
	files := writeRelayFiles(t)
	pin := sha256.Sum256(files.pair.Leaf.RawSubjectPublicKeyInfo)
	machine := strings.Repeat("1", 64)
	paired := rpc.MachineReply{Version: 2, MachineID: machine, Credential: strings.Repeat("A", 43), Device: &rpc.PairedDevice{ID: "d1", Label: "workstation"}}
	peer, traffic := startRelayServer(t, files, tls.VersionTLS13, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == rpc.MachineIdentityPath {
			bareStatus(w, http.StatusNoContent, machine, "")
			return
		}
		if err := rpc.WriteMachineFrame(w, paired); err != nil {
			t.Errorf("write the exchange reply: %v", err)
		}
	})
	home := t.TempDir()
	card := rpc.PairingCard{Origin: peer.URL, MachineID: machine, PublicKeyPin: hex.EncodeToString(pin[:])}
	remotes := NewRemotes(config.Config{Home: home, TLSCAFile: files.cert}, nil)
	_, err := remotes.PairDevice(t.Context(), "work", card, "test-only-grant", "workstation")
	if err == nil || err.Error() != "unsupported daemon machine protocol; update the daemon" {
		t.Fatalf("exchange reply of machine protocol 2 = %v, want the unsupported protocol error", err)
	}
	requireRelayTraffic(t, traffic, relayRequest{uri: rpc.MachineIdentityPath}, relayRequest{uri: rpc.MachineExchangePath})
	if _, statErr := os.Stat(filepath.Join(home, "devices")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("an unsupported reply stored a credential: %v", statErr)
	}
	if _, specErr := remotes.Spec("work"); specErr == nil {
		t.Fatal("an unsupported reply published the endpoint")
	}
}
