package webfetch

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/tool"
)

type siteTransport struct {
	target *url.URL
	client http.RoundTripper
}

func (s siteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	local := req.Clone(req.Context())
	local.Host = req.URL.Host
	local.URL.Host = s.target.Host
	local.URL.Scheme = s.target.Scheme
	return s.client.RoundTrip(local)
}

func TestOfficialRoutes(t *testing.T) {
	for original, want := range map[string]string{
		"github.com/o/r/blob/main/file.go":             "raw.githubusercontent.com/o/r/main/file.go",
		"arxiv.org/abs/1706.03762":                     "export.arxiv.org/api/query?id_list=1706.03762",
		"en.wikipedia.org/wiki/Computer":               "en.wikipedia.org/api/rest_v1/page/mobile-html/Computer",
		"github.com/o/r/blob/main/file.go?ref=private": "github.com/o/r/blob/main/file.go?ref=private",
		"notgithub.com/o/r/blob/main/file.go":          "notgithub.com/o/r/blob/main/file.go",
	} {
		t.Run(original, func(t *testing.T) { checkRoute(t, original, want) })
	}
}

func checkRoute(t *testing.T, original, want string) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			if r.Host+r.RequestURI != want {
				t.Errorf("first request %s%s, want %s", r.Host, r.RequestURI, want)
			}
			if want != original {
				http.NotFound(w, r)
				return
			}
		}
		if r.Host+r.RequestURI != original {
			t.Error("did not return to original")
		}
		_, _ = fmt.Fprint(w, "article")
	}))
	defer srv.Close()
	client := newLoopbackClient()
	client.Transport = siteTransport{target: articleURL(t, srv.URL), client: client.Transport}
	fetch := &Tool{allow: publicAddrs, client: client}
	result, err := fetch.Run(t.Context(), tool.Call{Args: []byte(fmt.Sprintf(`{"url":"https://%s"}`, original))}, tool.Env{})
	if err != nil {
		t.Fatal(err)
	}
	requireFetchOutput(t, result, "article")
}

func TestDNSRebindingRedirect(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		http.Redirect(w, r, "/next", http.StatusFound)
	}))
	defer srv.Close()
	resolver := func(context.Context, string) ([]net.IPAddr, error) {
		ip := "127.0.0.1"
		if calls.Add(1) > 1 {
			ip = "127.0.0.2"
		}
		return []net.IPAddr{{IP: net.ParseIP(ip)}}, nil
	}
	allow := func(ip net.IP) bool { return ip.Equal(net.ParseIP("127.0.0.1")) }
	client := newClient(allow)
	client.Transport.(*http.Transport).DialContext = guardedResolver(allow, resolver)
	target := strings.Replace(srv.URL, "127.0.0.1", "public.test", 1)
	got, err := (&Tool{client: client, allow: allow}).execute(t.Context(), arguments{url: target, maxBytes: 100})
	if err != nil || got.OK || calls.Load() != 2 || !strings.Contains(string(got.Output), "blocked") {
		t.Fatalf("lookups %d: %s %v", calls.Load(), got.Output, err)
	}
}
