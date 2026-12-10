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

type SearchHit struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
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
		Description: "Search the web for a query and return matching titles, URLs, and snippets in Markdown. Optional allowed_domains filters results to listed hosts.",
		Schema:      jsontext.Value(`{"type":"object","properties":{"query":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":20},"allowed_domains":{"type":"array","items":{"type":"string"}}},"required":["query"],"additionalProperties":false}`),
		Keep:        tool.KeepHead,
	}
}

func (*SearchTool) Class() tool.Class { return tool.ClassRead }

func (s *SearchTool) Run(ctx context.Context, call tool.Call, _ tool.Env) (tool.Result, error) {
	args, err := parseSearchArgs(call.Args)
	if err != nil {
		return tool.Result{}, err
	}
	searchURL, err := buildSearchURL(s.endpoint, args.Query, s.allow)
	if err != nil {
		return tool.Result{}, err
	}
	body, contentType, err := s.fetchResults(ctx, searchURL)
	if err != nil {
		return tool.Result{Output: []byte("websearch: " + err.Error()), OK: false}, nil
	}
	hits, err := parseSearchBody(body, contentType)
	if err != nil {
		return tool.Result{Output: []byte("websearch: " + err.Error()), OK: false}, nil
	}
	filtered := filterSearchHits(hits, args.AllowedDomains, args.Limit)
	return tool.Result{Output: []byte(formatSearchHits(args.Query, filtered)), OK: true}, nil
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
	req.Header.Set("User-Agent", "dalgona/1.0")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("HTTP %s", resp.Status)
	}
	body, err := readCapped(resp.Body, maxSearchResponse)
	if err != nil {
		return nil, "", err
	}
	return body, resp.Header.Get("Content-Type"), nil
}

func parseSearchBody(body []byte, contentType string) ([]SearchHit, error) {
	media := bodyMediaType(body, contentType)
	if media == "application/json" || strings.HasSuffix(media, "+json") {
		return parseJSONSearch(body)
	}
	return parseHTMLSearch(body)
}

func parseJSONSearch(body []byte) ([]SearchHit, error) {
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
	out := make([]SearchHit, 0, len(envelope.Results))
	for _, item := range envelope.Results {
		out = append(out, SearchHit{
			Title:   strings.TrimSpace(item.Title),
			URL:     strings.TrimSpace(item.URL),
			Snippet: strings.TrimSpace(cmp.Or(item.Snippet, item.Content)),
		})
	}
	return out, nil
}

func parseHTMLSearch(body []byte) ([]SearchHit, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("parse search html: %w", err)
	}
	var hits []SearchHit
	walkSearchHTML(doc, &hits)
	return hits, nil
}

func walkSearchHTML(node *html.Node, hits *[]SearchHit) {
	if node.Type == html.ElementNode {
		recordSearchAnchor(node, hits)
		recordSearchSnippet(node, hits)
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		walkSearchHTML(child, hits)
	}
}

func recordSearchAnchor(node *html.Node, hits *[]SearchHit) {
	if node.Data != "a" || !hasClass(node, "result__a") {
		return
	}
	target := unwrapRedirectURL(attrValue(node, "href"))
	title := collapseSpace(textContent(node))
	if target != "" && title != "" {
		*hits = append(*hits, SearchHit{Title: title, URL: target})
	}
}

func recordSearchSnippet(node *html.Node, hits *[]SearchHit) {
	if len(*hits) == 0 || !hasClass(node, "result__snippet") {
		return
	}
	last := &(*hits)[len(*hits)-1]
	if last.Snippet == "" {
		last.Snippet = collapseSpace(textContent(node))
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

func textContent(node *html.Node) string {
	var out strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			out.WriteString(cur.Data)
		}
		for child := cur.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(node)
	return out.String()
}

func collapseSpace(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func filterSearchHits(hits []SearchHit, allowed []string, limit int) []SearchHit {
	seen := make(map[string]struct{}, len(hits))
	out := make([]SearchHit, 0, min(limit, len(hits)))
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

func validSearchHit(hit SearchHit, allowed []string, seen map[string]struct{}) bool {
	parsed, err := url.ParseRequestURI(hit.URL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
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

func formatSearchHits(query string, hits []SearchHit) string {
	if len(hits) == 0 {
		return fmt.Sprintf("No search results for %q.", query)
	}
	var out strings.Builder
	for i, hit := range hits {
		title := cmp.Or(hit.Title, hit.URL)
		fmt.Fprintf(&out, "%d. [%s](%s)\n", i+1, title, hit.URL)
		if hit.Snippet != "" {
			fmt.Fprintf(&out, "   %s\n", hit.Snippet)
		}
	}
	return strings.TrimRight(out.String(), "\n")
}

var _ tool.Tool = (*SearchTool)(nil)
