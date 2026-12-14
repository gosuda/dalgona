package model

import (
	"context"
	"errors"
)

type WebHit struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

type WebSearcher interface {
	WebSearch(ctx context.Context, modelID, query string) ([]WebHit, error)
}

var ErrNoWebSearch = errors.New("native search unavailable")
