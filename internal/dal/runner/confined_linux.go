//go:build linux

package runner

import "sync"

var confinedShimPIDs = struct {
	mu   sync.RWMutex
	pids map[int]struct{}
}{pids: map[int]struct{}{}}

func RegisterConfinedShimPID(pid int) {
	if pid <= 0 {
		return
	}
	confinedShimPIDs.mu.Lock()
	confinedShimPIDs.pids[pid] = struct{}{}
	confinedShimPIDs.mu.Unlock()
}

func UnregisterConfinedShimPID(pid int) {
	if pid <= 0 {
		return
	}
	confinedShimPIDs.mu.Lock()
	delete(confinedShimPIDs.pids, pid)
	confinedShimPIDs.mu.Unlock()
}

func IsConfinedShimPID(pid int) bool {
	if pid <= 0 {
		return false
	}
	confinedShimPIDs.mu.RLock()
	_, ok := confinedShimPIDs.pids[pid]
	confinedShimPIDs.mu.RUnlock()
	return ok
}
