package main

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dalgona/client"
)

func startRealDaemon(t *testing.T) (home string, exited <-chan int) {
	t.Helper()
	home, userHome := shortDaemonHome(t), t.TempDir()
	t.Setenv("DALGONA_HOME", home)
	t.Setenv("HOME", userHome)
	t.Setenv("USERPROFILE", userHome)
	ctx, stop := context.WithCancel(t.Context())
	done, stopped := make(chan int, 1), make(chan struct{})
	go func() {
		defer close(stopped)
		done <- runDaemon(ctx, nil, stdio{in: strings.NewReader(""), out: io.Discard, errOut: io.Discard})
	}()
	t.Cleanup(func() {
		stop()
		select {
		case <-stopped:
		case <-time.After(10 * time.Second):
			t.Error("daemon did not stop")
		}
	})
	deadline := time.Now().Add(10 * time.Second)
	for {
		if conn, err := net.DialTimeout("unix", client.SocketPath(home), 200*time.Millisecond); err == nil {
			_ = conn.Close()
			return home, done
		}
		select {
		case code := <-done:
			t.Fatalf("daemon exited with %d before it listened", code)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon did not listen")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func machineStream(t *testing.T, home string, req rpc.MachineRequest) (net.Conn, rpc.MachineReply) {
	t.Helper()
	conn, err := net.DialTimeout("unix", client.SocketPath(home), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	reply, err := rpc.ExchangeMachine(t.Context(), conn, req)
	if err != nil || reply.Status != "" {
		t.Fatalf("machine %s: status %q, %v", req.Action, reply.Status, err)
	}
	return conn, reply
}

func TestPairedDeviceCannotRetireTheDaemon(t *testing.T) {
	home, exited := startRealDaemon(t)
	_, grant := machineStream(t, home, rpc.MachineRequest{Action: rpc.MachineGrant})
	_, issued := machineStream(t, home, rpc.MachineRequest{
		Action: rpc.MachineExchange, MachineID: grant.MachineID, Credential: grant.Credential, Label: "laptop",
	})
	stream, _ := machineStream(t, home, rpc.MachineRequest{Action: rpc.MachineAdmit, MachineID: grant.MachineID, Credential: issued.Credential})
	requireRetireRefused(t, stream)
	select {
	case code := <-exited:
		t.Fatalf("daemon exited with %d after a paired device asked to retire it", code)
	default:
	}
	requireRetires(t, home, exited)
}

func requireRetireRefused(t *testing.T, stream net.Conn) {
	t.Helper()
	device := rpc.Dial(t.Context(), stream, quietClient{})
	defer func() { _ = device.Close() }()
	retireErr := device.Call(t.Context(), client.MethodRetire, nil, nil)
	refusal, ok := errors.AsType[*rpc.RPCError](retireErr)
	if !ok || refusal.Code != -32601 || refusal.Message != "Method not found" {
		t.Fatalf("retire from a paired device = %v, want -32601 Method not found", retireErr)
	}
	var info client.Info
	if err := device.Call(t.Context(), client.MethodIdentity, nil, &info); err != nil {
		t.Fatalf("identity after the refused retire: %v", err)
	}
}

func requireRetires(t *testing.T, home string, exited <-chan int) {
	t.Helper()
	local, err := net.DialTimeout("unix", client.SocketPath(home), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	owner := rpc.Dial(t.Context(), local, quietClient{})
	defer func() { _ = owner.Close() }()
	if err := owner.Call(t.Context(), client.MethodRetire, nil, nil); err != nil && !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("retire from an ordinary connection: %v", err)
	}
	select {
	case code := <-exited:
		if code != 0 {
			t.Fatalf("daemon exit = %d after retire, want 0", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("an ordinary connection did not retire the daemon")
	}
}
