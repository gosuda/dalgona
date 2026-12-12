//go:build linux

package client

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestRefuseSandboxedPeer(t *testing.T) {
	readErr := errors.New("daemon: read peer status: gone")
	cases := []struct {
		name          string
		marks         sandboxMarks
		wantSandboxed bool
		wantErr       bool
	}{
		{name: "clean peer connects", marks: sandboxMarks{}, wantSandboxed: false, wantErr: false},
		{name: "sandboxed peer refused", marks: sandboxMarks{peer: true}, wantSandboxed: true, wantErr: true},
		{name: "clean peer connects when daemon marked", marks: sandboxMarks{daemon: true}, wantSandboxed: false, wantErr: false},
		{name: "untracked nnp peer connects when daemon marked", marks: sandboxMarks{peer: true, daemon: true}, wantSandboxed: false, wantErr: false},
		{name: "confined descendant with nnp refused when daemon marked", marks: sandboxMarks{peer: true, daemon: true, confined: true}, wantSandboxed: true, wantErr: true},
		{name: "confined descendant without nnp refused when daemon marked", marks: sandboxMarks{daemon: true, confined: true}, wantSandboxed: true, wantErr: true},
		{name: "confined descendant without nnp refused when daemon unmarked", marks: sandboxMarks{confined: true}, wantSandboxed: true, wantErr: true},
		{name: "confined descendant with nnp refused when daemon unmarked", marks: sandboxMarks{peer: true, confined: true}, wantSandboxed: true, wantErr: true},
		{name: "unreadable peer refused", marks: sandboxMarks{readErr: readErr}, wantSandboxed: false, wantErr: true},
		{name: "unreadable peer refused when daemon marked", marks: sandboxMarks{daemon: true, readErr: readErr}, wantSandboxed: false, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := refuseSandboxedPeer(tc.marks)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("refused clean peer: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("accepted sandboxed peer")
			}
			if got := errors.Is(err, errSandboxed); got != tc.wantSandboxed {
				t.Fatalf("sandboxed=%v, want %v: %v", got, tc.wantSandboxed, err)
			}
		})
	}
}

func TestParseProcStatPPID(t *testing.T) {
	valid := []struct {
		name string
		stat string
		want int
	}{
		{name: "simple comm", stat: "1234 (bash) S 1000 1234 1234 0 -1", want: 1000},
		{name: "spaces and nested parens", stat: "4242 (my (proc) 1) R 9001 4242 4242", want: 9001},
		{name: "newline and parens in comm", stat: "77 (a\n(b) (c)) D 55 77 77", want: 55},
		{name: "empty comm", stat: "10 () S 1 10 10", want: 1},
		{name: "init ppid zero", stat: "1 (systemd) S 0 1 1", want: 0},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseProcStatPPID(tc.stat)
			if err != nil || got != tc.want {
				t.Fatalf("parseProcStatPPID(%q) = %d, %v; want %d, nil", tc.stat, got, err, tc.want)
			}
		})
	}
	invalid := []struct {
		name string
		stat string
	}{
		{name: "empty", stat: ""},
		{name: "no parens", stat: "1234 bash S 10"},
		{name: "unclosed paren", stat: "1234 (bash S 10"},
		{name: "inverted parens", stat: "1234 )bash( S 10"},
		{name: "missing ppid", stat: "1234 (bash) S"},
		{name: "bad state", stat: "1234 (bash) RUN 10"},
		{name: "non numeric ppid", stat: "1234 (bash) S abc"},
		{name: "negative ppid", stat: "1234 (bash) S -5"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if ppid, err := parseProcStatPPID(tc.stat); err == nil {
				t.Fatalf("parseProcStatPPID(%q) = %d, nil; want error", tc.stat, ppid)
			}
		})
	}
}

func TestWalkConfinedAncestry(t *testing.T) {
	statGone := errors.New("stat gone")
	chain := func(parents map[int]int) func(int) (int, error) {
		return func(pid int) (int, error) {
			ppid, ok := parents[pid]
			if !ok {
				return 0, statGone
			}
			return ppid, nil
		}
	}
	deepParents := make(map[int]int, maxPeerAncestryDepth+8)
	for i := 2; i <= maxPeerAncestryDepth+6; i++ {
		deepParents[i] = i + 1
	}
	cases := []struct {
		name     string
		pid      int
		confined int
		parents  map[int]int
		want     bool
		wantErr  bool
	}{
		{name: "direct peer match", pid: 500, confined: 500, parents: map[int]int{}, want: true},
		{name: "multi-hop ancestor match", pid: 500, confined: 200, parents: map[int]int{500: 400, 400: 300, 300: 200, 200: 1}, want: true},
		{name: "clean chain reaches pid 1", pid: 500, confined: 999, parents: map[int]int{500: 400, 400: 1}},
		{name: "clean chain reaches ppid 0", pid: 500, confined: 999, parents: map[int]int{500: 400, 400: 0}},
		{name: "invalid pid fails closed", pid: 0, confined: 999, parents: map[int]int{}, wantErr: true},
		{name: "unreadable intermediate stat fails closed", pid: 500, confined: 999, parents: map[int]int{500: 400}, wantErr: true},
		{name: "self cycle fails closed", pid: 500, confined: 999, parents: map[int]int{500: 500}, wantErr: true},
		{name: "multi-hop cycle fails closed", pid: 500, confined: 999, parents: map[int]int{500: 400, 400: 300, 300: 500}, wantErr: true},
		{name: "depth limit exceeded fails closed", pid: 2, confined: 9999, parents: deepParents, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := walkConfinedAncestry(tc.pid, func(pid int) bool { return pid == tc.confined }, chain(tc.parents))
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("confined = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPeerMarkHoldsThePeerThroughItsPidfd(t *testing.T) {
	gone := errors.New("status gone")
	for _, test := range []struct {
		name     string
		pidfdErr error
		mark     bool
		readErr  error
		aliveErr error
		want     bool
		wantErr  error
		calls    []string
	}{
		{name: "held clean peer", calls: []string{"read", "alive"}},
		{name: "held sandboxed peer", mark: true, want: true, calls: []string{"read", "alive"}},
		{name: "kernel without pidfd uses the pid alone", pidfdErr: unix.ENOPROTOOPT, mark: true, aliveErr: unix.ESRCH, want: true, calls: []string{"read"}},
		{name: "any other pidfd error refuses", pidfdErr: unix.EPERM, wantErr: unix.EPERM},
		{name: "peer exited during the read refuses", aliveErr: unix.ESRCH, wantErr: unix.ESRCH, calls: []string{"read", "alive"}},
		{name: "unreadable status refuses", readErr: gone, wantErr: gone, calls: []string{"read"}},
		{name: "unreadable status refuses without pidfd", pidfdErr: unix.ENOPROTOOPT, readErr: gone, wantErr: gone, calls: []string{"read"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls []string
			got, err := heldPeerRead(test.pidfdErr, func() (bool, error) {
				calls = append(calls, "read")
				return test.mark, test.readErr
			}, func() error {
				calls = append(calls, "alive")
				return test.aliveErr
			})
			if got != test.want || !errors.Is(err, test.wantErr) || (err == nil) != (test.wantErr == nil) {
				t.Fatalf("mark = %v, %v; want %v, %v", got, err, test.want, test.wantErr)
			}
			if !slices.Equal(calls, test.calls) {
				t.Fatalf("checks ran as %v, want %v", calls, test.calls)
			}
		})
	}
}

func TestReadPeerSandboxHoldsPidfdAcrossAncestryWalk(t *testing.T) {
	parents := map[int]int{500: 400, 400: 1}
	t.Run("pidfd alive runs after full ancestry walk and fails closed on ESRCH", func(t *testing.T) {
		var calls []string
		_, err := heldPeerRead(nil, func() (peerProbe, error) {
			return readPeerSandbox(500, true, func(pid int) bool {
				calls = append(calls, "check")
				return false
			}, func(int) (bool, error) {
				calls = append(calls, "nnp")
				return true, nil
			}, func(pid int) (int, error) {
				calls = append(calls, "ppid")
				return parents[pid], nil
			})
		}, func() error {
			calls = append(calls, "alive")
			return unix.ESRCH
		})
		if !errors.Is(err, unix.ESRCH) {
			t.Fatalf("err = %v, want ESRCH", err)
		}
		wantCalls := []string{"nnp", "check", "ppid", "check", "ppid", "check", "alive"}
		if !slices.Equal(calls, wantCalls) {
			t.Fatalf("calls = %v, want %v", calls, wantCalls)
		}
	})
	t.Run("unmarked daemon rejects confined ancestor without nnp", func(t *testing.T) {
		probe, err := readPeerSandbox(500, false, func(pid int) bool { return pid == 400 }, func(int) (bool, error) {
			return false, nil
		}, func(pid int) (int, error) {
			return parents[pid], nil
		})
		if err != nil {
			t.Fatalf("readPeerSandbox err = %v", err)
		}
		if !probe.confined {
			t.Fatal("expected confined=true for unmarked daemon defense in depth")
		}
		if perr := refuseSandboxedPeer(sandboxMarks{peer: probe.noNewPrivs, daemon: false, confined: probe.confined}); !errors.Is(perr, errSandboxed) {
			t.Fatalf("refusal = %v, want errSandboxed", perr)
		}
	})
}

func TestPeerMarkOnARealSocket(t *testing.T) {
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = unix.Close(pair[0]), unix.Close(pair[1]) })
	own, err := unix.PrctlRetInt(unix.PR_GET_NO_NEW_PRIVS, 0, 0, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if probe, markErr := probePeerSandbox(pair[0], os.Getpid(), false, nil); markErr != nil || probe.noNewPrivs != (own == 1) {
		t.Fatalf("mark of this process as its own peer = %+v, %v; want nnp=%v", probe, markErr, own == 1)
	}
	if _, markErr := probePeerSandbox(-1, os.Getpid(), false, nil); !errors.Is(markErr, unix.EBADF) {
		t.Fatalf("a socket that cannot report its peer = %v, want a refusal with EBADF", markErr)
	}
}

func TestConfinedDaemonLogsOneWarning(t *testing.T) {
	var out bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil))) })
	LogConfinedDaemon(false)
	LogConfinedDaemon(false, func(int) bool { return false })
	if out.Len() != 0 {
		t.Fatalf("an unconfined daemon logged %q", out.String())
	}
	LogConfinedDaemon(true)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "level=WARN") || !strings.Contains(lines[0], "sandboxed commands can reach the daemon socket") {
		t.Fatalf("a confined daemon logged %q, want one warning that sandboxed commands can reach the daemon socket", out.String())
	}
	out.Reset()
	LogConfinedDaemon(true, nil)
	if !strings.Contains(out.String(), "sandboxed commands can reach the daemon socket") {
		t.Fatalf("a confined daemon with nil predicate logged %q", out.String())
	}
	out.Reset()
	LogConfinedDaemon(true, func(int) bool { return false })
	wired := strings.TrimSpace(out.String())
	if !strings.Contains(wired, "level=WARN") || !strings.Contains(wired, "refusing peers descended from confined sandboxes") || strings.Contains(wired, "sandboxed commands can reach the daemon socket") {
		t.Fatalf("a confined daemon with predicate logged %q, want truthful ancestry warning", wired)
	}
}

func TestConfinedDaemonVerifyAcceptedPeerNegativeControl(t *testing.T) {
	selfPID := os.Getpid()
	parentPID := os.Getppid()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = unix.Close(pair[0]), unix.Close(pair[1]) })
	if perr := checkPeerSandbox(pair[0], selfPID, true, func(pid int) bool { return pid == selfPID }); !errors.Is(perr, errSandboxed) {
		t.Fatalf("confined peer = %v, want errSandboxed", perr)
	}
	if parentPID > 1 {
		if perr := checkPeerSandbox(pair[0], selfPID, true, func(pid int) bool { return pid == parentPID }); !errors.Is(perr, errSandboxed) {
			t.Fatalf("descendant of confined parent = %v, want errSandboxed", perr)
		}
	}
	combined := resolveConfinedCheck([]ConfinedPIDCheck{nil, func(int) bool { return false }, func(pid int) bool { return pid == selfPID }})
	if perr := checkPeerSandbox(pair[0], selfPID, true, combined); !errors.Is(perr, errSandboxed) {
		t.Fatalf("combined confined check = %v, want errSandboxed", perr)
	}
	if perr := checkPeerSandbox(pair[0], selfPID, true, func(int) bool { return false }); perr != nil {
		t.Fatalf("unrelated peer refused when daemon marked: %v", perr)
	}
}
