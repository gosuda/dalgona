package anthropic

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"net/http"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/model/hosted"
	model "github.com/gosuda/dalgona/llm"
)

func (p *Provider) WebSearch(ctx context.Context, id, query string) ([]model.WebHit, error) {
	headers := make(http.Header)
	if err := p.authorize(ctx, headers); err != nil {
		return nil, errors.New("sign in to search")
	}
	headers.Set("anthropic-version", "2023-06-01")
	req := hosted.Request{
		Client:   p.client,
		Endpoint: strings.TrimRight(p.cfg.BaseURL, "/") + "/messages",
		Header:   headers,
		Payload: func(encoder *model.JSONEncoder) {
			encoder.StringKey("model", id)
			encoder.IntKey("max_tokens", 1024)
			hosted.UserMessage(encoder, "messages", "Search the web and cite sources for: "+query)
			encoder.Key("tools")
			encoder.BeginArray()
			encoder.BeginObject()
			encoder.StringKey("type", "web_search_20250305")
			encoder.StringKey("name", "web_search")
			encoder.IntKey("max_uses", 1)
			encoder.EndObject()
			encoder.EndArray()
		},
	}
	var result searchResults
	err := req.Send(ctx, result.decode)
	return hosted.Results(result.callID != "", result.hits, err)
}

type searchResults struct {
	callID string
	hits   []model.WebHit
}

type searchCitation struct {
	url, text string
}

type searchBlock struct {
	kind, name, id, toolID string
	content                jsontext.Value
	citations              []searchCitation
}

var errSearchRejected = errors.New("provider rejected search")

func (s *searchResults) decode(decoder *jsontext.Decoder) error {
	err := hosted.ReadField(decoder, "content", func() error {
		return model.ReadArrayItems(decoder, func(_ int) error {
			return s.readBlock(decoder)
		})
	})
	if errors.Is(err, errSearchRejected) {
		return errSearchRejected
	}
	if err != nil {
		return errors.New("invalid search response")
	}
	return nil
}

func (s *searchResults) readBlock(decoder *jsontext.Decoder) error {
	var block searchBlock
	if err := model.ReadObjectFields(decoder, func(key string) error {
		return block.readField(decoder, key)
	}); err != nil {
		return err
	}
	switch {
	case block.kind == "server_tool_use" && block.name == "web_search":
		s.callID = block.id
	case block.kind == "web_search_tool_result" && block.toolID != "" && block.toolID == s.callID:
		results := jsontext.NewDecoder(bytes.NewBuffer(block.content))
		if err := model.ReadArrayItems(results, func(_ int) error {
			return s.readResult(results)
		}); err != nil {
			return errSearchRejected
		}
	}
	for _, citation := range block.citations {
		s.annotate(citation.url, citation.text)
	}
	return nil
}

func (b *searchBlock) readField(decoder *jsontext.Decoder, key string) error {
	switch key {
	case "type":
		return model.ReadNullableString(decoder, &b.kind)
	case "name":
		return model.ReadNullableString(decoder, &b.name)
	case "id":
		return model.ReadNullableString(decoder, &b.id)
	case "tool_use_id":
		return model.ReadNullableString(decoder, &b.toolID)
	case "content":
		var err error
		b.content, err = model.ReadValue(decoder)
		return err
	case "citations":
		return model.ReadArrayItems(decoder, func(_ int) error {
			var citation searchCitation
			if err := citation.read(decoder); err != nil {
				return err
			}
			b.citations = append(b.citations, citation)
			return nil
		})
	default:
		return decoder.SkipValue()
	}
}

func (c *searchCitation) read(decoder *jsontext.Decoder) error {
	return model.ReadObjectFields(decoder, func(key string) error {
		switch key {
		case "url":
			return model.ReadNullableString(decoder, &c.url)
		case "cited_text":
			return model.ReadNullableString(decoder, &c.text)
		default:
			return decoder.SkipValue()
		}
	})
}

func (s *searchResults) readResult(decoder *jsontext.Decoder) error {
	var kind string
	var hit model.WebHit
	err := model.ReadObjectFields(decoder, func(key string) error {
		switch key {
		case "type":
			return model.ReadNullableString(decoder, &kind)
		case "url":
			return model.ReadNullableString(decoder, &hit.URL)
		case "title":
			return model.ReadNullableString(decoder, &hit.Title)
		case "content":
			return model.ReadNullableString(decoder, &hit.Snippet)
		default:
			return decoder.SkipValue()
		}
	})
	if kind == "web_search_result" {
		s.hits = append(s.hits, hit)
	}
	return err
}

func (s *searchResults) annotate(link, text string) {
	for i, hit := range s.hits {
		if hit.URL == link && hit.Snippet == "" {
			s.hits[i].Snippet = text
			return
		}
	}
}
