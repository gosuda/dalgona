package main

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
)

func TestNativeAuthRefusesAFifthLiveLoginOnOneConnection(t *testing.T) {
	r := newAuthRig(t, false, nil)
	peer, other := r.connect(), r.connect()
	start := func(id string) map[string]any { return map[string]any{"target": providerTarget(id), "flow": "apiKey"} }
	var first rpc.AuthStatus
	authOK(t, peer, "dalgona/auth/start", start("openai"), &first)
	for _, id := range []string{"openrouter", "sandbox0", "sprites"} {
		authOK(t, peer, "dalgona/auth/start", start(id), nil)
	}
	_ = authRefused(t, peer, "dalgona/auth/start", start("cloudflare"), rpc.ErrorLimitExceeded)
	authOK(t, other, "dalgona/auth/start", start("google"), nil)
	authOK(t, peer, "dalgona/auth/cancel", map[string]any{"transactionId": first.TransactionID}, nil)
	var fifth rpc.AuthStatus
	authOK(t, peer, "dalgona/auth/start", start("cloudflare"), &fifth)
	if fifth.State != "awaitingInput" {
		t.Fatalf("start after a cancel = %+v, want awaitingInput", fifth)
	}
}

func TestNativeAPIKeyInputExpiresAfterItsWindow(t *testing.T) {
	window := rpcserver.AuthWindow(rpc.AuthFlowAPIKey)
	if window != 2*time.Minute {
		t.Fatalf("API-key window = %s, want 2m0s", window)
	}
	r := newAuthRigWithWindows(t, false, nil, map[string]time.Duration{rpc.AuthFlowAPIKey: 300 * time.Millisecond})
	peer := r.connect()
	var started rpc.AuthStatus
	authOK(t, peer, "dalgona/auth/start", map[string]any{"target": providerTarget("sandbox0"), "flow": "apiKey"}, &started)
	if started.State != "awaitingInput" {
		t.Fatalf("API-key start = %+v, want awaitingInput", started)
	}
	expired := awaitAuthState(t, peer, started.TransactionID, "expired")
	if expired.Challenge != nil {
		t.Fatalf("expired status = %+v, want no challenge", expired)
	}
	_ = authRefused(t, peer, "dalgona/auth/submit", map[string]any{
		"transactionId": started.TransactionID, "response": map[string]any{"kind": "apiKey", "value": "late-key"},
	}, rpc.ErrorExpired)
	requireNoCredential(t, r.home, "sandbox0")
}

type loginNotices chan rpc.AuthCompletedNotification

func (n loginNotices) Notification(method string, params jsontext.Value) {
	if method != rpc.MethodAuthCompleted {
		return
	}
	var notice rpc.AuthCompletedNotification
	if err := json.Unmarshal(params, &notice); err == nil {
		n <- notice
	}
}

func (loginNotices) Request(context.Context, string, jsontext.Value) (any, error) {
	return nil, errors.New("this client answers no server requests")
}

func TestNativeProviderLoginSuccessNotifiesItsConnection(t *testing.T) {
	r := newAuthRig(t, false, nil)
	notices, others := make(loginNotices, 4), make(loginNotices, 4)
	peer, _ := r.connectWith(notices), r.connectWith(others)
	var started rpc.AuthStatus
	authOK(t, peer, "dalgona/auth/start", map[string]any{"target": providerTarget("sandbox0"), "flow": "apiKey"}, &started)
	select {
	case notice := <-notices:
		t.Fatalf("login notice %+v arrived before any credential was saved", notice)
	case <-time.After(100 * time.Millisecond):
	}
	authOK(t, peer, "dalgona/auth/submit", map[string]any{
		"transactionId": started.TransactionID, "response": map[string]any{"kind": "apiKey", "value": "sb0-key"},
	}, &started)
	select {
	case notice := <-notices:
		want := rpc.AuthCompletedNotification{
			TransactionID: started.TransactionID,
			Target:        rpc.AuthTarget{Kind: rpc.AuthKindProvider, ID: "sandbox0"},
			Provider:      "sandbox0",
			State:         rpc.AuthStateSucceeded,
			Success:       true,
		}
		if notice != want {
			t.Fatalf("login notice = %+v, want %+v", notice, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no dalgona/auth/completed notification after a successful API-key login")
	}
	select {
	case notice := <-others:
		t.Fatalf("another connection received the login notice %+v", notice)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestNativeAuthConnectionCloseStopsWorkersAndListeners(t *testing.T) {
	var pollStarts atomic.Int32
	deviceServer, _ := countingServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/device" {
			_, _ = io.WriteString(w, `{"device_code":"device","user_code":"WXYZ-1234","verification_uri":"https://example.test/device","interval":1}`)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"authorization_pending"}`)
	})
	trackDevicePollStarts(t, deviceServer.URL, &pollStarts)
	port := freePort(t)
	r := newAuthRig(t, true, map[string]oauth.Provider{
		"copilot": {ID: "copilot", ClientID: "client", DeviceURL: deviceServer.URL + "/device", TokenURL: deviceServer.URL + "/token"},
		"chatgpt": {
			ID: "chatgpt", AuthorizeURL: "https://example.test/authorize", TokenURL: deviceServer.URL + "/token", ClientID: "client",
			RedirectHost: "127.0.0.1", RedirectPort: port, RedirectPath: "/auth/callback",
		},
	})
	peer, other := r.connect(), r.connect()
	device := map[string]any{"target": providerTarget("copilot"), "flow": "deviceCode", "callbackMode": "device"}
	authOK(t, peer, "dalgona/auth/start", device, nil)
	authOK(t, peer, "dalgona/auth/start", map[string]any{"target": providerTarget("chatgpt"), "flow": "browserCallback", "callbackMode": "backendLoopback"}, nil)
	waitForPolls(t, &pollStarts, 1)
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	if listener, err := net.Listen("tcp", address); err == nil {
		_ = listener.Close()
		t.Fatal("the browser-callback login holds no callback listener before the connection closes")
	}
	_ = authRefused(t, other, "dalgona/auth/start", device, rpc.ErrorBusy)
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	requireCallbackPortReleased(t, address)
	stopped := pollStarts.Load()
	time.Sleep(2500 * time.Millisecond)
	if pollStarts.Load() != stopped {
		t.Fatalf("device polling continued after the connection closed: %d polls, then %d", stopped, pollStarts.Load())
	}
	var restarted rpc.AuthStatus
	authOK(t, other, "dalgona/auth/start", device, &restarted)
	if restarted.State != "waiting" {
		t.Fatalf("start after the owner closed = %+v, want a new waiting login", restarted)
	}
	requireNoCredential(t, r.home, "copilot")
	requireNoCredential(t, r.home, "chatgpt")
}

func requireCallbackPortReleased(t *testing.T, address string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		listener, err := net.Listen("tcp", address)
		if err == nil {
			_ = listener.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("callback listener still holds %s after its login ended: %v", address, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
