package decide

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestSmolPublishesCooldownBeforeFallbackAndRetainsItAfterInterrupt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		primary := failingClient(&HTTPError{Status: 429, RetryAfter: 120 * time.Second})
		started := make(chan struct{})
		backup := &stubClient{ask: func(ctx context.Context, call int32) (Result, error) {
			if call == 1 {
				close(started)
				<-ctx.Done()
				return Result{}, ctx.Err()
			}
			return validAnswers("backup"), nil
		}}
		shared := NewCooldowns(time.Now)
		ask := func(ctx context.Context) error {
			client := WithFallback(Named{}, shared, Named{Client: primary, Model: "head"}, Named{Client: backup, Model: "backup"})
			_, err := client.Ask(ctx, askState(), fallbackQuestions())
			return err
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- ask(ctx) }()
		<-started
		check := func(phase string, want int32) {
			t.Helper()
			if err := ask(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := primary.calls.Load(); got != want {
				t.Errorf("%s: primary calls = %d, want %d", phase, got, want)
			}
		}
		check("during fallback", 1)
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("interrupted fallback: %v", err)
		}
		time.Sleep(119 * time.Second)
		check("after interrupt", 1)
		time.Sleep(time.Second)
		check("at retry deadline", 2)
	})
}
