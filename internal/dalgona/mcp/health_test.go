package mcp

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestClientPingHealthAndReconnectHTTP(t *testing.T) {
	var initCount atomic.Int32
	var pingCount atomic.Int32
	server := newHealthHTTPServer(t, &initCount, &pingCount)

	cfg := Config{Name: "demo", URL: server.URL}
	client, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	if err := client.Ping(t.Context()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	assertHealthyStatus(t, "Health", client.Health(t.Context()))
	if err := client.Reconnect(t.Context()); err != nil {
		t.Fatalf("Reconnect: %v", err)
	}
	if initCount.Load() != 2 || pingCount.Load() != 2 {
		t.Fatalf("init=%d ping=%d, want 2 and 2", initCount.Load(), pingCount.Load())
	}
	assertHealthyStatus(t, "CheckHealth", CheckHealth(t.Context(), cfg))
}

func assertHealthyStatus(t *testing.T, label string, st HealthStatus) {
	t.Helper()
	if !st.Healthy || st.Error != "" {
		t.Fatalf("%s = %+v, want healthy", label, st)
	}
}

func newHealthHTTPServer(t *testing.T, initCount, pingCount *atomic.Int32) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handleHealthHTTPRequest(w, r, initCount, pingCount)
	}))
	t.Cleanup(server.Close)
	return server
}

func handleHealthHTTPRequest(w http.ResponseWriter, r *http.Request, initCount, pingCount *atomic.Int32) {
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var req struct {
		ID     jsontext.Value `json:"id"`
		Method string         `json:"method"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.Method == "notifications/initialized" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	writeHealthHTTPReply(w, req.Method, string(req.ID), initCount, pingCount)
}

func writeHealthHTTPReply(w http.ResponseWriter, method, id string, initCount, pingCount *atomic.Int32) {
	switch method {
	case "initialize":
		initCount.Add(1)
		w.Header().Set("Mcp-Session-Id", "sess-1")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + id + `,"result":{"protocolVersion":"` + protocolVersion + `","capabilities":{}}}`))
	case "ping":
		pingCount.Add(1)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + id + `,"result":{}}`))
	default:
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + id + `,"error":{"code":-32601,"message":"Method not found"}}`))
	}
}

func TestClientHealthTreatsPingMethodNotFoundAsAlive(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			ID     jsontext.Value `json:"id"`
			Method string         `json:"method"`
		}
		_ = json.Unmarshal(raw, &req)
		if req.Method == "notifications/initialized" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if req.Method == "initialize" {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"protocolVersion":"` + protocolVersion + `","capabilities":{}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"error":{"code":-32601,"message":"Method not found"}}`))
	}))
	t.Cleanup(server.Close)

	probe := CheckHealth(t.Context(), Config{Name: "minimal", URL: server.URL})
	if !probe.Healthy {
		t.Fatalf("CheckHealth minimal server = %+v, want healthy", probe)
	}
}
