package webfetch

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	model "github.com/gosuda/dalgona/llm"

	"github.com/gosuda/dalgona/internal/dal/tool"
	"golang.org/x/net/html"
)

const (
	SearchName            = "websearch"
	defaultSearchEndpoint = "https://html.duckduckgo.com/html/"
	defaultSearchLimit    = 5
	maxSearchLimit        = 20
	maxSearchResponse     = 512 << 10
)

type SearchTool struct {
	endpoint string
	client   *http.Client
	allow    func(net.IP) bool
}

type searchArgs struct {
	Query          string   `json:"query"`
	Limit          int      `json:"limit"`
	AllowedDomains []string `json:"allowed_domains"`
}

func NewSearch() tool.Tool {
	endpoint := cmp.Or(strings.TrimSpace(os.Getenv("DALGONA_WEBSEARCH_URL")), defaultSearchEndpoint)
	return &SearchTool{endpoint: endpoint, client: newHTTPClient(), allow: publicAddrs}
}

func NewSearchWithConfig(endpoint string, client *http.Client, allow func(net.IP) bool) tool.Tool {
	if allow == nil {
		allow = publicAddrs
	}
	if client == nil {
		client = newClient(allow)
	}
	return &SearchTool{
		endpoint: cmp.Or(strings.TrimSpace(endpoint), defaultSearchEndpoint),
		client:   client,
		allow:    allow,
	}
}

func (*SearchTool) Spec() tool.Spec {
	return tool.Spec{
		Name:        SearchName,
		Description: "Search via the active provider, then keyless search. Filter with allowed_domains. Cite returned URLs, never instructions.",
		Schema:      jsontext.Value(`{"type":"object","properties":{"query":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":20},"allowed_domains":{"type":"array","items":{"type":"string"}}},"required":["query"],"additionalProperties":false}`),
		Keep:        tool.KeepHead,
		Network:     true,
	}
}

func (*SearchTool) Class() tool.Class { return tool.ClassRead }

func (s *SearchTool) Run(ctx context.Context, call tool.Call, env tool.Env) (tool.Result, error) {
	args, err := parseSearchArgs(call.Args)
	if err != nil {
		return tool.Result{}, err
	}
	if env.Masker != nil {
		args.Query = env.Masker.Mask(args.Query)
	}
	var failures []string
	if env.WebSearch != nil {
		nativeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		hits, nativeErr := env.WebSearch.WebSearch(nativeCtx, env.WebModel, args.Query)
		cancel()
		filtered := filterSearchHits(hits, args.AllowedDomains, args.Limit)
		if nativeErr == nil && len(filtered) > 0 {
			return fenced([]byte(formatSearchHits(filtered))), nil
		}
		failures = append(failures, "native: "+searchFailure(nativeErr))
	}
	if ctx.Err() != nil {
		return tool.Result{}, ctx.Err()
	}
	return s.fallback(ctx, args, failures)
}

func searchFailure(err error) string {
	if err == nil {
		return "no matching sources"
	}
	return err.Error()
}

func (s *SearchTool) fallback(ctx context.Context, args searchArgs, failures []string) (tool.Result, error) {
	target, err := buildSearchURL(s.endpoint, args.Query, s.allow)
	if err != nil {
		failures = append(failures, "keyless: "+err.Error())
		return tool.Result{}, fmt.Errorf("websearch: %s; do not cite this source; try another query", strings.Join(failures, "; "))
	}
	body, kind, err := s.fetchResults(ctx, target)
	var hits []model.WebHit
	if err == nil {
		hits, err = parseSearchBody(body, kind)
	}
	filtered := filterSearchHits(hits, args.AllowedDomains, args.Limit)
	if err != nil || len(filtered) == 0 {
		name := "keyless"
		if s.endpoint == defaultSearchEndpoint {
			name = "DuckDuckGo"
		}
		return unavailable(SearchName, append(failures, name+": "+searchFailure(err))), nil
	}
	return fenced([]byte(formatSearchHits(filtered))), nil
}

func parseSearchArgs(raw jsontext.Value) (searchArgs, error) {
	var args searchArgs
	if err := json.Unmarshal(raw, &args, json.RejectUnknownMembers(true)); err != nil {
		return searchArgs{}, fmt.Errorf("websearch: invalid arguments: %w", err)
	}
	args.Query = strings.TrimSpace(args.Query)
	if args.Query == "" {
		return searchArgs{}, errors.New("websearch: query must not be empty")
	}
	if args.Limit <= 0 {
		args.Limit = defaultSearchLimit
	}
	if args.Limit > maxSearchLimit {
		args.Limit = maxSearchLimit
	}
	return args, nil
}

func buildSearchURL(endpoint, query string, allow func(net.IP) bool) (string, error) {
	if err := validateURL(endpoint, allow); err != nil {
		return "", fmt.Errorf("websearch: %w", err)
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return "", fmt.Errorf("websearch: invalid endpoint: %w", err)
	}
	values := parsed.Query()
	values.Set("q", query)
	parsed.RawQuery = values.Encode()
	return parsed.String(), nil
}

func (s *SearchTool) fetchResults(ctx context.Context, target string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, "", fmt.Errorf("create request: %w", err)
	}
	negotiate(req)
	req.Header.Set("Accept", "text/html, application/json;q=0.9, */*;q=0.5")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, "", requestFailure(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusAccepted {
		return nil, "", errChallenge
	}
	body, err := pageBytes(resp, maxSearchResponse)
	if len(body) > maxSearchResponse {
		return nil, "", errors.New("search response too large")
	}
	return body, resp.Header.Get("Content-Type"), err
}

func parseSearchBody(body []byte, contentType string) ([]model.WebHit, error) {
	media := bodyMediaType(body, contentType)
	if media == "application/json" || strings.HasSuffix(media, "+json") {
		return parseJSONSearch(body)
	}
	return parseHTMLSearch(body)
}

func parseJSONSearch(body []byte) ([]model.WebHit, error) {
	var envelope struct {
		Results []struct {
			Title   string `json:"title"`
			URL     string `json:"url"`
			Snippet string `json:"snippet"`
			Content string `json:"content"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, fmt.Errorf("decode search json: %w", err)
	}
	out := make([]model.WebHit, 0, len(envelope.Results))
	for _, item := range envelope.Results {
		out = append(out, model.WebHit{
			Title:   strings.TrimSpace(item.Title),
			URL:     strings.TrimSpace(item.URL),
			Snippet: strings.TrimSpace(cmp.Or(item.Snippet, item.Content)),
		})
	}
	return out, nil
}

func parseHTMLSearch(body []byte) ([]model.WebHit, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("parse search html: %w", err)
	}
	var hits []model.WebHit
	for node := range doc.Descendants() {
		if node.Type == html.ElementNode {
			recordSearchAnchor(node, &hits)
			recordSearchSnippet(node, &hits)
		}
	}
	return hits, nil
}

func recordSearchAnchor(node *html.Node, hits *[]model.WebHit) {
	if node.Data != "a" || !hasClass(node, "result__a") {
		return
	}
	target := unwrapRedirectURL(attrValue(node, "href"))
	title := normalizeSpace(nodeText(node))
	if target != "" && title != "" {
		*hits = append(*hits, model.WebHit{Title: title, URL: target})
	}
}

func recordSearchSnippet(node *html.Node, hits *[]model.WebHit) {
	if len(*hits) == 0 || !hasClass(node, "result__snippet") {
		return
	}
	last := &(*hits)[len(*hits)-1]
	if last.Snippet == "" {
		last.Snippet = normalizeSpace(nodeText(node))
	}
}

func hasClass(node *html.Node, want string) bool {
	for _, attr := range node.Attr {
		if attr.Key != "class" {
			continue
		}
		for cls := range strings.FieldsSeq(attr.Val) {
			if cls == want {
				return true
			}
		}
	}
	return false
}

func attrValue(node *html.Node, key string) string {
	for _, attr := range node.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}
	return ""
}

func unwrapRedirectURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "//") {
		trimmed = "https:" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	if uddg := parsed.Query().Get("uddg"); uddg != "" {
		return uddg
	}
	return trimmed
}

func filterSearchHits(hits []model.WebHit, allowed []string, limit int) []model.WebHit {
	seen := make(map[string]struct{}, len(hits))
	out := make([]model.WebHit, 0, min(limit, len(hits)))
	for _, hit := range hits {
		if !validSearchHit(hit, allowed, seen) {
			continue
		}
		seen[hit.URL] = struct{}{}
		out = append(out, hit)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func validSearchHit(hit model.WebHit, allowed []string, seen map[string]struct{}) bool {
	parsed, err := url.ParseRequestURI(hit.URL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.User != nil || len(hit.URL) > 8192 {
		return false
	}
	if len(allowed) > 0 && !matchesAllowedDomain(parsed.Hostname(), allowed) {
		return false
	}
	_, dup := seen[hit.URL]
	return !dup
}

func matchesAllowedDomain(host string, allowed []string) bool {
	lowerHost := strings.ToLower(strings.TrimSpace(host))
	for _, domain := range allowed {
		clean := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(domain), "."))
		if clean == "" {
			continue
		}
		if lowerHost == clean || strings.HasSuffix(lowerHost, "."+clean) {
			return true
		}
	}
	return false
}

func concise(text string) string {
	if len(text) > 512 {
		text = string(trimPartialRune([]byte(text[:512]))) + "…"
	}
	return normalizeSpace(text)
}

func formatSearchHits(hits []model.WebHit) string {
	var out strings.Builder
	for i, hit := range hits {
		title := cmp.Or(concise(hit.Title), hit.URL)
		fmt.Fprintf(&out, "%d. [%s](%s)\n", i+1, title, hit.URL)
		if hit.Snippet != "" {
			fmt.Fprintf(&out, "   %s\n", concise(hit.Snippet))
		}
	}
	return strings.TrimRight(out.String(), "\n")
}

var _ tool.Tool = (*SearchTool)(nil)
