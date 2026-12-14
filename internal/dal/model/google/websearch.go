package google

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/model/hosted"
)

func (p *Provider) WebSearch(ctx context.Context, id, query string) ([]model.WebHit, error) {
	key, err := p.key(ctx)
	if err != nil || key == "" {
		return nil, errors.New("sign in to search")
	}
	req := hosted.Request{Client: p.client, Endpoint: strings.TrimRight(p.cfg.BaseURL, "/") + "/v1beta/models/" + url.PathEscape(id) + ":generateContent", Header: http.Header{"X-Goog-Api-Key": {key}}, Payload: map[string]any{
		"contents": []map[string]any{{"role": "user", "parts": []map[string]string{{"text": "Search the web for: " + query}}}}, "tools": []map[string]any{{"googleSearch": struct{}{}}},
	}}
	var response struct {
		Candidates []struct {
			Metadata grounding `json:"groundingMetadata"`
		} `json:"candidates"`
	}
	err = req.Send(ctx, func(data jsontext.Value) error { return json.Unmarshal(data, &response) })
	if err != nil || len(response.Candidates) == 0 {
		return nil, errors.New("no grounding response")
	}
	g := response.Candidates[0].Metadata
	return hosted.Results(len(g.Queries) > 0, g.sources(), nil)
}

type grounding struct {
	Queries []string `json:"webSearchQueries"`
	Chunks  []struct {
		Web struct {
			URI   string `json:"uri"`
			Title string `json:"title"`
		} `json:"web"`
	} `json:"groundingChunks"`
	Supports []struct {
		Indices []int `json:"groundingChunkIndices"`
		Segment struct {
			Text string `json:"text"`
		} `json:"segment"`
	} `json:"groundingSupports"`
}

func (g grounding) sources() []model.WebHit {
	hits := make([]model.WebHit, len(g.Chunks))
	for i, chunk := range g.Chunks {
		hits[i] = model.WebHit{Title: chunk.Web.Title, URL: chunk.Web.URI}
	}
	for _, support := range g.Supports {
		for _, i := range support.Indices {
			if i >= 0 && i < len(hits) {
				hits[i].Snippet = support.Segment.Text
			}
		}
	}
	return hits
}
