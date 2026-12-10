package daemon

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/app"
	"github.com/gosuda/dalgona/internal/dal/config"
	"github.com/gosuda/dalgona/internal/dal/rpc"
	"github.com/gosuda/dalgona/internal/dal/rpcserver"
	"github.com/gosuda/dalgona/internal/dalgona/orchestrate"
)

type mailRig struct {
	peer   *rpc.Conn
	thread string
	mu     sync.Mutex
	woken  []string
}

func newMailRig(t *testing.T, running bool) *mailRig {
	t.Helper()
	home := t.TempDir()
	t.Setenv("DALGONA_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte("model = \"openai/gpt-test\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	host, closeHost, err := app.NewHost(t.Context(), app.Options{Product: config.ProductDalgona})
	if err != nil {
		t.Fatalf("app host: %v", err)
	}
	rig := &mailRig{}
	thread, err := host.Start(t.Context(), agent.ThreadSpec{})
	if err != nil {
		t.Fatalf("start thread: %v", err)
	}
	rig.thread = thread.ID()
	service, err := orchestrate.NewPostbox(t.Context(), orchestrate.PostboxOptions{Host: host, Sessions: true, UserID: "test", ContinueForMail: rig.wake})
	if err != nil {
		t.Fatalf("postbox: %v", err)
	}
	current := func() *orchestrate.Postbox {
		if running {
			return service
		}
		return nil
	}
	serverConn, clientConn := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = rpcserver.ServeWith(t.Context(), serverConn, host, rpcserver.ServeOptions{Extensions: mailExtensions(current)})
		_ = service.Close(context.Background())
		_ = closeHost()
	}()
	rig.peer = rpc.Dial(t.Context(), clientConn, quietClient{})
	t.Cleanup(func() {
		_ = rig.peer.Close()
		_ = clientConn.Close()
		<-done
	})
	return rig
}

func (r *mailRig) wake(_ context.Context, threadID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.woken = append(r.woken, threadID)
	return nil
}

func (r *mailRig) status(t *testing.T, method string, params any) rpc.MailStatus {
	t.Helper()
	var status rpc.MailStatus
	if err := r.peer.Call(t.Context(), method, params, &status); err != nil {
		t.Fatalf("%s %v: %v", method, params, err)
	}
	return status
}

func (r *mailRig) refused(t *testing.T, method string, params any, kind rpc.ErrorKind) {
	t.Helper()
	err := r.peer.Call(t.Context(), method, params, nil)
	data, native := rpc.ErrorDataOf(err)
	coded, isRPC := errors.AsType[*rpc.RPCError](err)
	if !native || !isRPC || data.Kind != kind || coded.Message == "" {
		t.Fatalf("%s %v: got %v, want %s with non-empty message", method, params, err, kind)
	}
}

func TestMailMethodsToggleRunOnMail(t *testing.T) {
	r := newMailRig(t, true)
	if got := r.status(t, rpc.MethodMailStatus, rpc.DalgonaMailStatusParams{ThreadID: r.thread}); got != (rpc.MailStatus{}) {
		t.Fatalf("initial status = %+v, want all off", got)
	}
	on := r.status(t, rpc.MethodMailSet, rpc.DalgonaMailSetParams{ThreadID: r.thread, RunOnMail: true})
	if !on.RunOnMail {
		t.Fatalf("set result = %+v, want runOnMail on", on)
	}
	if got := r.status(t, rpc.MethodMailStatus, rpc.DalgonaMailStatusParams{ThreadID: r.thread}); got != on {
		t.Fatalf("status after set = %+v, want %+v", got, on)
	}
	if off := r.status(t, rpc.MethodMailSet, rpc.DalgonaMailSetParams{ThreadID: r.thread}); off.RunOnMail {
		t.Fatalf("set off result = %+v", off)
	}
	r.mu.Lock()
	woken := slices.Clone(r.woken)
	r.mu.Unlock()
	if !slices.Equal(woken, []string{r.thread}) {
		t.Fatalf("woken = %v, want one wake for the toggle on", woken)
	}
}

func TestMailMethodsRefuseBadCalls(t *testing.T) {
	r := newMailRig(t, true)
	r.refused(t, rpc.MethodMailSet, map[string]any{"threadId": r.thread}, rpc.ErrorInvalidParams)
	r.refused(t, rpc.MethodMailStatus, map[string]any{}, rpc.ErrorInvalidParams)
	r.refused(t, rpc.MethodMailStatus, map[string]any{"threadId": "missing"}, rpc.ErrorNotFound)
	r.refused(t, rpc.MethodMailSet, map[string]any{"threadId": "missing", "runOnMail": true}, rpc.ErrorNotFound)
	if got := r.status(t, rpc.MethodMailStatus, rpc.DalgonaMailStatusParams{ThreadID: r.thread}); got.RunOnMail {
		t.Fatalf("refused mail/set mutated real thread status: %+v", got)
	}
	stopped := newMailRig(t, false)
	stopped.refused(t, rpc.MethodMailStatus, map[string]any{"threadId": stopped.thread}, rpc.ErrorUnavailable)
}
