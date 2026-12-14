package herdr

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/app"
)

const (
	testPane   = "w1:p1"
	testBinary = "/opt/herdr/bin/herdr"
	clockStart = int64(1_800_000_000_000_000)
)

type fakeHerdr struct {
	mu         sync.Mutex
	calls      [][]string
	binaries   []string
	changed    chan struct{}
	hold       func(ctx context.Context, args []string) error
	splitReply string
	failures   atomic.Int32
}

func newFakeHerdr() *fakeHerdr {
	return &fakeHerdr{changed: make(chan struct{}, 1), splitReply: `{"result":{"pane":{"pane_id":"pane-child"}}}`}
}

func (f *fakeHerdr) run(ctx context.Context, binary string, args []string) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, slices.Clone(args))
	f.binaries = append(f.binaries, binary)
	f.mu.Unlock()
	select {
	case f.changed <- struct{}{}:
	default:
	}
	if f.hold != nil {
		if err := f.hold(ctx, args); err != nil {
			return nil, err
		}
	}
	if args[1] == "split" {
		return []byte(f.splitReply), nil
	}
	return nil, nil
}

func (f *fakeHerdr) logf(string, ...any) {
	f.failures.Add(1)
}

func (f *fakeHerdr) snapshot() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeHerdr) waitCalls(t *testing.T, want int) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for len(f.snapshot()) < want {
		select {
		case <-f.changed:
		case <-deadline:
			t.Fatalf("herdr received %d calls, want %d", len(f.snapshot()), want)
		}
	}
}

func (f *fakeHerdr) setup(product Product) setup {
	_, now := clockAt(clockStart)
	return setup{
		product: product, panes: true, getenv: herdrEnv(nil), run: f.run,
		seq: &sequence{now: now}, limit: time.Minute, logf: f.logf,
	}
}

func (f *fakeHerdr) reporter(product Product) *reporter {
	return f.setup(product).reporter()
}

func clockAt(nanos int64) (*atomic.Int64, func() time.Time) {
	clock := &atomic.Int64{}
	clock.Store(nanos)
	return clock, func() time.Time { return time.Unix(0, clock.Load()) }
}

func herdrEnv(overrides map[string]string) func(string) string {
	vars := map[string]string{
		"HERDR_ENV": "1", "HERDR_PANE_ID": testPane, "HERDR_BIN_PATH": testBinary, "HERDR_SOCKET_PATH": "/run/herdr/test.sock",
	}
	maps.Copy(vars, overrides)
	return func(key string) string { return vars[key] }
}

func holdUntilDone(commands ...string) func(context.Context, []string) error {
	return func(ctx context.Context, args []string) error {
		if !slices.Contains(commands, args[1]) {
			return nil
		}
		<-ctx.Done()
		return ctx.Err()
	}
}

func runTUI(t *testing.T, s setup, drive func(app.TUIOptions)) {
	t.Helper()
	backend := func(_ context.Context, opts app.TUIOptions) error {
		drive(opts)
		return nil
	}
	if err := wrap(backend, s)(t.Context(), app.TUIOptions{}); err != nil {
		t.Fatal(err)
	}
}

func seqArg(offset int64) string {
	return strconv.FormatInt(clockStart+offset, 10)
}

func flagValue(args []string, name string) string {
	head := args
	if end := slices.Index(args, "--"); end >= 0 {
		head = args[:end]
	}
	if i := slices.Index(head, name); i >= 0 && i+1 < len(head) {
		return head[i+1]
	}
	return ""
}

func requireArgv(t *testing.T, got, want [][]string) {
	t.Helper()
	if !slices.EqualFunc(got, want, slices.Equal[[]string]) {
		t.Fatalf("herdr argv:\n%s\nwant:\n%s", formatArgv(got), formatArgv(want))
	}
}

func formatArgv(calls [][]string) string {
	var b strings.Builder
	for _, call := range calls {
		fmt.Fprintf(&b, "%q\n", call)
	}
	return b.String()
}

func TestDalgonaReportsLocalRemoteChildAndReleaseArgv(t *testing.T) {
	t.Parallel()
	f := newFakeHerdr()
	runTUI(t, f.setup(Dalgona), func(opts app.TUIOptions) {
		opts.OnStatus(app.Status{Endpoint: "local", State: "running", Seq: 3, ThreadID: "thread-a"})
		f.waitCalls(t, 1)
		opts.OnStatus(app.Status{Endpoint: "work", Remote: "work", State: "awaiting approval", Seq: 9, ThreadID: "thread-a"})
		f.waitCalls(t, 2)
		opts.OnChildSpawned("thread-child", "/work")
		f.waitCalls(t, 4)
	})
	requireArgv(t, f.snapshot(), [][]string{
		{
			"pane", "report-agent", testPane, "--source", "dalgona", "--agent", "dalgona", "--state", "working", "--seq", seqArg(0),
			"--agent-session-id", "thread-a", "--", "dalgona", "--local", "--resume", "thread-a",
		},
		{
			"pane", "report-agent", testPane, "--source", "dalgona", "--agent", "dalgona", "--state", "blocked", "--message", "Approval required",
			"--seq", seqArg(1), "--agent-session-id", "remote:4:workthread-a", "--", "dalgona", "--remote", "work", "--resume", "thread-a",
		},
		{"pane", "split", testPane, "--direction", "right", "--cwd", "/work", "--no-focus"},
		{"pane", "run", "pane-child", "dalgona --local --resume thread-child"},
		{"pane", "release-agent", testPane, "--source", "dalgona", "--agent", "dalgona", "--seq", seqArg(2)},
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	if slices.ContainsFunc(f.binaries, func(binary string) bool { return binary != testBinary }) {
		t.Fatalf("herdr ran %q, want only HERDR_BIN_PATH %q", f.binaries, testBinary)
	}
}

func TestDalReportsItsOwnIdentityAndResumeCommand(t *testing.T) {
	t.Parallel()
	f := newFakeHerdr()
	s := f.setup(Dal)
	s.panes = false
	runTUI(t, s, func(opts app.TUIOptions) {
		if opts.OnChildSpawned != nil {
			t.Error("dal wired subagent panes into its in-process thread")
		}
		opts.OnStatus(app.Status{Endpoint: "local", State: "awaiting input", Seq: 4, ThreadID: "thread-x"})
	})
	requireArgv(t, f.snapshot(), [][]string{
		{
			"pane", "report-agent", testPane, "--source", "dal", "--agent", "dal", "--state", "blocked", "--message", "Answer required",
			"--seq", seqArg(0), "--agent-session-id", "thread-x", "--", "dal", "--resume", "thread-x",
		},
		{"pane", "release-agent", testPane, "--source", "dal", "--agent", "dal", "--seq", seqArg(1)},
	})
}

func TestStatesMapToWorkingBlockedOrIdleOnly(t *testing.T) {
	t.Parallel()
	cases := []struct{ fault, state, want, message string }{
		{"a running turn reported idle", "running", "working", ""},
		{"an approval wait reported without a message", "awaiting approval", "blocked", "Approval required"},
		{"a question reported idle", "awaiting input", "blocked", "Answer required"},
		{"a finished turn reported done", "idle", "idle", ""},
		{"an interrupted turn reported done", "interrupted", "idle", ""},
		{"a failed turn reported blocked", "failed", "idle", ""},
		{"a lost connection reported blocked", "disconnected", "idle", ""},
	}
	for _, c := range cases {
		t.Run(c.fault, func(t *testing.T) {
			t.Parallel()
			f := newFakeHerdr()
			f.reporter(Dalgona).report(t.Context(), app.Status{Endpoint: "local", State: c.state, ThreadID: "thread-a"})
			args := f.snapshot()[0]
			if got, message := flagValue(args, "--state"), flagValue(args, "--message"); got != c.want || message != c.message {
				t.Fatalf("%q reported --state %q --message %q, want %q %q", c.state, got, message, c.want, c.message)
			}
		})
	}
}

func TestReleaseOnlyAfterThisProcessReported(t *testing.T) {
	t.Parallel()
	refused := errors.New("the interactive interface needs a terminal on stdout")
	cases := []struct {
		fault   string
		backend app.TUIBackend
		want    error
	}{
		{"a release after the terminal check refused the run", func(context.Context, app.TUIOptions) error { return refused }, refused},
		{"a release after a run that never had a thread", func(_ context.Context, opts app.TUIOptions) error {
			opts.OnStatus(app.Status{Endpoint: "local", State: "idle"})
			return nil
		}, nil},
	}
	for _, c := range cases {
		t.Run(c.fault, func(t *testing.T) {
			t.Parallel()
			f := newFakeHerdr()
			if err := wrap(c.backend, f.setup(Dalgona))(t.Context(), app.TUIOptions{}); !errors.Is(err, c.want) {
				t.Fatalf("wrapped backend returned %v, want %v", err, c.want)
			}
			if calls := f.snapshot(); len(calls) != 0 {
				t.Fatalf("unclaimed pane received:\n%s", formatArgv(calls))
			}
		})
	}
}

func TestSeqStrictlyIncreasesAcrossThreadSwitchesAndClockRollback(t *testing.T) {
	t.Parallel()
	f := newFakeHerdr()
	clock, now := clockAt(clockStart)
	s := f.setup(Dalgona)
	s.seq.now = now
	runTUI(t, s, func(opts app.TUIOptions) {
		opts.OnStatus(app.Status{Endpoint: "local", State: "running", Seq: 9, ThreadID: "thread-a"})
		f.waitCalls(t, 1)
		opts.OnStatus(app.Status{Endpoint: "local", State: "idle", Seq: 2, ThreadID: "thread-b"})
		f.waitCalls(t, 2)
	})
	clock.Store(clockStart - time.Hour.Nanoseconds())
	runTUI(t, s, func(opts app.TUIOptions) {
		opts.OnStatus(app.Status{Endpoint: "local", State: "running", Seq: 1, ThreadID: "thread-a"})
	})
	calls := f.snapshot()
	commands := make([]string, 0, len(calls))
	seqs := make([]uint64, 0, len(calls))
	for _, args := range calls {
		seq, err := strconv.ParseUint(flagValue(args, "--seq"), 10, 64)
		if err != nil {
			t.Fatalf("%q has no --seq: %v", args, err)
		}
		commands, seqs = append(commands, args[1]), append(seqs, seq)
	}
	if want := []string{"report-agent", "report-agent", "release-agent", "report-agent", "release-agent"}; !slices.Equal(commands, want) {
		t.Fatalf("commands = %q, want %q; a thread switch must report again and never release", commands, want)
	}
	if seqs[0] != uint64(clockStart) {
		t.Fatalf("first --seq = %d, want the clock %d rather than the journal sequence", seqs[0], clockStart)
	}
	for i := range len(seqs) - 1 {
		if seqs[i+1] <= seqs[i] {
			t.Fatalf("--seq went from %d to %d in %v", seqs[i], seqs[i+1], seqs)
		}
	}
}

func TestResumeBreakingHerdrRulesIsLeftOutOfTheReport(t *testing.T) {
	t.Parallel()
	cases := []struct {
		fault  string
		remote string
		resume []string
	}{
		{"an apostrophe makes herdr reject the whole report", "bob's box", nil},
		{"a control character makes herdr reject the whole report", "box\n2", nil},
		{"an oversized command makes herdr reject the whole report", strings.Repeat("r", resumeMaxBytes), nil},
		{"a space splits one remote name into two arguments", "build box", []string{"dalgona", "--remote", "build box", "--resume", "thread-a"}},
	}
	for _, c := range cases {
		t.Run(c.fault, func(t *testing.T) {
			t.Parallel()
			f := newFakeHerdr()
			f.reporter(Dalgona).report(t.Context(), app.Status{Endpoint: "e", Remote: c.remote, State: "running", ThreadID: "thread-a"})
			args := f.snapshot()[0]
			if flagValue(args, "--state") != "working" {
				t.Fatalf("report lost its state: %q", args)
			}
			var resume []string
			if sep := slices.Index(args, "--"); sep >= 0 {
				resume = args[sep+1:]
			}
			if !slices.Equal(resume, c.resume) || (resume == nil) != (c.resume == nil) {
				t.Fatalf("resume command = %q, want %q", resume, c.resume)
			}
		})
	}
}

func TestValidResumeFollowsHerdrRules(t *testing.T) {
	t.Parallel()
	cases := []struct {
		fault string
		argv  []string
		valid bool
	}{
		{"a plain command refused", []string{"dal", "--resume", "t"}, true},
		{"an empty command accepted", nil, false},
		{"a 65-argument command accepted", slices.Repeat([]string{"dal"}, resumeMaxArgs+1), false},
		{"an 8192-byte command refused", []string{"dal", strings.Repeat("a", resumeMaxBytes-3)}, true},
		{"an 8193-byte command accepted", []string{"dal", strings.Repeat("a", resumeMaxBytes-2)}, false},
		{"an absolute command path accepted", []string{"/usr/bin/dal", "--resume", "t"}, false},
		{"a command that starts with a dash accepted", []string{"-dal"}, false},
		{"a command with a space accepted", []string{"da l"}, false},
		{"a C1 control character accepted", []string{"dal", "a\u0085b"}, false},
		{"invalid UTF-8 accepted", []string{"dal", "\xff"}, false},
	}
	for _, c := range cases {
		if got := validResume(c.argv); got != c.valid {
			t.Errorf("%s: validResume(%q) = %v", c.fault, c.argv, got)
		}
	}
}

func TestInactiveWithoutEveryHerdrVariable(t *testing.T) {
	t.Parallel()
	cases := map[string]map[string]string{
		"a missing HERDR_SOCKET_PATH still reports":      {"HERDR_SOCKET_PATH": ""},
		"a missing HERDR_BIN_PATH falls back to PATH":    {"HERDR_BIN_PATH": ""},
		"a missing HERDR_PANE_ID reports a guessed pane": {"HERDR_PANE_ID": ""},
		"a HERDR_ENV other than 1 still reports":         {"HERDR_ENV": "true"},
	}
	for fault, overrides := range cases {
		t.Run(fault, func(t *testing.T) {
			t.Parallel()
			f := newFakeHerdr()
			s := f.setup(Dalgona)
			s.getenv = herdrEnv(overrides)
			runTUI(t, s, func(opts app.TUIOptions) {
				if opts.OnStatus != nil || opts.OnChildSpawned != nil {
					t.Error("herdr hooks wired outside an active herdr pane")
				}
			})
			if calls := f.snapshot(); len(calls) != 0 {
				t.Fatalf("inactive reporter ran:\n%s", formatArgv(calls))
			}
		})
	}
}

func TestExitCancelsAFullQueueAndStillReleases(t *testing.T) {
	t.Parallel()
	f := newFakeHerdr()
	f.hold = holdUntilDone("report-agent", "split")
	s := f.setup(Dalgona)
	s.limit = 300 * time.Millisecond
	const threads = 20
	var begin time.Time
	runTUI(t, s, func(opts app.TUIOptions) {
		for i := range threads {
			opts.OnStatus(app.Status{Endpoint: "local", State: "running", Seq: 1, ThreadID: "thread-" + strconv.Itoa(i)})
		}
		for i := range paneQueueSize + 10 {
			opts.OnChildSpawned("child-"+strconv.Itoa(i), "/work")
		}
		f.waitCalls(t, 1)
		begin = time.Now()
	})
	waited := time.Since(begin)
	calls := f.snapshot()
	if last := calls[len(calls)-1]; last[1] != "release-agent" || flagValue(last, "--seq") == "" {
		t.Fatalf("a full queue dropped the release:\n%s", formatArgv(calls))
	}
	if waited < s.limit || waited >= threads*s.limit/2 {
		t.Fatalf("exit took %v, want the %v drain and far less than %v of queued reports", waited, s.limit, threads*s.limit)
	}
}

func TestSignalThatEndsTheRunStillReleases(t *testing.T) {
	t.Parallel()
	f := newFakeHerdr()
	f.hold = func(ctx context.Context, _ []string) error { return ctx.Err() }
	signalled, signal := context.WithCancel(t.Context())
	defer signal()
	backend := func(_ context.Context, opts app.TUIOptions) error {
		opts.OnStatus(app.Status{Endpoint: "local", State: "running", Seq: 1, ThreadID: "thread-a"})
		f.waitCalls(t, 1)
		signal()
		return nil
	}
	if err := wrap(backend, f.setup(Dal))(signalled, app.TUIOptions{}); err != nil {
		t.Fatal(err)
	}
	calls := f.snapshot()
	if last := calls[len(calls)-1]; last[1] != "release-agent" || f.failures.Load() != 0 {
		t.Fatalf("a signal that ended the run skipped the release (%d failures):\n%s", f.failures.Load(), formatArgv(calls))
	}
}

func TestSlowHerdrNeverDelaysTheTurn(t *testing.T) {
	t.Parallel()
	f := newFakeHerdr()
	unblock := make(chan struct{})
	f.hold = func(ctx context.Context, args []string) error {
		if args[1] == "release-agent" {
			return nil
		}
		select {
		case <-unblock:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	runTUI(t, f.setup(Dalgona), func(opts app.TUIOptions) {
		opts.OnStatus(app.Status{Endpoint: "local", State: "running", Seq: 1, ThreadID: "thread-a"})
		f.waitCalls(t, 1)
		returned := make(chan struct{})
		go func() {
			defer close(returned)
			for seq := range uint64(100) {
				opts.OnStatus(app.Status{Endpoint: "local", State: "running", Seq: seq + 2, ThreadID: "thread-a"})
				opts.OnChildSpawned("child", "/work")
			}
		}()
		select {
		case <-returned:
		case <-time.After(10 * time.Second):
			t.Error("a slow herdr command blocked the status and child callbacks of a turn")
		}
		close(unblock)
	})
}

func TestHungCommandTimesOutAndLaterWorkRuns(t *testing.T) {
	t.Parallel()
	f := newFakeHerdr()
	f.hold = holdUntilDone("report-agent")
	s := f.setup(Dalgona)
	s.limit = 100 * time.Millisecond
	runTUI(t, s, func(opts app.TUIOptions) {
		opts.OnStatus(app.Status{Endpoint: "local", State: "running", Seq: 1, ThreadID: "thread-a"})
		f.waitCalls(t, 1)
		opts.OnChildSpawned("thread-child", "/work")
		f.waitCalls(t, 3)
	})
	if got := f.failures.Load(); got != 1 {
		t.Fatalf("timed out report logged %d times, want once", got)
	}
}

func TestOnlyTheFirstFailureIsLogged(t *testing.T) {
	t.Parallel()
	f := newFakeHerdr()
	f.hold = func(context.Context, []string) error { return errors.New("herdr exited with status 1") }
	runTUI(t, f.setup(Dalgona), func(opts app.TUIOptions) {
		opts.OnStatus(app.Status{Endpoint: "local", State: "running", Seq: 1, ThreadID: "thread-a"})
		f.waitCalls(t, 1)
		opts.OnStatus(app.Status{Endpoint: "local", State: "idle", Seq: 2, ThreadID: "thread-a"})
		opts.OnChildSpawned("thread-child", "/work")
		f.waitCalls(t, 3)
	})
	if calls := f.snapshot(); len(calls) != 4 || calls[3][1] != "release-agent" {
		t.Fatalf("failing herdr calls:\n%s", formatArgv(calls))
	}
	if got := f.failures.Load(); got != 1 {
		t.Fatalf("failures logged %d times, want once", got)
	}
}

func TestQueueReportsEachObservedTransition(t *testing.T) {
	t.Parallel()
	run3 := app.Status{Endpoint: "local", State: "running", Seq: 3, ThreadID: "thread-a"}
	idle5 := app.Status{Endpoint: "local", State: "idle", Seq: 5, ThreadID: "thread-a"}
	remote3 := app.Status{Endpoint: "work", Remote: "work", State: "running", Seq: 3, ThreadID: "thread-a"}
	cases := []struct {
		fault string
		steps []app.Status
		want  []app.Status
	}{
		{"a repeated status reaches herdr twice", []app.Status{run3, run3}, []app.Status{run3}},
		{"a lower journal sequence replaces a newer state", []app.Status{idle5, run3}, []app.Status{idle5}},
		{
			"a new state at the same journal sequence is lost",
			[]app.Status{run3, {Endpoint: "local", State: "idle", Seq: 3, ThreadID: "thread-a"}},
			[]app.Status{run3, {Endpoint: "local", State: "idle", Seq: 3, ThreadID: "thread-a"}},
		},
		{"a focus return to an equal thread ID on another machine is lost", []app.Status{run3, remote3, run3}, []app.Status{run3, remote3, run3}},
		{
			"a new thread with a lower journal sequence is lost",
			[]app.Status{idle5, {Endpoint: "local", State: "idle", Seq: 1, ThreadID: "thread-b"}},
			[]app.Status{idle5, {Endpoint: "local", State: "idle", Seq: 1, ThreadID: "thread-b"}},
		},
		{"a status without a thread is reported", []app.Status{{Endpoint: "local", State: "idle"}}, nil},
	}
	for _, c := range cases {
		w := newWorker(nil, time.Minute)
		var got []app.Status
		for _, step := range c.steps {
			w.status(step)
			taken, _ := w.take()
			got = append(got, taken...)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: reported %+v, want %+v", c.fault, got, c.want)
		}
	}
}

func TestQueueSendsTheMostRecentlySelectedMachineLast(t *testing.T) {
	t.Parallel()
	w := newWorker(nil, time.Minute)
	a := app.Status{Endpoint: "local", State: "running", Seq: 3, ThreadID: "same-thread"}
	b := app.Status{Endpoint: "remote", Remote: "remote", State: "awaiting approval", Seq: 9, ThreadID: "same-thread"}
	aNew := app.Status{Endpoint: "local", State: "idle", Seq: 4, ThreadID: "same-thread"}
	w.status(a)
	w.status(b)
	w.status(aNew)
	if reports, _ := w.take(); !slices.Equal(reports, []app.Status{b, aNew}) {
		t.Fatalf("queued reports = %+v, want B then the current machine A", reports)
	}
}

func TestQueueDropsPaneRequestsBeyondSixtyFour(t *testing.T) {
	t.Parallel()
	w := newWorker(nil, time.Minute)
	for i := range paneQueueSize + 1 {
		w.childSpawned("child-"+strconv.Itoa(i), "/work")
	}
	_, panes := w.take()
	if len(panes) != paneQueueSize || panes[0].id != "child-0" || panes[paneQueueSize-1].id != "child-63" {
		t.Fatalf("queued %d panes, want child-0 through child-63: %+v", len(panes), panes)
	}
}

func TestWrapKeepsTheCallersHooks(t *testing.T) {
	t.Parallel()
	f := newFakeHerdr()
	var statuses, children int
	backend := func(_ context.Context, opts app.TUIOptions) error {
		opts.OnStatus(app.Status{Endpoint: "local", State: "running", Seq: 1, ThreadID: "thread-a"})
		opts.OnChildSpawned("thread-child", "/work")
		return nil
	}
	opts := app.TUIOptions{OnStatus: func(app.Status) { statuses++ }, OnChildSpawned: func(string, string) { children++ }}
	if err := wrap(backend, f.setup(Dalgona))(t.Context(), opts); err != nil {
		t.Fatal(err)
	}
	if statuses != 1 || children != 1 {
		t.Fatalf("caller hooks saw %d statuses and %d children, want 1 and 1", statuses, children)
	}
	if calls := f.snapshot(); !slices.ContainsFunc(calls, func(args []string) bool { return args[1] == "split" }) {
		t.Fatalf("herdr lost the child pane:\n%s", formatArgv(calls))
	}
}

func TestSubagentPanesOffNeverSplits(t *testing.T) {
	t.Parallel()
	f := newFakeHerdr()
	s := f.setup(Dalgona)
	s.panes = false
	runTUI(t, s, func(opts app.TUIOptions) {
		if opts.OnChildSpawned != nil {
			t.Error("child panes wired although [herdr] subagent_panes is false")
		}
		opts.OnStatus(app.Status{Endpoint: "local", State: "running", Seq: 1, ThreadID: "thread-a"})
	})
	if calls := f.snapshot(); slices.ContainsFunc(calls, func(args []string) bool { return args[1] == "split" }) {
		t.Fatalf("split ran with subagent panes off:\n%s", formatArgv(calls))
	}
}

func TestMalformedSplitResponseSkipsRun(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"a split without a pane runs a command": `{"result":{}}`,
		"an empty pane_id runs a command":       `{"result":{"pane":{"pane_id":""}}}`,
		"a numeric pane_id runs a command":      `{"result":{"pane":{"pane_id":123}}}`,
		"text output runs a command":            `not-json`,
	}
	for fault, payload := range cases {
		t.Run(fault, func(t *testing.T) {
			t.Parallel()
			f := newFakeHerdr()
			f.splitReply = payload
			f.reporter(Dalgona).subagentPane(t.Context(), "child-1", "/workspace")
			requireArgv(t, f.snapshot(), [][]string{{"pane", "split", testPane, "--direction", "right", "--cwd", "/workspace", "--no-focus"}})
			if got := f.failures.Load(); got != 1 {
				t.Fatalf("failure logged %d times, want once", got)
			}
		})
	}
}

func TestUnsafeChildIDNeverReachesThePaneShell(t *testing.T) {
	t.Parallel()
	for _, childID := range []string{"x; rm -rf ~", "$(id)", "a'b", "-rf", ""} {
		f := newFakeHerdr()
		f.reporter(Dalgona).subagentPane(t.Context(), childID, "/workspace")
		if calls := f.snapshot(); len(calls) != 0 || f.failures.Load() != 1 {
			t.Errorf("child %q reached herdr (%d failures logged):\n%s", childID, f.failures.Load(), formatArgv(calls))
		}
	}
}
