package decide

import (
	"context"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	model "github.com/gosuda/dalgona/llm"
)

type limitedProvider struct {
	hint  string
	calls atomic.Int32
}

func (p *limitedProvider) Models(context.Context) ([]model.Model, error) {
	return []model.Model{{ID: "limited"}}, nil
}

func (p *limitedProvider) Stream(ctx context.Context, _ model.Request) (model.Stream, error) {
	return model.LaunchStream(ctx, model.DefaultRetryOptions(), func(context.Context, *model.EventStream) model.AttemptResult {
		p.calls.Add(1)
		time.Sleep(time.Second)
		return model.HTTPFailure("local", &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Header:     http.Header{"Retry-After": {p.hint}},
			Body:       http.NoBody,
		})
	})
}

func TestSmolRateLimitFallsThroughWithoutLosingRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		hint, seconds int
		primary       Named
	}{
		{0, 60, Named{}},
		{30, 60, Named{}},
		{60, 60, Named{}},
		{120, 120, Named{}},
		{301, 301, Named{}},
		{120, 120, Named{Model: "native", Client: failingClient(ErrAnswer)}},
	} {
		t.Run(tc.primary.Model+strconv.Itoa(tc.hint), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				provider := &limitedProvider{hint: strconv.Itoa(tc.hint)}
				limited := Named{Model: "llm:local/limited", Client: NewLLM("local/limited", provider, "limited")}
				answer := Named{Model: "llm:local/answer", Client: answeringClient("local/answer")}
				ctx := model.WithRetryWatch(t.Context(), model.RetryWatch{Attended: func() bool { return true }})
				client := WithFallback(tc.primary, NewCooldowns(time.Now), limited, answer)
				check := func(want int32) {
					t.Helper()
					result, err := client.Ask(ctx, askState(), fallbackQuestions())
					if err != nil || result.Model != "local/answer" || provider.calls.Load() != want {
						t.Fatalf("answer %q, error %v, limited calls %d, want answer after %d calls", result.Model, err, provider.calls.Load(), want)
					}
				}
				start := time.Now()
				check(1)
				if elapsed := time.Since(start); elapsed != time.Second {
					t.Fatalf("fallback took %v for a one-second provider response", elapsed)
				}
				time.Sleep(time.Duration(tc.seconds)*time.Second - time.Nanosecond)
				check(1)
				time.Sleep(time.Nanosecond)
				check(2)
			})
		})
	}
}
