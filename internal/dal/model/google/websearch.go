package google

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/gosuda/dalgona/internal/dal/model/hosted"
	model "github.com/gosuda/dalgona/llm"
)

func (p *Provider) WebSearch(ctx context.Context, id, query string) ([]model.WebHit, error) {
	key, err := p.key(ctx)
	if err != nil || key == "" {
		return nil, errors.New("sign in to search")
	}
	req := hosted.Request{
		Client:   p.client,
		Endpoint: strings.TrimRight(p.cfg.BaseURL, "/") + "/v1beta/models/" + url.PathEscape(id) + ":generateContent",
		Header:   http.Header{"X-Goog-Api-Key": {key}},
		Payload: func(encoder *model.JSONEncoder) {
			encoder.Key("contents")
			encoder.BeginArray()
			encodeContent(encoder, model.Message{Role: "user", Text: "Search the web for: " + query}, nil)
			encoder.EndArray()
			encoder.Key("tools")
			encoder.BeginArray()
			encoder.BeginObject()
			encoder.Key("googleSearch")
			encoder.BeginObject()
			encoder.EndObject()
			encoder.EndObject()
			encoder.EndArray()
		},
	}
	var g grounding
	if err := req.Send(ctx, g.decode); err != nil || !g.found {
		return nil, errors.New("no grounding response")
	}
	return hosted.Results(g.called, g.sources(), nil)
}

type grounding struct {
	found, called bool
	hits          []model.WebHit
	supports      []groundingSupport
}

type groundingSupport struct {
	indices []int
	text    string
}

func (g *grounding) decode(decoder *jsontext.Decoder) error {
	return hosted.ReadField(decoder, "candidates", func() error {
		*g = grounding{}
		return model.ReadArrayItems(decoder, func(index int) error {
			var candidate grounding
			err := hosted.ReadField(decoder, "groundingMetadata", func() error {
				return candidate.readMetadata(decoder)
			})
			if index == 0 {
				candidate.found = true
				*g = candidate
			}
			return err
		})
	})
}

func (g *grounding) readMetadata(decoder *jsontext.Decoder) error {
	return model.ReadObjectFields(decoder, func(key string) error {
		switch key {
		case "webSearchQueries":
			return model.ReadArrayItems(decoder, func(_ int) error {
				_, err := model.ReadString(decoder)
				g.called = true
				return err
			})
		case "groundingChunks":
			return model.ReadArrayItems(decoder, func(_ int) error {
				return g.readChunk(decoder)
			})
		case "groundingSupports":
			return model.ReadArrayItems(decoder, func(_ int) error {
				var support groundingSupport
				if err := support.read(decoder); err != nil {
					return err
				}
				g.supports = append(g.supports, support)
				return nil
			})
		default:
			return decoder.SkipValue()
		}
	})
}

func (g *grounding) readChunk(decoder *jsontext.Decoder) error {
	var hit model.WebHit
	err := hosted.ReadField(decoder, "web", func() error {
		return model.ReadObjectFields(decoder, func(key string) error {
			switch key {
			case "uri":
				return model.ReadNullableString(decoder, &hit.URL)
			case "title":
				return model.ReadNullableString(decoder, &hit.Title)
			default:
				return decoder.SkipValue()
			}
		})
	})
	g.hits = append(g.hits, hit)
	return err
}

func (s *groundingSupport) read(decoder *jsontext.Decoder) error {
	return model.ReadObjectFields(decoder, func(key string) error {
		switch key {
		case "groundingChunkIndices":
			return model.ReadArrayItems(decoder, func(_ int) error {
				index, err := model.ReadInt(decoder)
				if err != nil {
					return err
				}
				s.indices = append(s.indices, index)
				return nil
			})
		case "segment":
			return hosted.ReadField(decoder, "text", func() error {
				return model.ReadNullableString(decoder, &s.text)
			})
		default:
			return decoder.SkipValue()
		}
	})
}

func (g grounding) sources() []model.WebHit {
	for _, support := range g.supports {
		for _, i := range support.indices {
			if i >= 0 && i < len(g.hits) {
				g.hits[i].Snippet = support.text
			}
		}
	}
	return g.hits
}
