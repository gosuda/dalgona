//go:build gui

package manage

import (
	"testing"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/gui/shell"
)

const (
	expiredLine   = "Output retention expired; later output is unavailable. Collected output stays here."
	truncatedLine = "Output is truncated: draining stopped before the process's last output arrived."
)

func secondWindowTerminal(t *testing.T, r *rig) *Terminal {
	t.Helper()
	p := newTerminal(r.hub)
	t.Cleanup(func() {
		if s := p.session; s != nil {
			s.stopReading()
			<-s.readerDone
		}
	})
	p.Opened(shell.Route{Panel: "terminal", Thread: remoteThread})
	r.frame(p)
	r.openWorkspace(p, &p.work, "Open workspace for a terminal", func() bool { return p.phase == grantOpen })
	return p
}

func wantInterests(t *testing.T, r *rig, want int) {
	t.Helper()
	rec, ok := r.hub.workspaces.record(remoteEndpoint)
	if !ok || rec.closing || rec.interests != want {
		t.Fatalf("workspace record %+v present=%v, want %d open interests", rec, ok, want)
	}
}

func TestTerminalExpiryReleasesItsWorkspaceInterestOnce(t *testing.T) {
	r, p, pty := terminalRig(t)
	other := secondWindowTerminal(t, r)
	pty.emit("motd\r\n$ ")
	r.frame(p)
	s := r.startTerminal(p)
	r.frame(other)
	kept := r.startTerminal(other)
	wantInterests(t, r, 2)
	expired := s.attachment.AttachmentID
	r.daemon.onAt(remoteEndpoint, rpc.MethodTerminalRead, func(c call) (any, error) {
		if params[rpc.TerminalReadParams](t, c).AttachmentID == expired {
			return nil, rpc.NativeKind(rpc.ErrorExpired)
		}
		return pty.read(c)
	})
	eventually(t, "the first terminal's retention expires", func() bool { return s.snapshot().end == endExpired })
	r.frame(p)
	r.mustShow(expiredLine)
	if n := len(s.search("motd").Matches); n != 1 {
		t.Fatalf("expiry kept %d matches of the collected output, want 1", n)
	}
	wantInterests(t, r, 1)
	r.click(p, "Detach and close")
	r.settle(p, &p.work)
	waitSent(t, r.daemon, rpc.MethodTerminalDetach, 1)
	wantInterests(t, r, 1)
	if n := len(r.daemon.sent(rpc.MethodWorkspaceClose)); n != 0 || !kept.snapshot().reading {
		t.Fatalf("the expired terminal closed the shared workspace %d times or stopped the other window's terminal", n)
	}
	r.frame(other)
	r.click(other, "Detach and close")
	r.settle(other, &other.work)
	waitSent(t, r.daemon, rpc.MethodWorkspaceClose, 1)
	pty.check(t)
}

func TestTerminalReportsATruncatedDrainAndExpiredRetention(t *testing.T) {
	r, p, pty := terminalRig(t)
	s := r.startTerminal(p)
	r.mustHide(truncatedLine)
	r.mustHide(expiredLine)
	pty.mu.Lock()
	pty.status.OutputTruncated, pty.status.OutputExpiresAt = true, "2000-01-01T00:00:00.000Z"
	pty.out = append(pty.out, "partial"...)
	pty.mu.Unlock()
	eventually(t, "the retention deadline passes", func() bool { return s.snapshot().end == endExpired })
	r.frame(p)
	r.mustShow(truncatedLine)
	r.mustShow(expiredLine)
	if n := len(s.search("partial").Matches); n != 1 {
		t.Fatalf("expiry kept %d matches of the collected output, want 1", n)
	}
	waitSent(t, r.daemon, rpc.MethodWorkspaceClose, 1)
	r.click(p, "Detach and close")
	r.settle(p, &p.work)
	waitSent(t, r.daemon, rpc.MethodTerminalDetach, 1)
	if n := len(r.daemon.sent(rpc.MethodWorkspaceClose)); n != 1 {
		t.Fatalf("workspace/close sent %d times for one expired terminal, want 1", n)
	}
	pty.check(t)
}
