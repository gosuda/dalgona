package anthropic

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net/http"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/model/hosted"
)

func (p *Provider) WebSearch(ctx context.Context, id, query string) ([]model.WebHit, error) {
	headers := make(http.Header)
	if err := p.authorize(ctx, headers); err != nil {
		return nil, errors.New("sign in to search")
	}
	headers.Set("anthropic-version", "2023-06-01")
	req := hosted.Request{Client: p.client, Endpoint: strings.TrimRight(p.cfg.BaseURL, "/") + "/messages", Header: headers, Payload: map[string]any{
		"model": id, "max_tokens": 1024, "messages": []map[string]string{{"role": "user", "content": "Search the web and cite sources for: " + query}}, "tools": []map[string]any{{"type": "web_search_20250305", "name": "web_search", "max_uses": 1}},
	}}
	var result searchResults
	err := req.Send(ctx, result.decode)
	return hosted.Results(result.callID != "", result.hits, err)
}

type searchResults struct {
	callID string
	hits   []model.WebHit
}

func (s *searchResults) decode(data jsontext.Value) error {
	var reply struct {
		Content []struct {
			Type      string         `json:"type"`
			Name      string         `json:"name"`
			ID        string         `json:"id"`
			ToolID    string         `json:"tool_use_id"`
			Content   jsontext.Value `json:"content"`
			Citations []struct {
				URL  string `json:"url"`
				Text string `json:"cited_text"`
			} `json:"citations"`
		} `json:"content"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return errors.New("invalid search response")
	}
	for _, block := range reply.Content {
		switch {
		case block.Type == "server_tool_use" && block.Name == "web_search":
			s.callID = block.ID
		case block.Type == "web_search_tool_result":
			if err := s.results(block.ToolID, block.Content); err != nil {
				return err
			}
		}
		for _, citation := range block.Citations {
			s.annotate(citation.URL, citation.Text)
		}
	}
	return nil
}

func (s *searchResults) results(id string, data jsontext.Value) error {
	if id == "" || id != s.callID {
		return nil
	}
	var results []struct {
		Type    string `json:"type"`
		URL     string `json:"url"`
		Title   string `json:"title"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(data, &results); err != nil {
		return errors.New("provider rejected search")
	}
	for _, hit := range results {
		if hit.Type == "web_search_result" {
			s.hits = append(s.hits, model.WebHit{Title: hit.Title, URL: hit.URL, Snippet: hit.Content})
		}
	}
	return nil
}

func (s *searchResults) annotate(link, text string) {
	for i, hit := range s.hits {
		if hit.URL == link && hit.Snippet == "" {
			s.hits[i].Snippet = text
			return
		}
	}
}
