package remote

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent/event"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dalgona/sandboxsvc"
	"github.com/gosuda/dalgona/internal/dalgona/sandboxsvc/fake"
)

const replacedLine = "box box-x was replaced; unpulled box changes are lost"

func TestCloudflareAttachUploadsAgainWhenBaselineIsMissing(t *testing.T) {
	if _, err := os.Stat(baselineFile); err == nil {
		t.Skipf("host has %s; the fake box cannot lose it", baselineFile)
	}
	ctx := t.Context()
	store := openJournal(t)
	b, box := newFakeBinder(t, store)
	var out bytes.Buffer
	b.opts.Out = &out
	b.opts.Config.Runners["box"] = config.RunnerSpec{Service: "cloudflare"}
	_, err := box.svc.Create(ctx, sandboxsvc.Spec{Name: "box-x"})
	must(t, err)
	old := event.RunnerBound{Runner: "box", Service: "cloudflare", BoxID: "box-x", Baseline: "old-baseline"}
	startThread(t, store, "thread-a", t.TempDir())
	must(t, appendEvents(ctx, store, "thread-a", old))

	box.use(ctx, t, "thread-a")

	if box.uploads != 1 {
		t.Fatalf("uploads = %d, want 1", box.uploads)
	}
	requireBindings(t, store, "thread-a", old, event.RunnerBound{Runner: "box", Service: "cloudflare", BoxID: "box-x", Baseline: "baseline-1"})
	if got := out.String(); got != replacedLine+"\n" {
		t.Fatalf("Options.Out = %q, want %q", got, replacedLine+"\n")
	}
	if !box.logs.has(replacedLine) {
		t.Fatalf("missing log %q in %q", replacedLine, box.logs.messages)
	}
	if box.svc.CreateCount() != 1 {
		t.Fatalf("creates = %d, want only the existing box", box.svc.CreateCount())
	}
}

type baselineRunner struct {
	runner.Runner
	err   error
	paths []string
}

func (r *baselineRunner) Stat(_ context.Context, p string) (runner.FileInfo, error) {
	r.paths = append(r.paths, p)
	return runner.FileInfo{}, r.err
}

type reconcileCase struct {
	name         string
	service      string
	statErr      error
	wantStats    []string
	wantUploads  int
	wantBaseline string
	wantOut      string
	wantErr      error
}

func TestReconcileUploadsOnlyForMissingCloudflareBaseline(t *testing.T) {
	statErr := errors.New("stat failed")
	baseline := []string{"/workspace/.dalgona-baseline"}
	tests := []reconcileCase{
		{name: "cloudflare baseline present", service: "cloudflare", wantStats: baseline, wantBaseline: "old-baseline"},
		{name: "cloudflare baseline missing", service: "cloudflare", statErr: fs.ErrNotExist, wantStats: baseline, wantUploads: 1, wantBaseline: "baseline-1", wantOut: "box box-y was replaced; unpulled box changes are lost\n"},
		{name: "cloudflare stat failure", service: "cloudflare", statErr: statErr, wantStats: baseline, wantBaseline: "old-baseline", wantErr: statErr},
		{name: "other service", service: "modal", statErr: fs.ErrNotExist, wantBaseline: "old-baseline"},
	}
	for _, test := range tests {
		t.Run(test.name, test.run)
	}
}

func (test reconcileCase) run(t *testing.T) {
	b, box := newFakeBinder(t, openJournal(t))
	var out bytes.Buffer
	b.opts.Out = &out
	up := &baselineRunner{err: test.statErr}
	r := &boxRunner{b: b, thread: "thread-a", name: "box"}
	bound := event.RunnerBound{Runner: "box", Service: test.service, BoxID: "box-x", Baseline: "old-baseline"}
	got, err := r.reconcile(t.Context(), up, t.TempDir(), bound, "box-y")
	if !errors.Is(err, test.wantErr) || (err != nil) != (test.wantErr != nil) {
		t.Fatalf("reconcile error = %v, want %v", err, test.wantErr)
	}
	want := event.RunnerBound{Runner: "box", Service: test.service, BoxID: "box-y", Baseline: test.wantBaseline}
	if got != want {
		t.Fatalf("reconcile bound = %+v, want %+v", got, want)
	}
	if !slices.Equal(up.paths, test.wantStats) {
		t.Fatalf("stat paths = %q, want %q", up.paths, test.wantStats)
	}
	if box.uploads != test.wantUploads {
		t.Fatalf("uploads = %d, want %d", box.uploads, test.wantUploads)
	}
	if out.String() != test.wantOut {
		t.Fatalf("Options.Out = %q, want %q", out.String(), test.wantOut)
	}
}

const cutMarker = "cut-probe"

type cuttingService struct {
	*fake.Service
	attaches atomic.Int32
	attempts atomic.Int32
	cuts     atomic.Int32
}

func (s *cuttingService) Attach(ctx context.Context, id string) (string, error) {
	s.attaches.Add(1)
	return s.Service.Attach(ctx, id)
}

func (s *cuttingService) Connect(ctx context.Context, id string, endpoint sandboxsvc.Endpoint) (io.ReadWriteCloser, error) {
	conn, err := s.Service.Connect(ctx, id, endpoint)
	if err != nil {
		return nil, err
	}
	return &cuttingConn{ReadWriteCloser: conn, svc: s}, nil
}

type cuttingConn struct {
	io.ReadWriteCloser
	svc *cuttingService
}

func (c *cuttingConn) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte(cutMarker)) {
		c.svc.attempts.Add(1)
		if c.svc.cuts.Add(-1) >= 0 {
			_ = c.Close()
			return 0, io.ErrClosedPipe
		}
	}
	return c.ReadWriteCloser.Write(p)
}

type deadStreamCase struct {
	name         string
	cuts         int32
	file         string
	wantOK       bool
	wantMissing  bool
	wantAttempts int32
	wantAttaches int32
}

func TestDeadStreamReconnectsAndRetriesTheCallOnce(t *testing.T) {
	tests := []deadStreamCase{
		{name: "live stream", file: cutMarker, wantOK: true, wantAttempts: 1, wantAttaches: 1},
		{name: "live stream failure", file: cutMarker + "-missing", wantMissing: true, wantAttempts: 1, wantAttaches: 1},
		{name: "stream dies once", cuts: 1, file: cutMarker, wantOK: true, wantAttempts: 2, wantAttaches: 2},
		{name: "stream dies twice", cuts: 2, file: cutMarker, wantAttempts: 2, wantAttaches: 2},
	}
	for _, test := range tests {
		t.Run(test.name, test.run)
	}
}

func (test deadStreamCase) run(t *testing.T) {
	ctx := t.Context()
	store := openJournal(t)
	b, box := newFakeBinder(t, store)
	svc := &cuttingService{Service: box.svc}
	b.services = registryOf(func(context.Context, config.RunnerSpec) (sandboxsvc.Service, error) { return svc, nil })
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, cutMarker), []byte("x"), 0o600))
	startThread(t, store, "thread-a", t.TempDir())
	r := openRunner(ctx, t, b, "thread-a")
	defer func() { _ = r.Close() }()
	_, err := r.Stat(ctx, dir)
	must(t, err)
	if got := svc.attaches.Load(); got != 1 {
		t.Fatalf("attaches after bind = %d, want 1", got)
	}
	svc.cuts.Store(test.cuts)
	_, err = r.Stat(ctx, filepath.Join(dir, test.file))
	if (err == nil) != test.wantOK || errors.Is(err, fs.ErrNotExist) != test.wantMissing {
		t.Fatalf("Stat error = %v, want success %v and missing file %v", err, test.wantOK, test.wantMissing)
	}
	if got := svc.attempts.Load(); got != test.wantAttempts {
		t.Fatalf("call attempts = %d, want %d", got, test.wantAttempts)
	}
	if got := svc.attaches.Load(); got != test.wantAttaches {
		t.Fatalf("attaches = %d, want %d", got, test.wantAttaches)
	}
	if box.svc.CreateCount() != 1 {
		t.Fatalf("creates = %d, want 1", box.svc.CreateCount())
	}
	requireBindings(t, store, "thread-a", event.RunnerBound{Runner: "box", Service: "fake", BoxID: "dalgona-thread-a", Baseline: "baseline-1"})
}
