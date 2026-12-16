package battery

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/failure"
	"github.com/gosuda/dalgona/internal/dalgona/report"
)

type plainMasker struct{}

func (plainMasker) MaskWithError(text string) (string, error) { return text, nil }

func reportableFailure(t *testing.T) failure.Record {
	t.Helper()
	record, err := failure.Build(t.Context(), failure.Input{
		Product: "dalgona", Version: "1.0", Class: failure.ClassTool, Tool: "exec", Err: errors.New("exec tool failed"), Origin: failure.OriginMain,
	}, plainMasker{})
	if err != nil {
		t.Fatal(err)
	}
	return record
}

func TestReloadReporterFollowsConsentWithoutRestart(t *testing.T) {
	home := t.TempDir()
	enabled := false
	d := &Daemon{ReporterOpener: func(ctx context.Context, home string) (*report.Reporter, error) {
		if !enabled || !report.ConsentValid(home, "app") {
			return nil, nil
		}
		return report.Open(ctx, report.Options{Home: home, ConsentMethod: "app", Eligibility: report.Eligibility{Origin: failure.OriginMain}})
	}}
	d.openReporter(t.Context(), home, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = d.closeReporter() })
	queued := func() int { return report.Inspect(home, "app", time.Now()).QueueCount }
	requireReportBeforeConsent(t, d, queued)
	if err := report.WriteConsent(home, "app", time.Now()); err != nil {
		t.Fatal(err)
	}
	enabled = true
	d.ReloadReporter()
	requireReportAfterEnabling(t, d, queued)
	enabled = false
	if err := report.Disable(home); err != nil {
		t.Fatal(err)
	}
	d.ReloadReporter()
	requireReportAfterDisabling(t, d, queued)
}

func TestCancelledFailureDoesNotStartTheReporter(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	if err := report.WriteConsent(home, "app", time.Now()); err != nil {
		t.Fatal(err)
	}
	d := &Daemon{reportHome: home, reportLogger: slog.New(slog.DiscardHandler)}
	d.ReporterOpener = func(ctx context.Context, home string) (*report.Reporter, error) {
		return report.Open(ctx, report.Options{Home: home, ConsentMethod: "app", Eligibility: report.Eligibility{Origin: failure.OriginMain}})
	}
	t.Cleanup(func() { _ = d.closeReporter() })
	ctx, stop := context.WithCancel(t.Context())
	stop()
	record := reportableFailure(t)
	if err := d.ReportFailure(ctx, record); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled submission returned %v, want cancellation", err)
	}
	if d.reporter != nil {
		t.Fatal("cancelled submission started a background reporter")
	}
	requireCancelledReporterStartupReleasesLock(t, d, record)
	if err := d.ReportFailure(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	if got := report.Inspect(home, "app", time.Now()).QueueCount; got != 1 {
		t.Fatalf("after cancellation, %d failures queued instead of the one live submission", got)
	}
	active := d.reporter
	if err := d.ReportFailure(ctx, record); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled submission to the live worker returned %v", err)
	}
	if d.reporter != active {
		t.Fatal("a cancelled submission retired the live worker")
	}
}

func requireCancelledReporterStartupReleasesLock(t *testing.T, d *Daemon, record failure.Record) {
	t.Helper()
	open := d.ReporterOpener
	during, cancel := context.WithCancel(t.Context())
	defer cancel()
	d.ReporterOpener = func(ctx context.Context, home string) (*report.Reporter, error) {
		cancel()
		return open(ctx, home)
	}
	if err := d.ReportFailure(during, record); !errors.Is(err, context.Canceled) {
		t.Errorf("cancellation during reporter startup returned %v", err)
	}
	if d.reporter != nil {
		t.Fatal("cancelled reporter startup retained a worker")
	}
	late, abort := context.WithCancel(t.Context())
	defer abort()
	d.ReporterOpener = func(ctx context.Context, home string) (*report.Reporter, error) {
		r, err := open(ctx, home)
		abort()
		return r, err
	}
	if err := d.ReportFailure(late, record); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation after opening returned %v", err)
	}
	probe, err := open(t.Context(), d.reportHome)
	if err != nil {
		t.Fatalf("cancelled startup kept the reporter directory locked: %v", err)
	}
	if err := probe.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	d.ReporterOpener = open
}

func requireReportBeforeConsent(t *testing.T, d *Daemon, queued func() int) {
	t.Helper()
	if err := d.ReportFailure(t.Context(), reportableFailure(t)); err != nil || queued() != 0 {
		t.Fatalf("report before consent: err %v, queued %d", err, queued())
	}
}

func requireReportAfterEnabling(t *testing.T, d *Daemon, queued func() int) {
	t.Helper()
	if err := d.ReportFailure(t.Context(), reportableFailure(t)); err != nil || queued() != 1 {
		t.Fatalf("report after enabling: err %v, queued %d", err, queued())
	}
}

func requireReportAfterDisabling(t *testing.T, d *Daemon, queued func() int) {
	t.Helper()
	if err := d.ReportFailure(t.Context(), reportableFailure(t)); err != nil || queued() != 0 {
		t.Fatalf("report after disabling: err %v, queued %d", err, queued())
	}
}

func TestReloadReporterJoinsAdmittedFailureBeforeQueueDeletion(t *testing.T) {
	home := t.TempDir()
	if err := report.WriteConsent(home, "app", time.Now()); err != nil {
		t.Fatal(err)
	}
	arrived, finish := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(finish) })
	pause := sync.OnceFunc(func() {
		close(arrived)
		<-finish
	})
	enabled := true
	d := &Daemon{ReporterOpener: func(ctx context.Context, home string) (*report.Reporter, error) {
		if !enabled {
			return nil, nil
		}
		return report.Open(ctx, report.Options{Home: home, ConsentMethod: "app", Now: func() time.Time {
			pause()
			return time.Now()
		}})
	}}
	d.openReporter(t.Context(), home, slog.New(slog.DiscardHandler))
	t.Cleanup(func() { _ = d.closeReporter() })
	defer unblock()
	record := reportableFailure(t)
	enqueued := make(chan error, 1)
	go func() { enqueued <- d.ReportFailure(t.Context(), record) }()
	<-arrived
	if d.reportMu.TryLock() {
		d.reportMu.Unlock()
		t.Error("reporter shutdown can pass the admission lock before this enqueue finishes")
	}
	enabled = false
	disabled := make(chan error, 1)
	go func() {
		d.ReloadReporter()
		disabled <- report.Disable(home)
	}()
	unblock()
	if err := errors.Join(<-enqueued, <-disabled); err != nil {
		t.Fatal(err)
	}
	if count := report.Inspect(home, "app", time.Now()).QueueCount; count != 0 {
		t.Fatalf("reports queued after disable = %d, want 0", count)
	}
}
