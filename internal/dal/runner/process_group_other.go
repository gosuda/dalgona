//go:build !windows && !darwin && !linux

package runner

func processGroupDrained(pgid int) bool {
	return false
}

type runTarget struct {
	shimPID  int
	pgid     int
	runID    string
	minStart uint64
}

func enableSubreaper() {}

func reapChildren() {}

func runDescendantPIDs(runTarget) []int { return nil }

func runDescendantsStopped(runTarget) bool { return true }
