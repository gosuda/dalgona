//go:build gui

package main

import (
	"math"
	"runtime/debug"
	"testing"
)

func TestComputeMemoryLimit(t *testing.T) {
	cases := []struct {
		name  string
		total uint64
		want  int64
	}{
		{name: "unknown fallback", total: 0, want: defaultMemoryLimit},
		{name: "small host floor", total: 512 << 20, want: minMemoryLimit},
		{name: "floor boundary minus 4", total: (uint64(minMemoryLimit) * 4) - 4, want: minMemoryLimit},
		{name: "floor boundary exact", total: uint64(minMemoryLimit) * 4, want: minMemoryLimit},
		{name: "floor boundary plus 4", total: (uint64(minMemoryLimit) * 4) + 4, want: minMemoryLimit + 1},
		{name: "mid host quarter", total: 8 << 30, want: 2 << 30},
		{name: "ceiling boundary minus 4", total: (uint64(maxMemoryLimit) * 4) - 4, want: maxMemoryLimit - 1},
		{name: "ceiling boundary exact", total: uint64(maxMemoryLimit) * 4, want: maxMemoryLimit},
		{name: "large host cap", total: 32 << 30, want: maxMemoryLimit},
		{name: "max uint64 overflow safe", total: math.MaxUint64, want: maxMemoryLimit},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := computeMemoryLimit(tc.total); got != tc.want {
				t.Fatalf("computeMemoryLimit(%d) = %d, want %d", tc.total, got, tc.want)
			}
		})
	}
}

func TestParseMemoryInputs(t *testing.T) {
	meminfo := "MemTotal:       16384000 kB\nMemFree:         8000000 kB\n"
	if got, ok := parseMemInfoTotal(meminfo); !ok || got != 16384000*1024 {
		t.Fatalf("parseMemInfoTotal = (%d, %v), want (%d, true)", got, ok, uint64(16384000*1024))
	}
	if _, ok := parseMemInfoTotal("MemFree: 100 kB\n"); ok {
		t.Fatal("parseMemInfoTotal accepted missing MemTotal")
	}
	if _, ok := parseCgroupLimit("max\n"); ok {
		t.Fatal("parseCgroupLimit accepted max")
	}
	if _, ok := parseCgroupLimit("9223372036854771712\n"); ok {
		t.Fatal("parseCgroupLimit accepted uncapped kernel sentinel")
	}
	if got, ok := parseCgroupLimit("2147483648\n"); !ok || got != 2<<30 {
		t.Fatalf("parseCgroupLimit = (%d, %v), want (%d, true)", got, ok, uint64(2<<30))
	}
}

func TestApplyMemoryLimitHonorsEnvAndSetsAdaptiveLimit(t *testing.T) {
	prev := debug.SetMemoryLimit(-1)
	t.Cleanup(func() { debug.SetMemoryLimit(prev) })

	t.Setenv("GOMEMLIMIT", "512MiB")
	if got, applied := applyMemoryLimit(); applied || got != 0 {
		t.Fatalf("applyMemoryLimit with GOMEMLIMIT set = (%d, %v), want (0, false)", got, applied)
	}

	t.Setenv("GOMEMLIMIT", "")
	got, applied := applyMemoryLimit()
	if !applied || got < minMemoryLimit || got > maxMemoryLimit {
		t.Fatalf("applyMemoryLimit() = (%d, %v), want within [%d, %d]", got, applied, minMemoryLimit, maxMemoryLimit)
	}
	if current := debug.SetMemoryLimit(-1); current != got {
		t.Fatalf("runtime limit = %d, want %d", current, got)
	}
}
