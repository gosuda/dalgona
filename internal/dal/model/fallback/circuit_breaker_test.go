package fallback_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/auth"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
	"github.com/gosuda/dalgona/internal/dal/model/fallback"
)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock(start time.Time) *testClock {
	return &testClock{now: start}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestCircuitBreakerExclusiveHalfOpenProbeAndGenerationStamp(t *testing.T) {
	clock := newTestClock(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
	cb := fallback.NewCircuitBreaker(fallback.CircuitBreakerConfig{
		FailureThreshold: 2,
		Cooldown:         30 * time.Second,
		Now:              clock.Now,
	})

	tripCircuit(t, cb, "anthropic", 2, 30*time.Second)
	assertCircuitState(t, cb, "anthropic", fallback.CircuitOpen, 30*time.Second)

	clock.Advance(-time.Hour)
	assertCircuitState(t, cb, "anthropic", fallback.CircuitOpen, 30*time.Second)

	clock.Advance(time.Hour + 30*time.Second)

	const workers = 16
	winner := raceHalfOpenProbes(t, cb, "anthropic", workers)
	firstGen := winner.Generation()
	winner.Release()

	second, err := cb.Acquire("anthropic")
	if err != nil || !second.HalfOpen() || second.Generation() <= firstGen {
		t.Fatalf("post-release probe = (%+v, %v), want fresh half-open generation > %d", second, err, firstGen)
	}

	winner.RecordFailure(time.Minute)
	assertCircuitState(t, cb, "anthropic", fallback.CircuitHalfOpen, 0)

	second.RecordSuccess()
	second.Release()
	assertCircuitState(t, cb, "anthropic", fallback.CircuitClosed, 0)
}

func assertCircuitState(t *testing.T, cb *fallback.FallbackCircuitBreaker, provider string, wantState fallback.CircuitState, wantRemaining time.Duration) {
	t.Helper()
	gotState, gotRemaining := cb.State(provider)
	if gotState != wantState || gotRemaining != wantRemaining {
		t.Fatalf("circuit(%s) = (%v, %v), want (%v, %v)", provider, gotState, gotRemaining, wantState, wantRemaining)
	}
}

func raceHalfOpenProbes(t *testing.T, cb *fallback.FallbackCircuitBreaker, provider string, workers int) *fallback.ProbeLease {
	t.Helper()
	start := make(chan struct{})
	var acquired, rejected atomic.Int32
	var winnerMu sync.Mutex
	var winner *fallback.ProbeLease
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			<-start
			lease, err := cb.Acquire(provider)
			if err != nil {
				assertProbeInFlightErr(t, err)
				rejected.Add(1)
				return
			}
			acquired.Add(1)
			winnerMu.Lock()
			winner = lease
			winnerMu.Unlock()
		}()
	}
	close(start)
	wg.Wait()
	if acquired.Load() != 1 || int(rejected.Load()) != workers-1 || winner == nil || !winner.HalfOpen() {
		t.Fatalf("half-open race: acquired=%d rejected=%d winner=%v", acquired.Load(), rejected.Load(), winner)
	}
	return winner
}

func assertProbeInFlightErr(t *testing.T, err error) {
	t.Helper()
	cbErr, ok := errors.AsType[*fallback.CircuitOpenError](err)
	if !ok || !cbErr.ProbeInFlight {
		t.Errorf("concurrent reject = %v, want CircuitOpenError{ProbeInFlight:true}", err)
	}
}

func tripCircuit(t *testing.T, cb *fallback.FallbackCircuitBreaker, provider string, count int, cooldown time.Duration) {
	t.Helper()
	for range count {
		lease, err := cb.Acquire(provider)
		if err != nil {
			t.Fatalf("Acquire before trip: %v", err)
		}
		lease.RecordFailure(cooldown)
		lease.Release()
	}
}

func TestCircuitBreakerIgnoresTransientNetworkBlips(t *testing.T) {
	clock := newTestClock(time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC))
	store := seedFallbackStore(t)
	credPool := pool.New(pool.Options{Store: store, Now: clock.Now})
	cb := fallback.NewCircuitBreaker(fallback.CircuitBreakerConfig{
		FailureThreshold: 2,
		Cooldown:         30 * time.Second,
		Now:              clock.Now,
	})
	router := fallback.NewRouter(credPool, fallback.WithCircuitBreaker(cb), fallback.WithClock(clock.Now))

	transientErrors := []error{
		&model.HTTPError{Status: http.StatusServiceUnavailable, Err: errors.New("503")},
		&model.HTTPError{Status: http.StatusRequestTimeout, Err: errors.New("408")},
		&model.HTTPError{Status: http.StatusBadGateway, Err: errors.New("502")},
		&model.HTTPError{Status: http.StatusGatewayTimeout, Err: errors.New("504")},
		transientNetErr{},
		&os.SyscallError{Syscall: "read", Err: syscall.ECONNRESET},
		model.ErrStreamStartTimeout,
		model.ErrStreamIdleTimeout,
		io.ErrUnexpectedEOF,
		io.ErrClosedPipe,
	}

	plan := fallback.Plan{
		SessionID: "sess-transient",
		Primary:   fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5"},
	}

	for _, blip := range transientErrors {
		_, err := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{
			SkipTransientRetry: true,
			Open: func(_ context.Context, _ fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
				return nil, blip
			},
		})
		if err == nil {
			t.Fatalf("expected error for blip %v", blip)
		}
		state, _ := router.CircuitBreaker().State("anthropic")
		if state != fallback.CircuitClosed {
			t.Fatalf("transient blip %v tripped circuit to %v", blip, state)
		}
	}
}

func TestRouterHalfOpenProbeReleasesOnPanicAndContextCancel(t *testing.T) {
	clock := newTestClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	store := seedFallbackStore(t)
	credPool := pool.New(pool.Options{Store: store, Now: clock.Now})
	cb := fallback.NewCircuitBreaker(fallback.CircuitBreakerConfig{
		FailureThreshold: 1,
		Cooldown:         30 * time.Second,
		Now:              clock.Now,
	})
	router := fallback.NewRouter(credPool, fallback.WithCircuitBreaker(cb), fallback.WithClock(clock.Now))

	tripCircuit(t, cb, "anthropic", 1, 30*time.Second)
	clock.Advance(30 * time.Second)

	plan := fallback.Plan{
		SessionID: "sess-panic",
		Primary:   fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5"},
	}

	panicked := invokeAndCatchPanic(func() {
		_, _ = router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{
			Open: func(_ context.Context, _ fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
				panic("boom during half-open probe")
			},
		})
	})
	if !panicked {
		t.Fatal("expected opener panic")
	}

	cancelCtx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := router.Execute(cancelCtx, plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{
		Open: func(_ context.Context, _ fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
			return nil, context.Canceled
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled probe err = %v, want context.Canceled", err)
	}

	outcome, err := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{
		Open: func(ctx context.Context, _ fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
			return scriptedStream(ctx, model.TextDelta{Text: "recovered"}, model.Done{StopReason: "stop"}), nil
		},
	})
	if err != nil || outcome.ServingProvider != "anthropic" {
		t.Fatalf("post-release recovery = (%+v, %v), want anthropic success", outcome, err)
	}
	state, _ := router.CircuitBreaker().State("anthropic")
	if state != fallback.CircuitClosed {
		t.Fatalf("circuit state after recovery = %v, want closed", state)
	}
}

func invokeAndCatchPanic(fn func()) (panicked bool) {
	defer func() {
		if recover() != nil {
			panicked = true
		}
	}()
	fn()
	return false
}

func TestRouterEnforcesAllowUnlistedProvidersFalse(t *testing.T) {
	if fallback.AllowUnlistedProviders() {
		t.Fatal("AllowUnlistedProviders() = true, want hardcoded false")
	}

	store := seedFallbackStore(t)
	_ = store.AddSlot("rogue", auth.Credential{Type: "api_key", Key: "sk-rogue-1"})
	router := fallback.NewRouter(pool.New(pool.Options{Store: store}))

	var opened []string
	var notices []string
	ctx := fallback.WithFallbackContext(t.Context(), fallback.FallbackContext{
		SessionID: "sess-allowlist",
		Role:      "default",
		OnNotice: func(msg string) {
			notices = append(notices, msg)
		},
	})

	plan := fallback.Plan{
		Primary: fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5", Wire: "anthropic-messages"},
		SameModelAlternates: []fallback.Candidate{
			{Provider: "rogue", Model: "claude-opus-5-5", Wire: "chat-completions"},
		},
		FallbackChain: []fallback.Candidate{
			{Provider: "openai", Model: "gpt-6.1-sol", Wire: "openai-responses"},
		},
		AllowedProviders: []string{"anthropic"},
	}

	_, err := router.Execute(ctx, plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{
		Open: func(ctx context.Context, target fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
			opened = append(opened, target.Provider)
			return scriptedStream(ctx, model.Error{Status: http.StatusPaymentRequired, Err: errors.New("quota")}), nil
		},
	})

	exhausted, ok := errors.AsType[*fallback.ExhaustedError](err)
	if !ok {
		t.Fatalf("Execute err = %v, want *fallback.ExhaustedError", err)
	}
	if !errors.Is(err, fallback.ErrUnlistedProvider) {
		t.Fatalf("Execute err = %v, want ErrUnlistedProvider in unwrap chain", err)
	}
	for _, prov := range opened {
		if prov != "anthropic" {
			t.Fatalf("opened unlisted provider %q (all opened: %v)", prov, opened)
		}
	}
	assertNoticesContain(t, notices, "rogue")
	assertNoticesContain(t, notices, "openai")
	if exhausted.RecoveryCommand == "" || !strings.Contains(exhausted.Error(), "recover:") {
		t.Fatalf("exhausted error missing recovery command: %q", exhausted.Error())
	}
}

func TestRouterExhaustedErrorFormatsEarliestCooldownETAAndRecovery(t *testing.T) {
	clock := newTestClock(time.Date(2026, 12, 12, 13, 0, 0, 0, time.UTC))
	store := seedFallbackStore(t)
	credPool := pool.New(pool.Options{Store: store, Now: clock.Now})
	cb := fallback.NewCircuitBreaker(fallback.CircuitBreakerConfig{
		FailureThreshold: 3,
		Cooldown:         30 * time.Second,
		Now:              clock.Now,
	})
	router := fallback.NewRouter(credPool, fallback.WithCircuitBreaker(cb), fallback.WithClock(clock.Now))

	plan := fallback.Plan{
		SessionID: "sess-eta",
		Primary:   fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5"},
		SameModelAlternates: []fallback.Candidate{
			{Provider: "openrouter", Model: "claude-opus-5-5"},
		},
		FallbackChain: []fallback.Candidate{
			{Provider: "openai", Model: "gpt-6.1-sol"},
		},
		AllowedProviders: []string{"anthropic", "openrouter", "openai"},
	}

	opener := func(ctx context.Context, target fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
		retryByProvider := map[string]time.Duration{
			"anthropic":  5 * time.Minute,
			"openrouter": 2*time.Minute + 5*time.Second,
			"openai":     45 * time.Second,
		}
		wait := retryByProvider[target.Provider]
		return scriptedStream(ctx, model.Error{
			Status: http.StatusTooManyRequests,
			Err:    &model.HTTPError{Status: http.StatusTooManyRequests, RetryAfter: wait, Err: errors.New("429")},
		}), nil
	}

	_, err := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{Open: opener})
	exhausted, ok := errors.AsType[*fallback.ExhaustedError](err)
	if !ok {
		t.Fatalf("Execute err = %v, want *fallback.ExhaustedError", err)
	}
	if exhausted.EarliestProvider != "openai" || exhausted.EarliestETA != 45*time.Second {
		t.Fatalf("earliest = (%q, %v), want (openai, 45s)", exhausted.EarliestProvider, exhausted.EarliestETA)
	}
	msg := exhausted.Error()
	if !strings.Contains(msg, "openai in 45s") {
		t.Fatalf("ExhaustedError.Error() = %q, want earliest ETA 'openai in 45s'", msg)
	}
	if !strings.Contains(msg, "dal login openai") {
		t.Fatalf("ExhaustedError.Error() = %q, want recovery command for openai", msg)
	}
}

func TestRouterSharedBreakerFastFailsAcrossSessionsAndEmitsOnNotice(t *testing.T) {
	clock := newTestClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))
	store := seedFallbackStore(t)
	credPool := pool.New(pool.Options{Store: store, Now: clock.Now})
	cb := fallback.NewCircuitBreaker(fallback.CircuitBreakerConfig{
		FailureThreshold: 1,
		Cooldown:         40 * time.Second,
		Now:              clock.Now,
	})
	router := fallback.NewRouter(credPool, fallback.WithCircuitBreaker(cb), fallback.WithClock(clock.Now))

	var anthropicOpens atomic.Int32
	opener := func(ctx context.Context, target fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
		if target.Provider == "anthropic" {
			anthropicOpens.Add(1)
			return scriptedStream(ctx, model.Error{Status: 529, Err: errors.New("overloaded")}), nil
		}
		return scriptedStream(ctx, model.TextDelta{Text: "served-by-" + target.Provider}, model.Done{StopReason: "stop"}), nil
	}

	planA := fallback.Plan{
		SessionID: "session-A",
		Role:      "default",
		Primary:   fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5", Wire: "anthropic-messages"},
		SameModelAlternates: []fallback.Candidate{
			{Provider: "openrouter", Model: "claude-opus-5-5", Wire: "chat-completions"},
		},
		AllowedProviders: []string{"anthropic", "openrouter"},
	}

	var noticesA []string
	ctxA := fallback.WithFallbackContext(t.Context(), fallback.FallbackContext{
		OnNotice: func(msg string) { noticesA = append(noticesA, msg) },
	})
	outA, err := router.Execute(ctxA, planA, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{Open: opener})
	if err != nil || outA.ServingProvider != "openrouter" || !outA.IsFallback {
		t.Fatalf("session A outcome = (%+v, %v), want openrouter Tier-1 alternate", outA, err)
	}
	assertNoticesContain(t, noticesA, "warning:")
	assertNoticesContain(t, noticesA, "openrouter/claude-opus-5-5")

	opensAfterA := anthropicOpens.Load()
	planB := planA
	planB.SessionID = "session-B"
	var noticesB []string
	ctxB := fallback.WithFallbackContext(t.Context(), fallback.FallbackContext{
		OnNotice: func(msg string) { noticesB = append(noticesB, msg) },
	})
	outB, err := router.Execute(ctxB, planB, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{Open: opener})
	if err != nil || outB.ServingProvider != "openrouter" {
		t.Fatalf("session B outcome = (%+v, %v), want fast-failover to openrouter", outB, err)
	}
	if anthropicOpens.Load() != opensAfterA {
		t.Fatalf("session B hit open-circuit anthropic (%d -> %d)", opensAfterA, anthropicOpens.Load())
	}
	assertNoticesContain(t, noticesB, "circuit open")
}

func TestRouterConcurrentHalfOpenProbeAllowsOneAndFailsOverOthers(t *testing.T) {
	clock := newTestClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	store := seedFallbackStore(t)
	credPool := pool.New(pool.Options{Store: store, Now: clock.Now})
	cb := fallback.NewCircuitBreaker(fallback.CircuitBreakerConfig{
		FailureThreshold: 1,
		Cooldown:         30 * time.Second,
		Now:              clock.Now,
	})
	router := fallback.NewRouter(credPool, fallback.WithCircuitBreaker(cb), fallback.WithClock(clock.Now))

	tripCircuit(t, cb, "anthropic", 1, 30*time.Second)
	clock.Advance(30 * time.Second)

	probeEntered := make(chan struct{})
	releaseProbe := make(chan struct{})
	var anthropicProbes atomic.Int32
	var openrouterServes atomic.Int32

	opener := func(ctx context.Context, target fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
		if target.Provider == "anthropic" {
			if anthropicProbes.Add(1) == 1 {
				close(probeEntered)
				<-releaseProbe
			}
			return scriptedStream(ctx, model.TextDelta{Text: "probe-ok"}, model.Done{StopReason: "stop"}), nil
		}
		openrouterServes.Add(1)
		return scriptedStream(ctx, model.TextDelta{Text: "alt-ok"}, model.Done{StopReason: "stop"}), nil
	}

	plan := fallback.Plan{
		Primary: fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5"},
		SameModelAlternates: []fallback.Candidate{
			{Provider: "openrouter", Model: "claude-opus-5-5"},
		},
		AllowedProviders: []string{"anthropic", "openrouter"},
	}

	var noticeMu sync.Mutex
	var probeInProgressNotices int
	onNotice := func(msg string) {
		if strings.Contains(msg, "half-open probe in progress") {
			noticeMu.Lock()
			probeInProgressNotices++
			noticeMu.Unlock()
		}
	}

	probeDone := make(chan error, 1)
	go func() {
		_, err := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{
			Open:     opener,
			OnNotice: onNotice,
		})
		probeDone <- err
	}()
	<-probeEntered

	const peers = 7
	runConcurrentFallbackPeers(t, router, plan, fallback.Callbacks{Open: opener, OnNotice: onNotice}, peers)
	close(releaseProbe)
	if err := <-probeDone; err != nil {
		t.Fatalf("half-open probe failed: %v", err)
	}

	if anthropicProbes.Load() != 1 || openrouterServes.Load() != peers {
		t.Fatalf("probes=%d alternates=%d, want 1 and %d", anthropicProbes.Load(), openrouterServes.Load(), peers)
	}
	noticeMu.Lock()
	gotNotices := probeInProgressNotices
	noticeMu.Unlock()
	if gotNotices != peers {
		t.Fatalf("half-open-in-progress notices = %d, want %d", gotNotices, peers)
	}
	state, _ := cb.State("anthropic")
	if state != fallback.CircuitClosed {
		t.Fatalf("post-probe circuit state = %v, want closed", state)
	}
}

func runConcurrentFallbackPeers(t *testing.T, router *fallback.Router, plan fallback.Plan, cb fallback.Callbacks, peers int) {
	t.Helper()
	var wg sync.WaitGroup
	wg.Add(peers)
	for range peers {
		go func() {
			defer wg.Done()
			ctx := fallback.WithFallbackContext(t.Context(), fallback.FallbackContext{OnNotice: cb.OnNotice})
			out, err := router.Execute(ctx, plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{Open: cb.Open})
			if err != nil || out.ServingProvider != "openrouter" {
				t.Errorf("peer while probe in flight = (%+v, %v), want openrouter", out, err)
			}
		}()
	}
	wg.Wait()
}

func TestRouterHalfOpenTransientBlipReleasesWithoutPenaltyAndHardFailureReopens(t *testing.T) {
	clock := newTestClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
	store := seedFallbackStore(t)
	credPool := pool.New(pool.Options{Store: store, Now: clock.Now})
	cb := fallback.NewCircuitBreaker(fallback.CircuitBreakerConfig{
		FailureThreshold: 1,
		Cooldown:         30 * time.Second,
		Now:              clock.Now,
	})
	router := fallback.NewRouter(credPool, fallback.WithCircuitBreaker(cb), fallback.WithClock(clock.Now))
	tripCircuit(t, cb, "anthropic", 1, 30*time.Second)
	clock.Advance(30 * time.Second)

	plan := fallback.Plan{
		Primary: fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5"},
	}

	_, err := router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{
		SkipTransientRetry: true,
		Open: func(_ context.Context, _ fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
			return nil, transientNetErr{}
		},
	})
	if err == nil {
		t.Fatal("expected error from transient blip")
	}
	if rem := cb.CooldownRemaining("anthropic"); rem != 0 {
		t.Fatalf("transient blip in half-open penalized cooldown to %v, want 0", rem)
	}

	_, err = router.Execute(t.Context(), plan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{
		Open: func(ctx context.Context, _ fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
			return scriptedStream(ctx, model.Error{
				Status: http.StatusTooManyRequests,
				Err:    &model.HTTPError{Status: http.StatusTooManyRequests, RetryAfter: 90 * time.Second, Err: errors.New("429")},
			}), nil
		},
	})
	exhausted, ok := errors.AsType[*fallback.ExhaustedError](err)
	if !ok {
		t.Fatalf("hard half-open failure err = %v, want *ExhaustedError", err)
	}
	state, rem := cb.State("anthropic")
	if state != fallback.CircuitOpen || rem != 90*time.Second {
		t.Fatalf("after half-open hard failure: state=%v rem=%v, want open/90s", state, rem)
	}
	if !strings.Contains(exhausted.Error(), "anthropic in 1m30s") {
		t.Fatalf("ExhaustedError = %q, want 'anthropic in 1m30s'", exhausted.Error())
	}
}

func TestRouterAllowlistIntersectionAndRecoveryVariants(t *testing.T) {
	store := seedFallbackStore(t)
	router := fallback.NewRouter(
		pool.New(pool.Options{Store: store}),
		fallback.WithAllowedProviders("anthropic", "openrouter"),
	)

	var opened []string
	plan := fallback.Plan{
		Primary:          fallback.Candidate{Provider: "openai", Model: "gpt-6.1-sol"},
		AllowedProviders: []string{"openai", "anthropic"},
	}
	_, err := router.Execute(t.Context(), plan, model.Request{Model: "gpt-6.1-sol"}, fallback.Callbacks{
		Open: func(ctx context.Context, target fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
			opened = append(opened, target.Provider)
			return scriptedStream(ctx, model.Done{StopReason: "stop"}), nil
		},
	})
	if !errors.Is(err, fallback.ErrUnlistedProvider) || len(opened) != 0 {
		t.Fatalf("router allowlist intersection = (%v, opened=%v), want ErrUnlistedProvider with 0 opens", err, opened)
	}

	emptyPlan := fallback.Plan{
		Primary:          fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5"},
		AllowedProviders: []string{},
	}
	_, err = router.Execute(t.Context(), emptyPlan, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{
		Open: func(ctx context.Context, target fallback.Candidate, _ pool.Lease, _ model.Request) (model.Stream, error) {
			opened = append(opened, target.Provider)
			return scriptedStream(ctx, model.Done{StopReason: "stop"}), nil
		},
	})
	if !errors.Is(err, fallback.ErrUnlistedProvider) || len(opened) != 0 {
		t.Fatalf("empty allowlist = (%v, opened=%v), want ErrUnlistedProvider with 0 opens", err, opened)
	}

	emptyStore, loadErr := auth.Load(t.TempDir())
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	t.Setenv("ANTHROPIC_API_KEY", "")
	noAuthRouter := fallback.NewRouter(pool.New(pool.Options{Store: emptyStore}))
	_, err = noAuthRouter.Execute(t.Context(), fallback.Plan{
		Primary: fallback.Candidate{Provider: "anthropic", Model: "claude-opus-5-5"},
	}, model.Request{Model: "claude-opus-5-5"}, fallback.Callbacks{})
	exhausted, ok := errors.AsType[*fallback.ExhaustedError](err)
	if !ok || exhausted.RecoveryCommand != "dal login anthropic" {
		t.Fatalf("missing-auth exhausted = (%+v, %v), want RecoveryCommand 'dal login anthropic'", exhausted, err)
	}
}

func assertNoticesContain(t *testing.T, notices []string, substr string) {
	t.Helper()
	for _, n := range notices {
		if strings.Contains(n, substr) {
			return
		}
	}
	t.Fatalf("notices %v did not contain %q", notices, substr)
}
