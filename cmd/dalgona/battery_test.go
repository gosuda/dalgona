package main

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func TestWebPairingReusesALocalSession(t *testing.T) {
	home := t.TempDir()
	local := client.Local(home, client.Backend{})
	pairing, err := pairingSession(local, home)
	if err != nil || pairing != local {
		t.Fatalf("pairing session for a local web session = %p, %v; want the same session %p", pairing, err, local)
	}
	remote := client.Remote(nil, "box")
	pairing, err = pairingSession(remote, home)
	if err != nil {
		t.Fatalf("pairing session for a remote web session: %v", err)
	}
	defer func() { _ = pairing.Close() }()
	if pairing == remote || pairing.Endpoint() != (client.Endpoint{Home: home}) {
		t.Fatalf("pairing session for a remote web session has endpoint %+v, want a new local session for %s", pairing.Endpoint(), home)
	}
}
