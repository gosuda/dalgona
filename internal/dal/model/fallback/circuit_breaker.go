package fallback

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
)

const (
	defaultCircuitFailureThreshold = 3
	defaultCircuitCooldown         = 30 * time.Second
)

type CircuitState uint8

const (
	CircuitClosed CircuitState = iota
	CircuitOpen
	CircuitHalfOpen
)

func (s CircuitState) String() string {
	switch s {
	case CircuitClosed:
		return "closed"
	case CircuitOpen:
		return "open"
	case CircuitHalfOpen:
		return "half-open"
	}
	return "unknown"
}

type CircuitBreakerConfig struct {
	FailureThreshold int
	Cooldown         time.Duration
	Now              func() time.Time
}

type CircuitOpenError struct {
	Provider      string
	RetryAfter    time.Duration
	ProbeInFlight bool
}

func (e *CircuitOpenError) Error() string {
	if e.ProbeInFlight {
		return fmt.Sprintf("circuit open for %s (half-open probe in progress)", e.Provider)
	}
	if e.RetryAfter > 0 {
		return fmt.Sprintf("circuit open for %s (retry in %s)", e.Provider, formatCooldownETA(e.RetryAfter))
	}
	return fmt.Sprintf("circuit open for %s", e.Provider)
}

type circuitEntry struct {
	state         CircuitState
	failures      int
	generation    uint64
	openUntil     time.Duration
	probeInFlight bool
}

type FallbackCircuitBreaker struct {
	failureThreshold int
	cooldown         time.Duration
	now              func() time.Time
	origin           time.Time

	mu       sync.Mutex
	lastMono time.Duration
	entries  map[string]*circuitEntry
}

func NewCircuitBreaker(cfg CircuitBreakerConfig) *FallbackCircuitBreaker {
	threshold := cfg.FailureThreshold
	if threshold <= 0 {
		threshold = defaultCircuitFailureThreshold
	}
	cooldown := cfg.Cooldown
	if cooldown <= 0 {
		cooldown = defaultCircuitCooldown
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &FallbackCircuitBreaker{
		failureThreshold: threshold,
		cooldown:         cooldown,
		now:              nowFn,
		origin:           nowFn(),
		entries:          make(map[string]*circuitEntry),
	}
}

type ProbeLease struct {
	breaker    *FallbackCircuitBreaker
	provider   string
	generation uint64
	halfOpen   bool
	settled    atomic.Bool
}

func (l *ProbeLease) Generation() uint64 {
	if l == nil {
		return 0
	}
	return l.generation
}

func (l *ProbeLease) HalfOpen() bool {
	if l == nil {
		return false
	}
	return l.halfOpen
}

func (l *ProbeLease) Release() {
	if l == nil || !l.settled.CompareAndSwap(false, true) {
		return
	}
	if !l.halfOpen {
		return
	}
	b := l.breaker
	b.mu.Lock()
	defer b.mu.Unlock()
	entry, ok := b.entries[l.provider]
	if !ok || entry.generation != l.generation || entry.state != CircuitHalfOpen || !entry.probeInFlight {
		return
	}
	entry.probeInFlight = false
	entry.state = CircuitOpen
	entry.openUntil = b.elapsedLocked()
	entry.generation++
}

func (l *ProbeLease) RecordTransient() {
	l.Release()
}

func (l *ProbeLease) RecordSuccess() {
	if l == nil || !l.settled.CompareAndSwap(false, true) {
		return
	}
	b := l.breaker
	b.mu.Lock()
	defer b.mu.Unlock()
	entry, ok := b.entries[l.provider]
	if !ok || entry.generation != l.generation {
		return
	}
	wasClosed := entry.state == CircuitClosed
	entry.state = CircuitClosed
	entry.failures = 0
	entry.probeInFlight = false
	entry.openUntil = 0
	if !wasClosed {
		entry.generation++
	}
}

func (l *ProbeLease) RecordFailure(cooldown time.Duration) bool {
	if l == nil || !l.settled.CompareAndSwap(false, true) {
		return false
	}
	b := l.breaker
	b.mu.Lock()
	defer b.mu.Unlock()
	entry := b.entryLocked(l.provider)
	if entry.generation != l.generation {
		return false
	}
	return b.applyFailureLocked(entry, cooldown)
}

func (b *FallbackCircuitBreaker) Acquire(provider string) (*ProbeLease, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.elapsedLocked()
	entry := b.entryLocked(provider)
	switch entry.state {
	case CircuitClosed:
		return b.newLease(provider, entry.generation, false), nil
	case CircuitOpen:
		if now < entry.openUntil {
			return nil, &CircuitOpenError{Provider: provider, RetryAfter: entry.openUntil - now}
		}
		return b.startHalfOpenLocked(provider, entry), nil
	case CircuitHalfOpen:
		if entry.probeInFlight {
			return nil, &CircuitOpenError{Provider: provider, ProbeInFlight: true}
		}
		return b.startHalfOpenLocked(provider, entry), nil
	}
	return b.newLease(provider, entry.generation, false), nil
}

func (b *FallbackCircuitBreaker) State(provider string) (CircuitState, time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	entry, ok := b.entries[provider]
	if !ok {
		return CircuitClosed, 0
	}
	if entry.state == CircuitOpen {
		now := b.elapsedLocked()
		if now < entry.openUntil {
			return CircuitOpen, entry.openUntil - now
		}
		return CircuitOpen, 0
	}
	return entry.state, 0
}

func (b *FallbackCircuitBreaker) CooldownRemaining(provider string) time.Duration {
	state, remaining := b.State(provider)
	if state != CircuitOpen {
		return 0
	}
	return remaining
}

func (b *FallbackCircuitBreaker) entryLocked(provider string) *circuitEntry {
	entry, ok := b.entries[provider]
	if !ok {
		entry = &circuitEntry{state: CircuitClosed}
		b.entries[provider] = entry
	}
	return entry
}

func (b *FallbackCircuitBreaker) elapsedLocked() time.Duration {
	elapsed := b.now().Sub(b.origin)
	if elapsed < b.lastMono {
		return b.lastMono
	}
	b.lastMono = elapsed
	return elapsed
}

func (b *FallbackCircuitBreaker) startHalfOpenLocked(provider string, entry *circuitEntry) *ProbeLease {
	entry.state = CircuitHalfOpen
	entry.probeInFlight = true
	entry.generation++
	return b.newLease(provider, entry.generation, true)
}

func (b *FallbackCircuitBreaker) newLease(provider string, generation uint64, halfOpen bool) *ProbeLease {
	return &ProbeLease{
		breaker:    b,
		provider:   provider,
		generation: generation,
		halfOpen:   halfOpen,
	}
}

func (b *FallbackCircuitBreaker) applyFailureLocked(entry *circuitEntry, cooldown time.Duration) bool {
	now := b.elapsedLocked()
	wait := cooldown
	if wait <= 0 {
		wait = b.cooldown
	}
	if entry.state == CircuitHalfOpen {
		entry.state = CircuitOpen
		entry.probeInFlight = false
		entry.openUntil = now + wait
		entry.generation++
		return true
	}
	entry.failures++
	if entry.failures >= b.failureThreshold {
		entry.state = CircuitOpen
		entry.openUntil = now + wait
		entry.generation++
		return true
	}
	return false
}

func IsTransientBlip(status int, body []byte, err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if status == 0 && err != nil {
		status = extractModelError(err).Status
	}
	if pool.ClassifyFailure(status, body, err) != pool.FailureNone {
		return false
	}
	return isTransientRetryError(status, err)
}

func shouldTripBreaker(failure model.Error, err error) bool {
	if err == nil || IsTransientBlip(failure.Status, failure.Body, err) {
		return false
	}
	if failure.Status == http.StatusBadRequest || model.Classify(failure.Status, failure.Body) == model.Overflow {
		return false
	}
	if poolErr, ok := errors.AsType[*pool.ExhaustedError](err); ok {
		return hasOutageSlot(poolErr.Slots)
	}
	return true
}

func hasOutageSlot(slots []pool.SlotSummary) bool {
	for _, slot := range slots {
		switch slot.Status {
		case pool.SlotRateLimited, pool.SlotQuotaExhausted, pool.SlotExpired:
			return true
		case pool.SlotReady, pool.SlotReserved:
		}
	}
	return false
}
