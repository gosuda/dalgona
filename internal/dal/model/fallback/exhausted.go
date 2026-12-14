package fallback

import (
	"errors"
	"fmt"
	"time"

	"github.com/gosuda/dalgona/dal/model"
	"github.com/gosuda/dalgona/internal/dal/auth/pool"
)

func buildExhaustedError(failures []CandidateFailure, now time.Time, product string) *ExhaustedError {
	var earliestProvider string
	var earliestETA time.Duration
	for _, f := range failures {
		eta := candidateETA(f, now)
		if eta > 0 && (earliestETA == 0 || eta < earliestETA) {
			earliestETA = eta
			earliestProvider = f.Candidate.Provider
		}
	}
	return &ExhaustedError{
		Failures:         failures,
		EarliestProvider: earliestProvider,
		EarliestETA:      earliestETA,
		RecoveryCommand:  recoveryCommandFor(failures, earliestProvider, product),
	}
}

func candidateETA(f CandidateFailure, now time.Time) time.Duration {
	if f.RetryAfter > 0 {
		return f.RetryAfter
	}
	if !f.CooldownUntil.IsZero() && f.CooldownUntil.After(now) {
		return f.CooldownUntil.Sub(now)
	}
	return 0
}

func failureCooldown(err error, failure model.Error, now time.Time) time.Duration {
	best := extractRetryAfter(err, failure.Err)
	if poolErr, ok := errors.AsType[*pool.ExhaustedError](err); ok {
		if slotWait := earliestSlotCooldown(poolErr.Slots, now); slotWait > 0 && (best == 0 || slotWait < best) {
			best = slotWait
		}
	}
	return best
}

func earliestSlotCooldown(slots []pool.SlotSummary, now time.Time) time.Duration {
	var best time.Duration
	for _, slot := range slots {
		if slot.Until.IsZero() || !slot.Until.After(now) {
			continue
		}
		wait := slot.Until.Sub(now)
		if best == 0 || wait < best {
			best = wait
		}
	}
	return best
}

func recoveryCommandFor(failures []CandidateFailure, earliestProvider, product string) string {
	if len(failures) == 0 {
		return "/preset or /login"
	}
	if allOverflowFailures(failures) {
		return "/compact or /preset"
	}
	if allReservedFailures(failures) {
		return "/preset or adjust usage_reserve_pct"
	}
	login := product + " login "
	if authProv := firstAuthFailureProvider(failures); authProv != "" && earliestProvider == "" {
		return login + authProv
	}
	if earliestProvider != "" {
		return login + earliestProvider + " --add or /preset"
	}
	if prov := failures[0].Candidate.Provider; prov != "" {
		return login + prov + " or /preset"
	}
	return "/preset or /login"
}

func allOverflowFailures(failures []CandidateFailure) bool {
	for _, f := range failures {
		if model.Classify(f.Failure.Status, f.Failure.Body) != model.Overflow {
			return false
		}
	}
	return len(failures) > 0
}

func allReservedFailures(failures []CandidateFailure) bool {
	if len(failures) == 0 {
		return false
	}
	for _, f := range failures {
		poolErr, ok := poolExhaustedOf(f)
		if !ok || !isAllReservedSlots(poolErr.Slots) {
			return false
		}
	}
	return true
}

func isAllReservedSlots(slots []pool.SlotSummary) bool {
	if len(slots) == 0 {
		return false
	}
	for _, slot := range slots {
		if slot.Status != pool.SlotReserved {
			return false
		}
	}
	return true
}

func firstAuthFailureProvider(failures []CandidateFailure) string {
	for _, f := range failures {
		if isAuthOrMissingFailure(f) && f.Candidate.Provider != "" {
			return f.Candidate.Provider
		}
	}
	return ""
}

func isAuthOrMissingFailure(f CandidateFailure) bool {
	if poolErr, ok := poolExhaustedOf(f); ok {
		return len(poolErr.Slots) == 0 || hasExpiredSlot(poolErr.Slots)
	}
	kind := pool.ClassifyFailure(f.Failure.Status, f.Failure.Body, f.Failure.Err)
	return kind == pool.FailureExpired || kind == pool.FailureAuthRefresh
}

func hasExpiredSlot(slots []pool.SlotSummary) bool {
	for _, slot := range slots {
		if slot.Status == pool.SlotExpired {
			return true
		}
	}
	return false
}

func poolExhaustedOf(f CandidateFailure) (*pool.ExhaustedError, bool) {
	if poolErr, ok := errors.AsType[*pool.ExhaustedError](f.cause); ok {
		return poolErr, true
	}
	return errors.AsType[*pool.ExhaustedError](f.Failure.Err)
}

func formatCooldownETA(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	secs := int((d + time.Second - 1) / time.Second)
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	if secs < 3600 {
		return formatMinutesSeconds(secs)
	}
	return formatHoursMinutes(secs)
}

func formatMinutesSeconds(secs int) string {
	mins := secs / 60
	rem := secs % 60
	if rem == 0 {
		return fmt.Sprintf("%dm", mins)
	}
	return fmt.Sprintf("%dm%02ds", mins, rem)
}

func formatHoursMinutes(secs int) string {
	hours := secs / 3600
	mins := (secs % 3600) / 60
	if mins == 0 {
		return fmt.Sprintf("%dh", hours)
	}
	return fmt.Sprintf("%dh%02dm", hours, mins)
}
