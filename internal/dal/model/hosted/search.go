package hosted

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gosuda/dalgona/dal/model"
)

const maxResponse = 4 << 20

type Request struct {
	Client   *http.Client
	Endpoint string
	Header   http.Header
	Payload  map[string]any
}

func (r Request) Send(ctx context.Context, decode func(jsontext.Value) error) error {
	body, err := json.Marshal(r.Payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.Endpoint, bytes.NewReader(body))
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
	return consume(ctx, resp, decode)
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
