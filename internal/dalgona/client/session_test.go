//go:build !windows

package client

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/config"
)

func listenHome(t *testing.T, home string) {
	t.Helper()
	if err := TightenHome(home); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", SocketPath(home))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(SocketPath(home), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				stop := context.AfterFunc(t.Context(), func() { _ = conn.Close() })
				defer stop()
				defer conn.Close()
				_, _ = io.Copy(io.Discard, conn)
			}()
		}
	}()
}

func TestSessionCloseReleasesItsConnectionsAndRefusesMore(t *testing.T) {
	home := shortHome(t)
	listenHome(t, home)
	session := Local(home, Backend{Path: filepath.Join(home, "no-backend")})
	conn, err := session.Reconnect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := conn.(interface{ CloseWrite() error }); !ok {
		t.Fatal("session connection lost CloseWrite")
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("read after Close = %v, want closed connection", err)
	}
	for name, dial := range map[string]func() (net.Conn, error){
		"connect":   func() (net.Conn, error) { return session.Connect(t.Context()) },
		"reconnect": func() (net.Conn, error) { return session.Reconnect(t.Context()) },
	} {
		if _, err := dial(); !errors.Is(err, ErrSessionClosed) {
			t.Errorf("%s after Close = %v, want ErrSessionClosed", name, err)
		}
	}
	if _, err := os.Lstat(SocketPath(home)); err != nil {
		t.Fatalf("Close touched the daemon socket: %v", err)
	}
}

func TestSessionReconnectNeverStartsTheBackend(t *testing.T) {
	home := shortHome(t)
	if err := TightenHome(home); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(home, "started")
	backend := filepath.Join(home, "backend")
	if err := os.WriteFile(backend, []byte("#!/bin/sh\nprintf started > \""+marker+"\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	session := Local(home, Backend{Path: backend})
	defer func() { _ = session.Close() }()
	if _, err := session.Reconnect(t.Context()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reconnect without a daemon = %v, want missing socket", err)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reconnect started the backend: %v", err)
	}
}

func TestSessionConnectionCloseForgetsIt(t *testing.T) {
	home := shortHome(t)
	listenHome(t, home)
	session := Local(home, Backend{})
	conn, err := session.Reconnect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	session.mu.Lock()
	held := len(session.conns)
	session.mu.Unlock()
	if held != 0 {
		t.Fatalf("session holds %d closed connections, want 0", held)
	}
	if err := session.Close(); err != nil {
		t.Fatalf("Close after the caller closed its connection: %v", err)
	}
}

func TestSessionConnectAfterAReconnectOnlyDials(t *testing.T) {
	home := shortHome(t)
	listenHome(t, home)
	session := Local(home, Backend{Build: "never-probed"})
	defer func() { _ = session.Close() }()
	first, err := session.Reconnect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	second, err := session.Connect(ctx)
	if err != nil {
		t.Fatalf("connect after a successful reconnect probed or launched: %v", err)
	}
	_ = second.Close()
}

func TestRemoteSessionRefusesDaemonAndDeviceRemotesBeforeDialing(t *testing.T) {
	var dials atomic.Int32
	srv := httptest.NewUnstartedServer(http.NotFoundHandler())
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			dials.Add(1)
		}
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	home := t.TempDir()
	token := filepath.Join(home, "remote.token")
	if err := os.WriteFile(token, []byte("token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	machine := strings.Repeat("a", 64)
	remotes := NewRemotes(config.Config{Home: home, Remotes: map[string]config.RemoteSpec{
		"work":  {Kind: config.RemoteDaemon, URL: srv.URL, TokenFile: token},
		"phone": {Kind: config.RemoteDevice, URL: srv.URL, TokenFile: token, MachineID: machine, PublicKeyPin: machine},
	}}, nil)
	work, phone := Remote(remotes, "work"), Remote(remotes, "phone")
	t.Cleanup(func() { _ = errors.Join(work.Close(), phone.Close()) })
	daemonRefusal := "remote: work is a daemon remote and has no box; connect to it from the desktop client"
	deviceRefusal := "remote: phone is paired; connect with the terminal machine selector"
	for _, test := range []struct {
		name    string
		connect func(context.Context) (net.Conn, error)
		want    string
	}{
		{"connect work", work.Connect, daemonRefusal},
		{"reconnect work", work.Reconnect, daemonRefusal},
		{"connect phone", phone.Connect, deviceRefusal},
		{"reconnect phone", phone.Reconnect, deviceRefusal},
	} {
		conn, err := test.connect(t.Context())
		if conn != nil {
			_ = conn.Close()
		}
		if err == nil || err.Error() != test.want {
			t.Errorf("%s = %v, want %q", test.name, err, test.want)
		}
	}
	if got := dials.Load(); got != 0 {
		t.Fatalf("refused remote sessions reached the server %d times, want 0", got)
	}
}

func TestProbeRetireAndCheckBuildPreserveDialErrors(t *testing.T) {
	home := filepath.Join(shortHome(t), "file")
	if err := os.WriteFile(home, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, probeErr := ProbeDaemon(t.Context(), home)
	retired, retireErr := Retire(t.Context(), home, Info{})
	if retired {
		t.Error("Retire reported a stopped daemon through a non-directory")
	}
	_, buildErr := CheckBuild(t.Context(), home, "aaaaaaaaaaaaaaaa")
	for name, err := range map[string]error{"ProbeDaemon": probeErr, "Retire": retireErr, "CheckBuild": buildErr} {
		if _, ok := errors.AsType[*net.OpError](err); !ok || !errors.Is(err, syscall.ENOTDIR) {
			t.Errorf("%s error = %v; want a dial error wrapping ENOTDIR", name, err)
			continue
		}
		if strings.Contains(err.Error(), home) {
			t.Errorf("%s exposed the home path in its diagnostic", name)
		}
	}
}

func TestRestartRejectsARegularFileAtTheSocketPath(t *testing.T) {
	home := shortHome(t)
	if err := os.WriteFile(SocketPath(home), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, probeErr := ProbeDaemon(t.Context(), home)
	if _, ok := errors.AsType[*net.OpError](probeErr); !ok {
		t.Errorf("ProbeDaemon error = %v; want a dial failure for a regular file", probeErr)
	}
	session := Local(home, Backend{Path: filepath.Join(home, "no-backend")})
	defer func() { _ = session.Close() }()
	retired, err := session.Restart(t.Context(), Info{})
	if _, ok := errors.AsType[*net.OpError](err); !ok || retired {
		t.Errorf("Restart = %v, %v; want false and the original dial failure", retired, err)
	}
	if _, err := os.Lstat(filepath.Join(home, "daemon.log")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("restart reached daemon startup after a dial failure: %v", err)
	}
}

func TestCheckBuildFailsWithoutADaemonToAsk(t *testing.T) {
	home := shortHome(t)
	if _, err := CheckBuild(t.Context(), home, "aaaaaaaaaaaaaaaa"); err == nil {
		t.Fatal("CheckBuild passed a build it could not read")
	}
}
