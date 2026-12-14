package webui

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
)

const (
	pairingMachine    = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	pairingCredential = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopq"
	exchangeFrame     = "\x00\x21" + `{"version":1,"action":"exchange"}`
)

type pairingStub struct {
	dials    atomic.Int32
	requests chan rpc.MachineRequest
}

func (p *pairingStub) dial(context.Context) (net.Conn, error) {
	p.dials.Add(1)
	web, daemon := net.Pipe()
	go func() {
		defer func() { _ = daemon.Close() }()
		var preface [1]byte
		var req rpc.MachineRequest
		if _, err := io.ReadFull(daemon, preface[:]); err != nil {
			return
		}
		if err := rpc.ReadMachineFrame(daemon, rpc.MachineFrameLimit, &req); err != nil {
			return
		}
		p.requests <- req
		_ = rpc.WriteMachineFrame(daemon, rpc.MachineReply{Version: 1, MachineID: pairingMachine, Credential: pairingCredential})
	}()
	return web, nil
}

func frame(body string) string {
	return string([]byte{byte(len(body) >> 8), byte(len(body))}) + body //nolint:gosec // G115: test frame bodies stay below 64 KiB
}

func sizedFrame(size int) string {
	const head, tail = `{"version":1,"action":"exchange","credential":"`, `"}`
	return frame(head + strings.Repeat("c", size-len(head)-len(tail)) + tail)
}

type pairingCase struct {
	name   string
	method string
	target string
	header http.Header
	body   string
	status int
}

func (c pairingCase) send(t *testing.T, client *http.Client, base string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), c.method, base+c.target, strings.NewReader(c.body))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header = c.header.Clone()
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func deviceHeader(authorization []string, machine ...string) http.Header {
	return http.Header{"Authorization": authorization, rpc.MachineIDHeader: machine}
}

func rejectedPairingCases() []pairingCase {
	octet := http.Header{"Content-Type": {"application/octet-stream"}}
	withOrigin := func(h http.Header) http.Header {
		h = h.Clone()
		h.Set("Origin", "https://example.test")
		return h
	}
	bearer := []string{"Bearer " + pairingCredential}
	admitted := deviceHeader(bearer, pairingMachine)
	cases := []pairingCase{
		{"the identity route refuses a query", http.MethodGet, rpc.MachineIdentityPath + "?probe=1", nil, "", 400},
		{"the identity route refuses a browser origin", http.MethodGet, rpc.MachineIdentityPath, withOrigin(http.Header{}), "", 400},
		{"the exchange route refuses a query", http.MethodPost, rpc.MachineExchangePath + "?token=" + pairingCredential, octet, exchangeFrame, 400},
		{"the exchange route refuses a browser origin", http.MethodPost, rpc.MachineExchangePath, withOrigin(octet), exchangeFrame, 400},
		{"the exchange route refuses a JSON content type", http.MethodPost, rpc.MachineExchangePath, http.Header{"Content-Type": {"application/json"}}, exchangeFrame, 415},
		{"the exchange route refuses a missing content type", http.MethodPost, rpc.MachineExchangePath, nil, exchangeFrame, 415},
		{"the exchange route refuses an empty body", http.MethodPost, rpc.MachineExchangePath, octet, "", 400},
		{"the exchange route refuses a zero-length frame", http.MethodPost, rpc.MachineExchangePath, octet, "\x00\x00", 400},
		{"the exchange route refuses a 1025 byte frame body", http.MethodPost, rpc.MachineExchangePath, octet, sizedFrame(1025), 400},
		{"the exchange route refuses a byte after the frame", http.MethodPost, rpc.MachineExchangePath, octet, exchangeFrame + "\n", 400},
		{"the exchange route refuses a second frame", http.MethodPost, rpc.MachineExchangePath, octet, exchangeFrame + exchangeFrame, 400},
		{"the exchange route refuses version 2", http.MethodPost, rpc.MachineExchangePath, octet, "\x00\x21" + `{"version":2,"action":"exchange"}`, 400},
		{"the exchange route refuses an unknown member", http.MethodPost, rpc.MachineExchangePath, octet, "\x00\x29" + `{"version":1,"action":"exchange","x":true}`, 400},
		{"the device route refuses the query-token fallback", http.MethodGet, rpc.MachineDevicePath + "?token=" + pairingCredential, deviceHeader(nil, pairingMachine), "", 400},
		{"the device route refuses a query beside the header", http.MethodGet, rpc.MachineDevicePath + "?token=" + pairingCredential, admitted, "", 400},
		{"the device route refuses an empty query", http.MethodGet, rpc.MachineDevicePath + "?", admitted, "", 400},
		{"the device route refuses a browser origin", http.MethodGet, rpc.MachineDevicePath, withOrigin(admitted), "", 400},
		{"the device route refuses two authorization headers", http.MethodGet, rpc.MachineDevicePath, deviceHeader([]string{bearer[0], bearer[0]}, pairingMachine), "", 401},
		{"the device route refuses a basic credential", http.MethodGet, rpc.MachineDevicePath, deviceHeader([]string{"Basic " + pairingCredential}, pairingMachine), "", 401},
		{"the device route refuses a 42 character credential", http.MethodGet, rpc.MachineDevicePath, deviceHeader([]string{"Bearer " + pairingCredential[1:]}, pairingMachine), "", 401},
		{"the device route refuses a 44 character credential", http.MethodGet, rpc.MachineDevicePath, deviceHeader([]string{"Bearer " + pairingCredential + "r"}, pairingMachine), "", 401},
		{"the device route refuses a missing machine identity", http.MethodGet, rpc.MachineDevicePath, deviceHeader(bearer), "", 401},
		{"the device route refuses two machine identities", http.MethodGet, rpc.MachineDevicePath, deviceHeader(bearer, pairingMachine, pairingMachine), "", 401},
		{"the device route refuses a 63 character machine identity", http.MethodGet, rpc.MachineDevicePath, deviceHeader(bearer, pairingMachine[1:]), "", 401},
	}
	for _, action := range []string{"identity", "ssh", "grant", "admit", "devices", "revoke"} {
		cases = append(cases, pairingCase{
			"the exchange route refuses the " + action + " action", http.MethodPost, rpc.MachineExchangePath, octet,
			frame(`{"version":1,"action":"` + action + `"}`), 400,
		})
	}
	return cases
}

func startPairing(t *testing.T, stub *pairingStub) (*running, *http.Client) {
	t.Helper()
	certFile, keyFile, pool := writeSelfSigned(t)
	r := start(t, Config{Listen: "127.0.0.1:0", CertFile: certFile, KeyFile: keyFile, PairingDial: stub.dial}, builtSite(), refuseDial)
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13}}
	t.Cleanup(transport.CloseIdleConnections)
	return r, &http.Client{Transport: transport}
}

func TestPairingRoutesRefuseWithoutDialingTheDaemon(t *testing.T) {
	stub := &pairingStub{requests: make(chan rpc.MachineRequest, 1)}
	r, client := startPairing(t, stub)
	for _, c := range rejectedPairingCases() {
		t.Run(c.name, func(t *testing.T) {
			resp := c.send(t, client, r.base)
			if resp.StatusCode != c.status {
				t.Fatalf("status %d, want %d", resp.StatusCode, c.status)
			}
			if got := resp.Header.Get("Cache-Control"); got != "no-store" {
				t.Fatalf("Cache-Control %q, want no-store", got)
			}
			if got := stub.dials.Load(); got != 0 {
				t.Fatalf("the daemon was dialed %d times for a refused request", got)
			}
		})
	}
}

func TestPairingExchangeForwardsOneFrameOf1024Bytes(t *testing.T) {
	stub := &pairingStub{requests: make(chan rpc.MachineRequest, 1)}
	r, client := startPairing(t, stub)
	c := pairingCase{
		method: http.MethodPost, target: rpc.MachineExchangePath,
		header: http.Header{"Content-Type": {"application/octet-stream"}}, body: sizedFrame(1024),
	}
	resp := c.send(t, client, r.base)
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d, read %v; want 200", resp.StatusCode, err)
	}
	want := rpc.MachineRequest{Version: 1, Action: "exchange", Credential: strings.Repeat("c", 1024-49)}
	if got := <-stub.requests; got != want {
		t.Fatalf("daemon received action %q version %d credential length %d", got.Action, got.Version, len(got.Credential))
	}
	reply := `{"version":1,"machineId":"` + pairingMachine + `","credential":"` + pairingCredential + `"}`
	if string(body) != "\x00\x97"+reply {
		t.Fatalf("exchange reply %q, want one frame holding %q", body, reply)
	}
	if got := stub.dials.Load(); got != 1 {
		t.Fatalf("the daemon was dialed %d times, want 1", got)
	}
}

func TestPairingRoutesAreAbsentWithoutTLS(t *testing.T) {
	stub := &pairingStub{requests: make(chan rpc.MachineRequest, 1)}
	r := start(t, Config{Listen: "127.0.0.1:0", PairingDial: stub.dial}, builtSite(), refuseDial)
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	cases := []pairingCase{
		{"identity", http.MethodGet, rpc.MachineIdentityPath, nil, "", 404},
		{"exchange", http.MethodPost, rpc.MachineExchangePath, http.Header{"Content-Type": {"application/octet-stream"}}, exchangeFrame, 404},
		{"device challenge", http.MethodGet, rpc.MachineDevicePath, nil, "", 404},
		{"device admission", http.MethodGet, rpc.MachineDevicePath, deviceHeader([]string{"Bearer " + pairingCredential}, pairingMachine), "", 404},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if resp := c.send(t, client, r.base); resp.StatusCode != c.status {
				t.Fatalf("status %d, want %d", resp.StatusCode, c.status)
			}
			if got := stub.dials.Load(); got != 0 {
				t.Fatalf("the daemon was dialed %d times over plain HTTP", got)
			}
		})
	}
}

func connectPairingTLS(t *testing.T, dial Dialer) *tls.Conn {
	t.Helper()
	certFile, keyFile, pool := writeSelfSigned(t)
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		t.Fatalf("load key pair: %v", err)
	}
	pages, err := pageHandler(builtSite())
	if err != nil {
		t.Fatalf("page handler: %v", err)
	}
	listener := &memListener{conns: make(chan net.Conn, 1), done: make(chan struct{})}
	s := &server{dial: refuseDial, pairingDial: dial, pairingSlots: make(chan struct{}, maxPairingRequests), log: io.Discard}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.run(ctx, listener, pages) }()
	near, far := net.Pipe()
	listener.conns <- tls.Server(far, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13})
	client := tls.Client(near, &tls.Config{RootCAs: pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS13})
	t.Cleanup(func() {
		_ = client.Close()
		cancel()
		if err := <-done; err != nil {
			t.Errorf("run after cancel: %v", err)
		}
	})
	return client
}

func TestPairingExchangeIsBoundedInTime(t *testing.T) {
	const head = "POST /pairing/v1/exchange HTTP/1.1\r\nHost: dalgona\r\nContent-Type: application/octet-stream\r\nContent-Length: 35\r\n\r\n"
	silentDial := func(context.Context) (net.Conn, error) {
		web, _ := net.Pipe()
		return web, nil
	}
	stalledDial := func(ctx context.Context) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	cases := []struct {
		name    string
		dial    Dialer
		request string
		status  int
	}{
		{"a stalled request body ends after 5 seconds", refuseDial, head + exchangeFrame[:34], 400},
		{"a silent daemon ends the exchange after 5 seconds", silentDial, head + exchangeFrame, 502},
		{"a stalled daemon dial ends the exchange after 5 seconds", stalledDial, head + exchangeFrame, 502},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { requireEndsAfterFiveSeconds(t, c.dial, c.request, c.status) })
		})
	}
}

func requireEndsAfterFiveSeconds(t *testing.T, dial Dialer, request string, status int) {
	t.Helper()
	client := connectPairingTLS(t, dial)
	begin := time.Now()
	if _, err := io.WriteString(client, request); err != nil {
		t.Fatalf("write request: %v", err)
	}
	reader := bufio.NewReader(client)
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	took := time.Since(begin)
	_ = resp.Body.Close()
	if resp.StatusCode != status || took != 5*time.Second {
		t.Fatalf("status %d after %v, want %d after 5s", resp.StatusCode, took, status)
	}
	if resp.Close {
		_, _ = io.Copy(io.Discard, reader)
	}
}
