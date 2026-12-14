package decide

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	model "github.com/gosuda/dalgona/llm"
)

type Named struct {
	Client Client
	Model  string
}

type Cooldowns struct {
	mu    sync.Mutex
	until map[string]time.Time
	now   func() time.Time
}

type CooldownError struct {
	Model string
	Until time.Time
}

type FallbackError struct {
	Primary    string
	PrimaryErr error
	Smol       string
	SmolErr    error
	later      []error
}

func NewCooldowns(now func() time.Time) *Cooldowns {
	if now == nil {
		now = time.Now
	}
	return &Cooldowns{until: make(map[string]time.Time), now: now}
}

func (e *CooldownError) Error() string {
	return "cooling down until " + e.Until.UTC().Format(time.RFC3339Nano)
}

func (e *FallbackError) Error() string {
	var text strings.Builder
	_, _ = fmt.Fprintf(&text, "%v; fallback %s: %v", e.PrimaryErr, e.Smol, e.SmolErr)
	for _, err := range e.later {
		text.WriteString("; ")
		text.WriteString(err.Error())
	}
	return text.String()
}

func (e *FallbackError) Unwrap() []error {
	if e.SmolErr == nil {
		return []error{e.PrimaryErr}
	}
	return append([]error{e.PrimaryErr, e.SmolErr}, e.later...)
}

func (e *FallbackError) record(name string, err error) {
	switch {
	case e.PrimaryErr == nil:
		e.Primary, e.PrimaryErr = name, err
	case e.SmolErr == nil:
		e.Smol, e.SmolErr = name, err
	default:
		e.later = append(e.later, fmt.Errorf("fallback %s: %w", name, err))
	}
}

func (c *Cooldowns) active(key string) (time.Time, bool) {
	key = strings.ToLower(key)
	c.mu.Lock()
	defer c.mu.Unlock()
	until, ok := c.until[key]
	if !ok {
		return time.Time{}, false
	}
	if !until.After(c.now()) {
		delete(c.until, key)
		return time.Time{}, false
	}
	return until, true
}

func (c *Cooldowns) set(key string, until time.Time) {
	if key == "" {
		return
	}
	key = strings.ToLower(key)
	c.mu.Lock()
	defer c.mu.Unlock()
	existing, ok := c.until[key]
	if ok && existing.After(until) {
		return
	}
	c.until[key] = until
}

func WithFallback(primary Named, cooldowns *Cooldowns, smol ...Named) Client {
	for len(smol) > 0 && primary.Model != "" && strings.EqualFold(primary.Model, smol[0].Model) {
		smol = smol[1:]
	}
	if primary.Client != nil && len(smol) == 0 {
		return primary.Client
	}
	if cooldowns == nil {
		cooldowns = NewCooldowns(nil)
	}
	return &fallbackClient{primary: primary, smol: smol, cooldowns: cooldowns}
}

type fallbackClient struct {
	primary   Named
	smol      []Named
	cooldowns *Cooldowns
}

func (f *fallbackClient) Ask(ctx context.Context, state jsontext.Value, questions map[string]Question) (Result, error) {
	if err := context.Cause(ctx); err != nil {
		return Result{}, err
	}
	ctx = model.WithRetryWatch(ctx, model.RetryWatch{ReplaySafe: func() bool { return false }})
	var failed FallbackError
	if f.primary.Client != nil {
		result, err := f.attempt(ctx, f.primary, state, questions)
		if cause := context.Cause(ctx); cause != nil {
			return Result{}, cause
		}
		if err == nil {
			return result, nil
		}
		f.recordCooldown(f.primary.Model, err)
		failed.record(f.primary.Model, err)
	}
	return f.askSmol(ctx, state, questions, &failed)
}

func (f *fallbackClient) askSmol(parent context.Context, state jsontext.Value, questions map[string]Question, failed *FallbackError) (Result, error) {
	ctx, cancel := context.WithTimeout(parent, askTimeout)
	defer cancel()
	seen := map[string]bool{strings.ToLower(f.primary.Model): true}
	for _, candidate := range f.smol {
		if ctx.Err() != nil {
			break
		}
		key := strings.ToLower(candidate.Model)
		if key != "" && seen[key] {
			continue
		}
		seen[key] = true
		result, err := f.attempt(ctx, candidate, state, questions)
		if err != nil {
			if parent.Err() == nil && failed.cooldownEligible(err) {
				f.recordCooldown(candidate.Model, err)
			}
			failed.record(candidate.Model, err)
			continue
		}
		if failed.PrimaryErr != nil {
			result.Fallback = failed.Primary + ": " + failed.PrimaryErr.Error()
		}
		return result, nil
	}
	return Result{}, failed.exhausted(ctx)
}

func (e *FallbackError) exhausted(ctx context.Context) error {
	if cause := context.Cause(ctx); cause != nil && (e.PrimaryErr == nil || !errors.Is(e, cause)) {
		e.record("smol", cause)
	}
	if e.SmolErr != nil {
		return e
	}
	if e.PrimaryErr != nil {
		return e.PrimaryErr
	}
	return errors.New("decide: no smol model available")
}

func (f *fallbackClient) attempt(ctx context.Context, candidate Named, state jsontext.Value, questions map[string]Question) (Result, error) {
	if until, ok := f.cooldowns.active(candidate.Model); ok {
		return Result{}, &CooldownError{Model: candidate.Model, Until: until}
	}
	attemptCtx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	result, err := candidate.Client.Ask(attemptCtx, state, questions)
	if err == nil {
		err = validResult(result, questions)
	}
	if cause := context.Cause(attemptCtx); cause != nil && !typedHTTPError(err) {
		return Result{}, cause
	}
	if err != nil {
		return Result{}, err
	}
	return result, nil
}

func (e *FallbackError) cooldownEligible(err error) bool {
	if e.PrimaryErr == nil {
		return true
	}
	typed, ok := errors.AsType[*model.HTTPError](err)
	return ok && typed.Status == http.StatusTooManyRequests
}

func typedHTTPError(err error) bool {
	if _, ok := errors.AsType[*model.HTTPError](err); ok {
		return true
	}
	_, ok := errors.AsType[*HTTPError](err)
	return ok
}

func validResult(result Result, questions map[string]Question) error {
	if result.Model == "" {
		return errAnswer(errors.New("decide: empty answering model"))
	}
	if len(result.Answers) != len(questions) {
		return errAnswer(errors.New("decide: missing answers"))
	}
	for name := range questions {
		if _, ok := result.Answers[name]; !ok {
			return errAnswer(fmt.Errorf("decide: missing answer %q", name))
		}
	}
	return nil
}

func (f *fallbackClient) recordCooldown(name string, err error) {
	if _, skipped := errors.AsType[*CooldownError](err); skipped {
		return
	}
	if errors.Is(err, ErrAnswer) || errors.Is(err, ErrRequest) || errors.Is(err, ErrSignIn) {
		return
	}
	if provider, ok := errors.AsType[*model.HTTPError](err); ok && model.Classify(provider.Status, nil) == model.Auth {
		return
	}
	wait := retryAfterOf(err)
	if wait < cooldownFloor {
		wait = cooldownFloor
	}
	f.cooldowns.set(name, f.cooldowns.now().Add(wait))
}

func retryAfterOf(err error) time.Duration {
	if typed, ok := errors.AsType[*model.HTTPError](err); ok && typed.RetryAfter > 0 {
		return typed.RetryAfter
	}
	if typed, ok := errors.AsType[*HTTPError](err); ok && typed.RetryAfter > 0 {
		return typed.RetryAfter
	}
	return 0
}

const cooldownFloor = 60 * time.Second
