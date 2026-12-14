package hosted

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	model "github.com/gosuda/dalgona/llm"
)

const maxResponse = 4 << 20

type Request struct {
	Client   *http.Client
	Endpoint string
	Header   http.Header
	Payload  func(*model.JSONEncoder)
}

func (r Request) Send(ctx context.Context, decode func(*jsontext.Decoder) error) error {
	var body bytes.Buffer
	encoder := model.NewJSONEncoder(&body)
	encoder.BeginObject()
	r.Payload(encoder)
	encoder.EndObject()
	if err := encoder.Err(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.Endpoint, &body)
	if err != nil {
		return err
	}
	req.Header = r.Header
	req.Header.Set("Content-Type", "application/json")
	client := *r.Client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("provider request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return consume(ctx, resp, func(data jsontext.Value) error {
		decoder := jsontext.NewDecoder(bytes.NewBuffer(data))
		if err := decode(decoder); err != nil {
			return err
		}
		if err := model.RequireJSONEOF(decoder); err != nil {
			return errors.New("invalid search response")
		}
		return nil
	})
}

func consume(ctx context.Context, resp *http.Response, decode func(jsontext.Value) error) error {
	rd := &io.LimitedReader{R: resp.Body, N: maxResponse + 1}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		err := model.ReadSSE(ctx, rd, func(_, data []byte) error {
			if bytes.Equal(data, []byte("[DONE]")) {
				return nil
			}
			return decode(data)
		})
		if rd.N == 0 {
			return errors.New("search stream too large")
		}
		return err
	}
	raw, err := io.ReadAll(rd)
	if err != nil {
		return err
	}
	if rd.N == 0 {
		return errors.New("search response too large")
	}
	return decode(raw)
}

func UserMessage(encoder *model.JSONEncoder, key, query string) {
	encoder.Key(key)
	encoder.BeginArray()
	encoder.BeginObject()
	encoder.StringKey("role", "user")
	encoder.StringKey("content", query)
	encoder.EndObject()
	encoder.EndArray()
}

func ReadField(decoder *jsontext.Decoder, name string, read func() error) error {
	return model.ReadObjectFields(decoder, func(key string) error {
		if key != name {
			return decoder.SkipValue()
		}
		return read()
	})
}

func Results(called bool, hits []model.WebHit, err error) ([]model.WebHit, error) {
	if err != nil {
		return nil, err
	}
	if !called {
		return nil, errors.New("no search call")
	}
	if len(hits) == 0 {
		return nil, errors.New("no sources")
	}
	return hits, nil
}
