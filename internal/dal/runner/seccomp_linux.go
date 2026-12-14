//go:build linux && (amd64 || arm64)

package runner

import (
	"fmt"
	"math"
	"unsafe"

	"golang.org/x/sys/unix"
)

func socketFloorProgram(auditArch uint32, x32 bool) []unix.SockFilter {
	const (
		load  = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		equal = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		ret   = unix.BPF_RET | unix.BPF_K
	)
	program := []unix.SockFilter{
		{Code: load, K: 4},
		{Code: equal, K: auditArch, Jt: 1},
		{Code: ret, K: unix.SECCOMP_RET_KILL_PROCESS},
		{Code: load, K: 0},
	}
	if x32 {
		program = append(program,
			unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K, K: 0x40000000, Jf: 1},
			unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSYS)},
		)
	}
	return append(program,
		unix.SockFilter{Code: equal, K: unix.SYS_IO_URING_SETUP, Jf: 1},
		unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)},
		unix.SockFilter{Code: equal, K: unix.SYS_SOCKET, Jf: 3},
		unix.SockFilter{Code: load, K: 16},
		unix.SockFilter{Code: equal, K: unix.AF_UNIX, Jt: 1},
		unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EAFNOSUPPORT)},
		unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ALLOW},
	)
}

var installSocketFloor = func() error {
	filters := socketFloorProgram(socketAuditArch, socketX32)
	count := len(filters)
	if count < 1 || count > math.MaxUint16 {
		return fmt.Errorf("install seccomp filter: invalid instruction count %d", count)
	}
	program := unix.SockFprog{Len: uint16(count), Filter: &filters[0]}
	tid, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&program))) //nolint:gosec // seccomp reads the filter program through a raw pointer during this syscall
	if errno != 0 {
		return fmt.Errorf("install seccomp filter: %w", errno)
	}
	if tid != 0 {
		return fmt.Errorf("install seccomp filter: cannot synchronize thread %d", tid)
	}
	return nil
}
