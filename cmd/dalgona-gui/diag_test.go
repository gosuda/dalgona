//go:build gui

package main

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStatsLogWriteNowAndSampleFormat(t *testing.T) {
	dir := t.TempDir()
	fixed := time.Date(2026, 5, 1, 12, 30, 0, 0, time.UTC)
	s := newStatsLog(dir, func() int { return 2 })
	s.now = func() time.Time { return fixed }

	if err := s.WriteNow(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, statsLogFile))
	if err != nil {
		t.Fatal(err)
	}
	var got diagSample
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &got); err != nil {
		t.Fatalf("unmarshal stats line %q: %v", raw, err)
	}
	if got.Time != "2026-05-01T12:30:00Z" || got.Windows != 2 || got.Goroutines <= 0 || got.HeapSys == 0 {
		t.Fatalf("unexpected diagnostic sample: %+v", got)
	}
}

func TestStatsLogPeriodicAndOnDemandTrigger(t *testing.T) {
	dir := t.TempDir()
	s := newStatsLog(dir, func() int { return 1 })
	s.interval = 5 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := s.start(ctx)
	s.Trigger()

	lines := awaitStatsLines(t, filepath.Join(dir, statsLogFile), 2)
	cancel()
	<-done
	assertStatsLinesValid(t, lines)
}

func awaitStatsLines(t *testing.T, path string, want int) []string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(path); err == nil {
			if lines := strings.Split(strings.TrimSpace(string(raw)), "\n"); len(lines) >= want {
				return lines
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("stats.log did not record %d samples", want)
	return nil
}

func assertStatsLinesValid(t *testing.T, lines []string) {
	t.Helper()
	for i, line := range lines {
		var sample diagSample
		if err := json.Unmarshal([]byte(line), &sample); err != nil {
			t.Fatalf("line %d invalid json: %v", i, err)
		}
	}
}

func TestStatsLogRotatesAtMaxBytes(t *testing.T) {
	dir := t.TempDir()
	s := newStatsLog(dir, nil)
	s.maxBytes = 200
	for range 10 {
		if err := s.WriteNow(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, statsBackupFile)); err != nil {
		t.Fatalf("expected rotated stats backup: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, statsLogFile))
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() > 512 {
		t.Fatalf("active stats.log size = %d after rotation, expected bounded growth", info.Size())
	}
}
