package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/mcp"
)

type mcpAuthRig struct {
	*authRig
	token    *scriptedToken
	resource string
	port     int
	clock    *shiftedClock
}

func newMCPAuthRig(t *testing.T, reply string) *mcpAuthRig {
	t.Helper()
	token := newScriptedToken(reply)
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	document := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, body)
		}
	}
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", document(fmt.Sprintf(`{"resource":%q,"authorization_servers":[%q]}`, server.URL+"/mcp", server.URL)))
	mux.HandleFunc("/.well-known/oauth-authorization-server", document(fmt.Sprintf(
		`{"issuer":%q,"code_challenge_methods_supported":["S256"],"authorization_endpoint":%q,"token_endpoint":%q}`,
		server.URL, server.URL+"/authorize", server.URL+"/token")))
	mux.HandleFunc("/token", token.serve)
	r := &mcpAuthRig{authRig: newAuthRig(t, true, nil), token: token, resource: server.URL + "/mcp", port: freePort(t)}
	settings := fmt.Sprintf("[mcp_servers.docs]\nurl = %q\noauth = true\noauth_client_id = \"docs-client\"\noauth_callback_port = %d\n", r.resource, r.port)
	if err := os.WriteFile(filepath.Join(r.home, "config.toml"), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	r.clock = r.shiftClock()
	return r
}

func mcpTarget() map[string]any { return map[string]any{"kind": "mcp", "name": "docs"} }

func (r *mcpAuthRig) start(peer *rpc.Conn, flow, mode string) (rpc.AuthStatus, *url.URL) {
	r.t.Helper()
	var started rpc.AuthStatus
	authOK(r.t, peer, "dalgona/auth/start", map[string]any{"target": mcpTarget(), "flow": flow, "callbackMode": mode}, &started)
	if started.State != "waiting" || started.Challenge == nil || started.Target.Kind != "mcp" || started.Target.Name != "docs" {
		r.t.Fatalf("MCP %s start = %+v, want a waiting challenge for the docs server", flow, started)
	}
	advertised, err := url.Parse(started.Challenge.AuthorizationURL)
	if err != nil {
		r.t.Fatal(err)
	}
	want := url.Values{
		"redirect_uri": {"http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(r.port)) + "/callback"},
		"resource":     {r.resource}, "client_id": {"docs-client"}, "code_challenge_method": {"S256"},
	}
	for key, value := range want {
		if got := advertised.Query().Get(key); got != value[0] {
			r.t.Fatalf("MCP authorization request has %s %q, want %q", key, got, value[0])
		}
	}
	return started, advertised
}

func (r *mcpAuthRig) signedIn(peer *rpc.Conn) bool {
	r.t.Helper()
	var listed rpc.AuthProvidersResponse
	authOK(r.t, peer, "dalgona/auth/providers", map[string]any{}, &listed)
	for _, target := range listed.Targets {
		if target.Target.Kind == "mcp" && target.Target.Name == "docs" {
			return target.SignedIn
		}
	}
	r.t.Fatal("dalgona/auth/providers lists no MCP docs target")
	return false
}

func (r *mcpAuthRig) requireSignedOut(peer *rpc.Conn) {
	r.t.Helper()
	requireNoCredential(r.t, r.home, mcp.CredentialKey("docs"))
	if _, err := mcp.ReadRegistration(r.home, "docs"); err == nil {
		r.t.Fatal("a login that did not succeed wrote an MCP registration")
	}
	if r.signedIn(peer) {
		r.t.Fatal("the MCP descriptor reports signedIn after a login that did not succeed")
	}
}

func (r *mcpAuthRig) exchangedCode() string {
	select {
	case code := <-r.token.codes:
		return code
	default:
		return ""
	}
}

func callback(t *testing.T, redirect, code, state string) int {
	t.Helper()
	client := &http.Client{Timeout: 10 * time.Second}
	response, err := client.Get(redirect + "?code=" + url.QueryEscape(code) + "&state=" + url.QueryEscape(state))
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	return response.StatusCode
}

func TestNativeMCPBrowserCallbackLoginStoresTheBoundCredential(t *testing.T) {
	r := newMCPAuthRig(t, tokenGranted)
	peer, other := r.connect(), r.connect()
	if r.signedIn(peer) {
		t.Fatal("the MCP descriptor reports signedIn before any login")
	}
	started, advertised := r.start(peer, "browserCallback", "backendLoopback")
	redirect, state := advertised.Query().Get("redirect_uri"), advertised.Query().Get("state")
	_ = authRefused(t, other, "dalgona/auth/start", map[string]any{"target": mcpTarget(), "flow": "manualCode", "callbackMode": "manualPaste"}, rpc.ErrorBusy)
	r.requireForgedCallbackIgnored(peer, started.TransactionID, redirect)
	if status := callback(t, redirect, "good", state); status != http.StatusOK {
		t.Fatalf("the provider callback got status %d, want 200", status)
	}
	requireFinalState(t, peer, started.TransactionID, "succeeded")
	if code := r.exchangedCode(); code != "good" {
		t.Fatalf("token endpoint exchanged code %q, want good", code)
	}
	r.requireBoundCredential()
	if !r.signedIn(peer) {
		t.Fatal("the MCP descriptor does not report signedIn after a successful login")
	}
	var out struct {
		SignedIn *bool `json:"signedIn"`
	}
	authOK(t, peer, "dalgona/auth/logout", map[string]any{"target": mcpTarget()}, &out)
	if out.SignedIn == nil || *out.SignedIn || r.signedIn(peer) {
		t.Fatalf("MCP logout = %+v, want signedIn false in the result and the descriptor", out)
	}
}

func (r *mcpAuthRig) requireForgedCallbackIgnored(peer *rpc.Conn, transactionID, redirect string) {
	r.t.Helper()
	if status := callback(r.t, redirect, "stolen", "forged-state"); status != http.StatusBadRequest {
		r.t.Fatalf("a callback with a forged state got status %d, want 400", status)
	}
	var waiting rpc.AuthStatus
	authOK(r.t, peer, "dalgona/auth/status", map[string]any{"transactionId": transactionID}, &waiting)
	if waiting.State != "waiting" || r.exchangedCode() != "" {
		r.t.Fatalf("after a forged callback the login is %s; want it waiting with the token endpoint unreached", waiting.State)
	}
}

func (r *mcpAuthRig) requireBoundCredential() {
	r.t.Helper()
	credential, saved := storedCredential(r.t, r.home, "mcp-docs")
	want := auth.Credential{Type: "oauth", Access: scriptedAccess, Refresh: "scripted-refresh", Account: r.resource, Expires: credential.Expires}
	if !saved || credential != want || credential.Expires == "" {
		r.t.Fatalf("stored MCP credential saved=%v type %q account %q, want the scripted OAuth token bound to %s", saved, credential.Type, credential.Account, r.resource)
	}
	issuer := strings.TrimSuffix(r.resource, "/mcp")
	registration, err := mcp.ReadRegistration(r.home, "docs")
	if err != nil {
		r.t.Fatal(err)
	}
	got := [4]string{registration.Resource, registration.Issuer, registration.ClientID, registration.TokenEndpoint}
	if got != [4]string{r.resource, issuer, "docs-client", issuer + "/token"} {
		r.t.Fatalf("registration = %+v; want resource %s, issuer %s and client docs-client", registration, r.resource, issuer)
	}
}

func TestNativeMCPManualCodeFailuresEndWithoutACredential(t *testing.T) {
	for _, test := range failedLogins(2 * time.Minute) {
		t.Run(test.name, func(t *testing.T) {
			r := newMCPAuthRig(t, test.reply)
			peer := r.connect()
			started, advertised := r.start(peer, "manualCode", "manualPaste")
			redirect := advertised.Query().Get("redirect_uri")
			_ = authRefused(t, peer, "dalgona/auth/submit", map[string]any{
				"transactionId": started.TransactionID, "response": map[string]any{"kind": "redirectUrl", "value": redirect + "?code=good&state=forged-state"},
			}, rpc.ErrorInvalidParams)
			if code := r.exchangedCode(); code != "" {
				t.Fatalf("a redirect with a forged state reached the token endpoint with code %q", code)
			}
			r.clock.ahead.Store(int64(test.past))
			submitRedirect(t, peer, started.TransactionID, grantedRedirect(t, started.Challenge.AuthorizationURL, "good"))
			requireFinalState(t, peer, started.TransactionID, test.state)
			r.requireSignedOut(peer)
		})
	}
}

func TestNativeMCPLoginCancelClosesTheCallbackListener(t *testing.T) {
	r := newMCPAuthRig(t, tokenGranted)
	peer := r.connect()
	started, advertised := r.start(peer, "browserCallback", "backendLoopback")
	var cancelled struct {
		Status string `json:"status"`
	}
	authOK(t, peer, "dalgona/auth/cancel", map[string]any{"transactionId": started.TransactionID}, &cancelled)
	if cancelled.Status != "cancelled" {
		t.Fatalf("cancel = %q, want cancelled", cancelled.Status)
	}
	requireFinalState(t, peer, started.TransactionID, "cancelled")
	requireCallbackPortReleased(t, net.JoinHostPort("127.0.0.1", strconv.Itoa(r.port)))
	if code := r.exchangedCode(); code != "" {
		t.Fatalf("a cancelled MCP login exchanged code %q", code)
	}
	r.requireSignedOut(peer)
	again, readvertised := r.start(peer, "browserCallback", "backendLoopback")
	if again.TransactionID == started.TransactionID || readvertised.Query().Get("state") == advertised.Query().Get("state") {
		t.Fatal("a login after a cancel reused the cancelled transaction or its state")
	}
}
