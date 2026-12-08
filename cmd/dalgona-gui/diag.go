//go:build gui

package main

import (
	"context"
	"encoding/json/v2"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"
	"time"
)

const (
	statsLogFile         = "stats.log"
	statsBackupFile      = "stats.log.1"
	defaultStatsInterval = 5 * time.Minute
	statsMaxBytes        = 1 << 20
)

type diagSample struct {
	Time       string `json:"time"`
	Windows    int    `json:"windows"`
	Goroutines int    `json:"goroutines"`
	HeapAlloc  uint64 `json:"heap_alloc"`
	HeapInuse  uint64 `json:"heap_inuse"`
	HeapSys    uint64 `json:"heap_sys"`
	TotalAlloc uint64 `json:"total_alloc"`
	NumGC      uint32 `json:"num_gc"`
	MemLimit   int64  `json:"mem_limit"`
}

type statsLog struct {
	dir      string
	interval time.Duration
	maxBytes int64
	windows  func() int
	now      func() time.Time
	mu       sync.Mutex
	trigger  chan struct{}
}

func newStatsLog(dir string, windows func() int) *statsLog {
	return &statsLog{
		dir:      dir,
		interval: defaultStatsInterval,
		maxBytes: statsMaxBytes,
		windows:  windows,
		now:      time.Now,
		trigger:  make(chan struct{}, 1),
	}
}

func (s *statsLog) start(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	if s == nil || s.dir == "" {
		close(done)
		return done
	}
	go s.run(ctx, done)
	return done
}

func (s *statsLog) run(ctx context.Context, done chan struct{}) {
	defer close(done)
	interval := s.interval
	if interval <= 0 {
		interval = defaultStatsInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.writeLogged()
		case <-s.trigger:
			s.writeLogged()
		}
	}
}

func (s *statsLog) Trigger() {
	if s == nil || s.dir == "" {
		return
	}
	select {
	case s.trigger <- struct{}{}:
	default:
	}
}

func (s *statsLog) writeLogged() {
	if err := s.WriteNow(); err != nil {
		slog.Warn("write GUI stats diagnostics", "error", err)
	}
}

func (s *statsLog) WriteNow() error {
	if s == nil || s.dir == "" {
		return nil
	}
	data, err := json.Marshal(s.sample())
	if err != nil {
		return err
	}
	data = append(data, '\n')
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rotateIfFull()
	path := filepath.Join(s.dir, statsLogFile)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = f.Write(data)
	return err
}

func (s *statsLog) rotateIfFull() {
	if s.maxBytes <= 0 {
		return
	}
	path := filepath.Join(s.dir, statsLogFile)
	info, err := os.Stat(path)
	if err != nil || info.Size() < s.maxBytes {
		return
	}
	_ = os.Rename(path, filepath.Join(s.dir, statsBackupFile))
}

func (s *statsLog) sample() diagSample {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	windows := 0
	if s.windows != nil {
		windows = s.windows()
	}
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	return diagSample{
		Time:       now().UTC().Format(time.RFC3339),
		Windows:    windows,
		Goroutines: runtime.NumGoroutine(),
		HeapAlloc:  ms.HeapAlloc,
		HeapInuse:  ms.HeapInuse,
		HeapSys:    ms.HeapSys,
		TotalAlloc: ms.TotalAlloc,
		NumGC:      ms.NumGC,
		MemLimit:   debug.SetMemoryLimit(-1),
	}
}
