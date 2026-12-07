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
		{name: "sandboxed peer connects when daemon marked", marks: sandboxMarks{peer: true, daemon: true}, wantSandboxed: false, wantErr: false},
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
			got, err := heldPeerMark(test.pidfdErr, func() (bool, error) {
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
	if got, markErr := peerNoNewPrivs(pair[0], os.Getpid()); markErr != nil || got != (own == 1) {
		t.Fatalf("mark of this process as its own peer = %v, %v; want %v", got, markErr, own == 1)
	}
	if _, markErr := peerNoNewPrivs(-1, os.Getpid()); !errors.Is(markErr, unix.EBADF) {
		t.Fatalf("a socket that cannot report its peer = %v, want a refusal with EBADF", markErr)
	}
}

func TestConfinedDaemonLogsOneWarning(t *testing.T) {
	var out bytes.Buffer
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil))) })
	LogConfinedDaemon(false)
	if out.Len() != 0 {
		t.Fatalf("an unconfined daemon logged %q", out.String())
	}
	LogConfinedDaemon(true)
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "level=WARN") || !strings.Contains(lines[0], "sandboxed commands can reach the daemon socket") {
		t.Fatalf("a confined daemon logged %q, want one warning that sandboxed commands can reach the daemon socket", out.String())
	}
}
