package daemon

import (
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth/oauth"
	"github.com/gosuda/dalgona/internal/dal/rpc"
)

type failedLogin struct {
	name, reply, state string
	past               time.Duration
}

func failedLogins(window time.Duration) []failedLogin {
	return []failedLogin{
		{name: "provider refusal", reply: tokenDenied, state: "failed"},
		{name: "dropped token connection", reply: tokenDropped, state: "failed"},
		{name: "refusal after the challenge window", reply: tokenExpired, state: "expired", past: window + time.Minute},
	}
}

func TestNativeDeviceLoginFailuresEndWithoutACredential(t *testing.T) {
	for _, test := range failedLogins(15 * time.Minute) {
		t.Run(test.name, func(t *testing.T) {
			token := newScriptedToken(tokenPending)
			server, _ := countingServer(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/device" {
					token.serve(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"device_code":"device","user_code":"WXYZ-1234","verification_uri":"https://example.test/device","interval":1}`)
			})
			r := newAuthRig(t, true, map[string]oauth.Provider{"copilot": {ID: "copilot", ClientID: "client", DeviceURL: server.URL + "/device", TokenURL: server.URL + "/token"}})
			clock := r.shiftClock()
			peer := r.connect()
			var started rpc.AuthStatus
			authOK(t, peer, rpc.MethodAuthStart, map[string]any{"target": providerTarget("copilot"), "flow": "deviceCode", "callbackMode": "device"}, &started)
			if started.State != "waiting" || started.Challenge == nil {
				t.Fatalf("device start = %+v, want a waiting challenge", started)
			}
			clock.ahead.Store(int64(test.past))
			token.reply.Store(test.reply)
			requireFinalState(t, peer, started.TransactionID, test.state)
			requireNoAuthCredential(t, r.home, "copilot")
		})
	}
}

func TestNativeManualCodeFailuresEndWithoutACredential(t *testing.T) {
	for _, test := range failedLogins(2 * time.Minute) {
		t.Run(test.name, func(t *testing.T) {
			token := newScriptedToken(test.reply)
			server, _ := countingServer(t, token.serve)
			r := newAuthRig(t, false, map[string]oauth.Provider{"chatgpt": {
				ID: "chatgpt", AuthorizeURL: "https://example.test/authorize", TokenURL: server.URL + "/token", ClientID: "client",
				RedirectHost: "127.0.0.1", RedirectPort: freePort(t), RedirectPath: "/auth/callback",
			}})
			clock := r.shiftClock()
			peer := r.connect()
			started, redirect := startManualCode(t, peer, providerTarget("chatgpt"))
			clock.ahead.Store(int64(test.past))
			submitRedirect(t, peer, started.TransactionID, redirect)
			requireFinalState(t, peer, started.TransactionID, test.state)
			requireNoAuthCredential(t, r.home, "chatgpt")
			_ = authRefused(t, peer, rpc.MethodAuthSubmit, map[string]any{
				"transactionId": started.TransactionID, "response": map[string]any{"kind": "redirectUrl", "value": redirect},
			}, map[string]rpc.ErrorKind{"failed": rpc.ErrorInvalidParams, "expired": rpc.ErrorExpired}[test.state])
		})
	}
}

func startManualCode(t *testing.T, peer *rpc.Conn, target map[string]any) (rpc.AuthStatus, string) {
	t.Helper()
	var started rpc.AuthStatus
	authOK(t, peer, rpc.MethodAuthStart, map[string]any{"target": target, "flow": "manualCode", "callbackMode": "manualPaste"}, &started)
	if started.State != "waiting" || started.Challenge == nil {
		t.Fatalf("manual start = %+v, want a waiting challenge", started)
	}
	return started, grantedRedirect(t, started.Challenge.AuthorizationURL, "good")
}

func grantedRedirect(t *testing.T, authorizationURL, code string) string {
	t.Helper()
	advertised, err := url.Parse(authorizationURL)
	if err != nil {
		t.Fatal(err)
	}
	query := advertised.Query()
	if query.Get("redirect_uri") == "" || query.Get("state") == "" {
		t.Fatalf("authorization URL %q lacks a redirect or a state", authorizationURL)
	}
	return query.Get("redirect_uri") + "?code=" + code + "&state=" + url.QueryEscape(query.Get("state"))
}

func submitRedirect(t *testing.T, peer *rpc.Conn, transactionID, redirect string) {
	t.Helper()
	var accepted rpc.AuthStatus
	authOK(t, peer, rpc.MethodAuthSubmit, map[string]any{
		"transactionId": transactionID, "response": map[string]any{"kind": "redirectUrl", "value": redirect},
	}, &accepted)
	if accepted.TransactionID != transactionID || accepted.State == "waiting" {
		t.Fatalf("accepted submit = %+v, want the same transaction past the waiting state", accepted)
	}
}
