//go:build linux

package runner

import (
	"bytes"
	"errors"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

type procStat struct {
	state   string
	ppid    int
	pgrp    int
	session int
	start   uint64
}

type runTarget struct {
	shimPID  int
	pgid     int
	runID    string
	minStart uint64
}

func enableSubreaper() {
	_ = unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0)
}

func reapChildren() {
	var status unix.WaitStatus
	for {
		pid, err := unix.Wait4(-1, &status, unix.WNOHANG, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil || pid <= 0 {
			return
		}
	}
}

func scanProcPIDs(visit func(int) bool) bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, entry := range entries {
		pid, convErr := strconv.Atoi(entry.Name())
		if convErr != nil {
			continue
		}
		if !visit(pid) {
			return false
		}
	}
	return true
}

func processGroupDrained(pgid int) bool {
	return scanProcPIDs(func(pid int) bool {
		return !memberRunsGroup(pid, pgid)
	})
}

func runDescendantsStopped(target runTarget) bool {
	return scanProcPIDs(func(pid int) bool {
		return !isRunDescendant(pid, target)
	})
}

func runDescendantPIDs(target runTarget) []int {
	var pids []int
	_ = scanProcPIDs(func(pid int) bool {
		if isEscapedDescendant(pid, target) {
			pids = append(pids, pid)
		}
		return true
	})
	return pids
}

func memberRunsGroup(pid int, pgid int) bool {
	stat, ok := readProcStat(pid)
	return ok && stat.pgrp == pgid && stat.state != "Z"
}

func isProtectedCandidate(pid int, target runTarget) bool {
	return pid <= 1 || pid == target.shimPID || pid == os.Getpid() || pid == os.Getppid()
}

func eligibleProcStat(pid int, target runTarget) (procStat, bool) {
	if isProtectedCandidate(pid, target) {
		return procStat{}, false
	}
	stat, ok := readProcStat(pid)
	if !ok || stat.state == "Z" || stat.ppid == 2 {
		return procStat{}, false
	}
	if target.minStart > 0 && stat.start < target.minStart {
		return procStat{}, false
	}
	return stat, true
}

func isRunDescendant(pid int, target runTarget) bool {
	stat, ok := eligibleProcStat(pid, target)
	if !ok {
		return false
	}
	if target.pgid > 0 && stat.pgrp == target.pgid {
		return true
	}
	return matchesEscapedTarget(pid, stat, target)
}

func isEscapedDescendant(pid int, target runTarget) bool {
	stat, ok := eligibleProcStat(pid, target)
	if !ok {
		return false
	}
	if target.pgid > 0 && stat.pgrp == target.pgid {
		return false
	}
	return matchesEscapedTarget(pid, stat, target)
}

func matchesEscapedTarget(pid int, stat procStat, target runTarget) bool {
	if target.pgid > 0 && stat.session == target.pgid {
		return true
	}
	return processHasRunID(pid, target.runID)
}

func processHasRunID(pid int, runID string) bool {
	if runID == "" {
		return false
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil {
		return false
	}
	needle := []byte(runIDEnvironment + "=" + runID)
	for entry := range bytes.SplitSeq(data, []byte{0}) {
		if bytes.Equal(entry, needle) {
			return true
		}
	}
	return false
}

func readProcStat(pid int) (procStat, bool) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return procStat{}, false
	}
	_, fieldsText, found := strings.CutLast(string(data), ")")
	if !found {
		return procStat{}, false
	}
	fields := strings.Fields(fieldsText)
	if len(fields) <= 19 {
		return procStat{}, false
	}
	return parseProcStatFields(fields)
}

func parseProcStatFields(fields []string) (procStat, bool) {
	ppid, err1 := strconv.Atoi(fields[1])
	pgrp, err2 := strconv.Atoi(fields[2])
	session, err3 := strconv.Atoi(fields[3])
	start, err4 := strconv.ParseUint(fields[19], 10, 64)
	if errors.Join(err1, err2, err3, err4) != nil {
		return procStat{}, false
	}
	return procStat{state: fields[0], ppid: ppid, pgrp: pgrp, session: session, start: start}, true
}
