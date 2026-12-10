package webfetch

import (
	"encoding/json/jsontext"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/tool"
)

func allowAllIPs(net.IP) bool { return true }

func TestWebSearchJSONAndDomainFilter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "golang json v2" {
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[
			{"title":"Go Docs","url":"https://pkg.go.dev/encoding/json/v2","snippet":"Official docs"},
			{"title":"Other Blog","url":"https://spam.example.com/post","snippet":"Noise"},
			{"title":"Bad Scheme","url":"javascript:alert(1)","snippet":"XSS"}
		]}`))
	}))
	defer srv.Close()

	search := NewSearchWithConfig(srv.URL+"/search", srv.Client(), allowAllIPs)
	res, err := search.Run(t.Context(), tool.Call{
		ID:   "ws1",
		Args: jsontext.Value(`{"query":"golang json v2","limit":5,"allowed_domains":["go.dev"]}`),
	}, tool.Env{})
	if err != nil || !res.OK {
		t.Fatalf("Run = (%+v, %v)", res, err)
	}
	out := string(res.Output)
	if !strings.Contains(out, "[Go Docs](https://pkg.go.dev/encoding/json/v2)") {
		t.Fatalf("output = %q, want Go Docs result", out)
	}
	if strings.Contains(out, "spam.example.com") || strings.Contains(out, "javascript:") {
		t.Fatalf("output leaked filtered result: %q", out)
	}
}

func TestWebSearchHTMLRedirectUnwrap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><body>
			<div class="result">
				<a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Fgo.dev%2Fdoc">Go Documentation</a>
				<a class="result__snippet">Learn Go fast.</a>
			</div>
		</body></html>`))
	}))
	defer srv.Close()

	search := NewSearchWithConfig(srv.URL+"/html/", srv.Client(), allowAllIPs)
	res, err := search.Run(t.Context(), tool.Call{
		ID:   "ws2",
		Args: jsontext.Value(`{"query":"go docs"}`),
	}, tool.Env{})
	if err != nil || !res.OK {
		t.Fatalf("Run = (%+v, %v)", res, err)
	}
	out := string(res.Output)
	if !strings.Contains(out, "[Go Documentation](https://go.dev/doc)") || !strings.Contains(out, "Learn Go fast.") {
		t.Fatalf("HTML search output = %q", out)
	}
}

func TestWebSearchBlocksLoopbackEndpointByDefault(t *testing.T) {
	search := NewSearchWithConfig("http://127.0.0.1:9999/search", nil, nil)
	_, err := search.Run(t.Context(), tool.Call{
		ID:   "ws3",
		Args: jsontext.Value(`{"query":"ssrf"}`),
	}, tool.Env{})
	if err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("loopback endpoint err = %v, want blocked", err)
	}
}
