package script_test

import (
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gosuda/dalgona/internal/dal/script"
)

const sleepRefusal = "ctx.sleep: seconds must be non-negative and finite"

type sleepRun struct {
	journal *journal
	outcome reply
	started time.Time
	elapsed time.Duration
}

func runSleepScript(t *testing.T, src string) sleepRun {
	t.Helper()
	j := newJournal(echoTool)
	started := time.Now()
	got := runSharedCell(t.Context(), t, j, "sleep", src)
	return sleepRun{journal: j, outcome: got, started: started, elapsed: time.Since(started)}
}

func TestCtxSleepAcceptsIntegerAndFloatSeconds(t *testing.T) {
	cases := []struct {
		name string
		src  string
		wait time.Duration
	}{
		{"integer", "ctx.sleep(2)", 2 * time.Second},
		{"float", "ctx.sleep(2.0)", 2 * time.Second},
		{"keyword integer", "ctx.sleep(seconds = 2)", 2 * time.Second},
		{"fraction", "ctx.sleep(0.25)", 250 * time.Millisecond},
		{"zero integer", "ctx.sleep(0)", 0},
		{"zero float", "ctx.sleep(0.0)", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				assertSlept(t, runSleepScript(t, tc.src), tc.wait)
			})
		})
	}
}

func assertSlept(t *testing.T, got sleepRun, wait time.Duration) {
	t.Helper()
	if got.outcome.Status != "completed" {
		t.Fatalf("status = %s, error = %+v, want completed", got.outcome.Status, got.outcome.Error)
	}
	if got.elapsed != wait {
		t.Fatalf("waited %v of fake time, want exactly %v", got.elapsed, wait)
	}
	rec, ok := got.journal.Lookup("sleep", 1)
	if !ok || rec.Op != script.OpSleep {
		t.Fatalf("effect 1 = %+v, %v, want one sleep effect", rec, ok)
	}
	if want := script.ArgsSHA(strconv.AppendInt(nil, int64(wait), 10)); rec.ArgsSHA != want {
		t.Fatalf("effect 1 args sha = %s, want the sha of %d ns", rec.ArgsSHA, int64(wait))
	}
	if want := strconv.FormatInt(got.started.Add(wait).UnixNano(), 10); string(rec.Result) != want {
		t.Fatalf("effect 1 deadline = %s, want %s", rec.Result, want)
	}
}

func TestEvalSleepRejectsUnrepresentableDurationOrDeadline(t *testing.T) {
	for _, tc := range []struct{ name, args string }{
		{"js/ctx/duration", `{"lang":"js","code":"ctx.sleep(1e20)"}`},
		{"js/ctx/deadline", `{"lang":"js","code":"ctx.sleep(9e9)"}`},
		{"starlark/ctx/duration", `{"code":"ctx.sleep(1e20)"}`},
		{"starlark/ctx/deadline", `{"code":"ctx.sleep(9e9)"}`},
		{"starlark/time/duration", `{"code":"time.sleep(1e20)"}`},
		{"starlark/time/deadline", `{"code":"time.sleep(9e9)"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				j := newJournal(echoTool)
				started := time.Now()
				got := runEval(t.Context(), t, jsEval(t, j), "sleep", tc.args)
				if got.Status != "failed" || errorCode(got) != "error" || got.Error.Stage != "run" {
					t.Errorf("status = %s, error = %+v, want failed error at run", got.Status, got.Error)
				}
				if elapsed := time.Since(started); elapsed != 0 {
					t.Errorf("refused sleep waited %v of fake time, want none", elapsed)
				}
				if rec, ok := j.Lookup("sleep", 1); ok {
					t.Errorf("refused sleep journaled effect %+v, want none", rec)
				}
			})
		})
	}
}

func TestEvalSleepReplaysWhenFreshDeadlineWouldOverflow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const src = "ctx.sleep(5e9)"
		first := runSleepScript(t, src)
		assertSlept(t, first, 5e9*time.Second)
		original, _ := first.journal.Lookup("sleep", 1)

		started := time.Now()
		got := runSharedCell(t.Context(), t, first.journal, "sleep", src)
		if got.Status != "completed" {
			t.Fatalf("replay status = %s, error = %+v, want completed", got.Status, got.Error)
		}
		if elapsed := time.Since(started); elapsed != 0 {
			t.Fatalf("replay waited %v of fake time, want none", elapsed)
		}
		if rec, ok := first.journal.Lookup("sleep", 1); !ok || string(rec.Result) != string(original.Result) {
			t.Fatalf("replayed deadline = %s, want original %s", rec.Result, original.Result)
		}
	})
}

func TestCtxSleepRefusesWhatIsNotANonNegativeFiniteNumber(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{"negative integer", "ctx.sleep(-1)", sleepRefusal},
		{"negative float", "ctx.sleep(-0.5)", sleepRefusal},
		{"nan", `ctx.sleep(float("nan"))`, sleepRefusal},
		{"infinity", `ctx.sleep(float("inf"))`, sleepRefusal},
		{"negative infinity", `ctx.sleep(-float("inf"))`, sleepRefusal},
		{"integer beyond float range", "ctx.sleep(1" + strings.Repeat("0", 400) + ")", sleepRefusal},
		{"string", `ctx.sleep("2")`, "ctx.sleep: for parameter seconds: got string, want number"},
		{"none", "ctx.sleep(None)", "ctx.sleep: for parameter seconds: got NoneType, want number"},
		{"bool", "ctx.sleep(True)", "ctx.sleep: for parameter seconds: got bool, want number"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				got := runSleepScript(t, tc.src)
				failure := got.outcome.Error
				if got.outcome.Status != "failed" || failure.Code != "error" || failure.Stage != "run" || failure.Message != tc.want {
					t.Fatalf("outcome = %s %+v, want failed error at run with message %q", got.outcome.Status, failure, tc.want)
				}
				if got.elapsed != 0 {
					t.Fatalf("refused call waited %v of fake time, want none", got.elapsed)
				}
				if rec, ok := got.journal.Lookup("sleep", 1); ok {
					t.Fatalf("refused call journaled effect %+v, want none", rec)
				}
			})
		})
	}
}
