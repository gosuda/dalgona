//go:build gui

package main

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

const (
	minMemoryLimit     int64  = 256 << 20
	maxMemoryLimit     int64  = 4 << 30
	defaultMemoryLimit int64  = 1 << 30
	memLimitShareDiv   uint64 = 4
	memProbeTimeout           = 500 * time.Millisecond
	memInfoPath               = "/proc/meminfo"
	cgroupV2MaxPath           = "/sys/fs/cgroup/memory.max"
	cgroupV1MaxPath           = "/sys/fs/cgroup/memory/memory.limit_in_bytes"
)

func applyMemoryLimit() (int64, bool) {
	if os.Getenv("GOMEMLIMIT") != "" {
		return 0, false
	}
	total, _ := detectSystemMemory(context.Background())
	limit := computeMemoryLimit(total)
	debug.SetMemoryLimit(limit)
	return limit, true
}

func computeMemoryLimit(total uint64) int64 {
	if total == 0 {
		return defaultMemoryLimit
	}
	share := min(total/memLimitShareDiv, uint64(maxMemoryLimit))
	limit := int64(share)
	return min(max(limit, minMemoryLimit), maxMemoryLimit)
}

func detectSystemMemory(ctx context.Context) (uint64, bool) {
	switch runtime.GOOS {
	case "linux":
		return detectLinuxMemory()
	case "darwin":
		return detectDarwinMemory(ctx)
	default:
		return 0, false
	}
}

func detectLinuxMemory() (uint64, bool) {
	data, err := os.ReadFile(memInfoPath)
	if err != nil {
		return 0, false
	}
	total, ok := parseMemInfoTotal(string(data))
	if !ok {
		return 0, false
	}
	for _, path := range []string{cgroupV2MaxPath, cgroupV1MaxPath} {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if cg, valid := parseCgroupLimit(string(raw)); valid && cg < total {
			total = cg
		}
	}
	return total, true
}

func detectDarwinMemory(ctx context.Context) (uint64, bool) {
	probeCtx, cancel := context.WithTimeout(ctx, memProbeTimeout)
	defer cancel()
	out, err := exec.CommandContext(probeCtx, "/usr/sbin/sysctl", "-n", "hw.memsize").Output()
	if err != nil {
		return 0, false
	}
	return parseCgroupLimit(string(out))
}

func parseMemInfoTotal(text string) (uint64, bool) {
	for line := range strings.SplitSeq(text, "\n") {
		rest, found := strings.CutPrefix(line, "MemTotal:")
		if !found {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return 0, false
		}
		kb, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil || kb == 0 || kb > (^uint64(0))/1024 {
			return 0, false
		}
		return kb * 1024, true
	}
	return 0, false
}

func parseCgroupLimit(text string) (uint64, bool) {
	s := strings.TrimSpace(text)
	if s == "" || s == "max" {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || n == 0 || n >= (1<<60) {
		return 0, false
	}
	return n, true
}
