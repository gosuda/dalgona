package sandbox0

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	sdk "github.com/sandbox0-ai/sdk-go"

	"github.com/gosuda/dalgona/internal/dal/runner"
	"github.com/gosuda/dalgona/internal/dalgona/sandboxsvc"
)

type memoryClient struct {
	handler http.Handler
}

func (c memoryClient) Do(request *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	c.handler.ServeHTTP(recorder, request)
	return recorder.Result(), nil
}

func newMemoryService(t *testing.T, bootstrap runner.BootstrapFunc, handler http.HandlerFunc) *Service {
	t.Helper()
	client, err := sdk.NewClient(sdk.WithBaseURL("http://sandbox0.invalid"), sdk.WithToken("test-token"), sdk.WithHTTPClient(memoryClient{handler: handler}))
	requireSandbox0(t, err)
	return New(client, bootstrap, slog.New(slog.DiscardHandler))
}

func sandboxBody(status string, paused bool, generation string) string {
	pausedText := "false"
	if paused {
		pausedText = "true"
	}
	return `{"success":true,"data":{"id":"box-1","template_id":"default","team_id":"team-1","status":"` + status + `","paused":` + pausedText + `,"auto_resume":false,"services":[],"runtime_id":"runtime-1","runtime_generation":` + generation + `,"expires_at":"2026-01-02T04:04:05Z","hard_expires_at":"2026-01-03T03:04:05Z","claimed_at":"2026-01-02T03:04:05Z","created_at":"2026-01-02T03:04:05Z","updated_at":"2026-01-02T03:04:05Z"}}`
}

type pausedBox struct {
	t             *testing.T
	mu            sync.Mutex
	paused        bool
	resumes       int
	pendingPolls  int
	bootstrapSeen []bool
}

func (b *pausedBox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v1/sandboxes/box-1":
		writeTestJSON(b.t, w, http.StatusOK, b.poll())
	case "POST /api/v1/sandboxes/box-1/resume":
		b.resumes++
		writeTestJSON(b.t, w, http.StatusOK, `{"success":true,"data":{"sandbox_id":"box-1","resumed":true}}`)
	default:
		b.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected route", http.StatusNotFound)
	}
}

func (b *pausedBox) poll() string {
	if b.paused && b.resumes > 0 {
		if b.pendingPolls == 0 {
			b.paused = false
		} else {
			b.pendingPolls--
		}
	}
	switch {
	case b.paused:
		return sandboxBody("paused", true, "1")
	case b.resumes > 0:
		return sandboxBody("running", false, "2")
	default:
		return sandboxBody("running", false, "1")
	}
}

func (b *pausedBox) bootstrap(context.Context, string, runner.RunFunc) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.bootstrapSeen = append(b.bootstrapSeen, b.paused)
	return nil
}

func TestAttachResumesPausedSandboxAndWaitsForRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		box := &pausedBox{t: t, paused: true, pendingPolls: 2}
		service := newMemoryService(t, box.bootstrap, box.ServeHTTP)
		id, err := service.Attach(t.Context(), "box-1")
		requireSandbox0(t, err)
		if id != "box-1" {
			t.Fatalf("Attach id = %q, want box-1", id)
		}
		box.mu.Lock()
		defer box.mu.Unlock()
		if box.resumes != 1 {
			t.Fatalf("resume requests = %d, want 1", box.resumes)
		}
		if box.paused || box.pendingPolls != 0 {
			t.Fatalf("Attach returned before the sandbox ran: paused = %v, pending polls = %d", box.paused, box.pendingPolls)
		}
		if !reflect.DeepEqual(box.bootstrapSeen, []bool{false}) {
			t.Fatalf("bootstrap saw paused = %v, want one run on a running sandbox", box.bootstrapSeen)
		}
	})
}

func TestAttachLeavesRunningSandboxAlone(t *testing.T) {
	box := &pausedBox{t: t}
	service := newMemoryService(t, box.bootstrap, box.ServeHTTP)
	id, err := service.Attach(t.Context(), "box-1")
	requireSandbox0(t, err)
	if id != "box-1" {
		t.Fatalf("Attach id = %q, want box-1", id)
	}
	if box.resumes != 0 {
		t.Fatalf("resume requests = %d, want 0", box.resumes)
	}
	if !reflect.DeepEqual(box.bootstrapSeen, []bool{false}) {
		t.Fatalf("bootstrap runs = %v, want one", box.bootstrapSeen)
	}
}

func TestAttachFailsWhenBootstrapFails(t *testing.T) {
	box := &pausedBox{t: t}
	bootstrapErr := errors.New("bootstrap failed")
	service := newMemoryService(t, func(context.Context, string, runner.RunFunc) error { return bootstrapErr }, box.ServeHTTP)
	id, err := service.Attach(t.Context(), "box-1")
	if !errors.Is(err, bootstrapErr) {
		t.Fatalf("Attach error = %v, want %v", err, bootstrapErr)
	}
	if id != "" {
		t.Fatalf("Attach id = %q, want empty", id)
	}
}

func TestCreateClaimsDefaultTemplateWhenNoneIsConfigured(t *testing.T) {
	var claimBody string
	service := newMemoryService(t, nil, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request: %v", err)
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v1/sandboxes":
			claimBody = string(body)
			writeTestJSON(t, w, http.StatusCreated, `{"success":true,"data":{"sandbox_id":"box-1","status":"running","runtime_id":"runtime-1","template":"default"}}`)
		case "POST /api/v1/sandboxes/box-1/contexts":
			writeTestJSON(t, w, http.StatusCreated, `{"success":true,"data":{"id":"context-1","type":"cmd","running":false,"paused":false,"created_at":"2026-11-08T00:00:00Z","exit_code":0,"state":"done"}}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected route", http.StatusNotFound)
		}
	})
	id, err := service.Create(t.Context(), sandboxsvc.Spec{})
	requireSandbox0(t, err)
	if id != "box-1" {
		t.Fatalf("Create id = %q, want box-1", id)
	}
	assertClaimBody(t, claimBody, "default")
}

func TestDestroyWrapsErrGoneOnlyForNotFound(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		gone   bool
		failed bool
	}{
		{name: "deleted", status: http.StatusAccepted, body: `{"success":true,"data":{"message":"deleted"}}`},
		{name: "not found", status: http.StatusNotFound, body: `{"success":false,"error":{"code":"not_found","message":"sandbox not found"}}`, gone: true, failed: true},
		{name: "server error", status: http.StatusInternalServerError, body: `{"success":false,"error":{"code":"internal","message":"broken"}}`, failed: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service := newMemoryService(t, nil, func(w http.ResponseWriter, r *http.Request) {
				if r.Method+" "+r.URL.Path != "DELETE /api/v1/sandboxes/box-1" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				writeTestJSON(t, w, test.status, test.body)
			})
			err := service.Destroy(t.Context(), "box-1")
			if (err != nil) != test.failed {
				t.Fatalf("Destroy error = %v, want failure %v", err, test.failed)
			}
			if errors.Is(err, sandboxsvc.ErrGone) != test.gone {
				t.Fatalf("Destroy error = %v, want ErrGone %v", err, test.gone)
			}
		})
	}
}

type refreshCounter struct {
	t        *testing.T
	mu       sync.Mutex
	requests int
	failures int
}

func (c *refreshCounter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r.Method+" "+r.URL.Path != "POST /api/v1/sandboxes/box-1/refresh" {
		c.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected route", http.StatusNotFound)
		return
	}
	c.requests++
	if c.requests <= c.failures {
		writeTestJSON(c.t, w, http.StatusInternalServerError, `{"success":false,"error":{"code":"internal","message":"broken"}}`)
		return
	}
	writeTestJSON(c.t, w, http.StatusOK, `{"success":true,"data":{"sandbox_id":"box-1"}}`)
}

func (c *refreshCounter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.requests
}

func advance(duration time.Duration) {
	time.Sleep(duration)
	synctest.Wait()
}

func TestRefreshRunsEveryTenMinutesUntilClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		counter := &refreshCounter{t: t}
		service := newMemoryService(t, nil, counter.ServeHTTP)
		remote := &fakeContextStream{}
		stream := service.refreshed(t.Context(), "box-1", &processStream{Stream: NewStream(remote, nil)})
		advance(10*time.Minute - time.Second)
		if got := counter.count(); got != 0 {
			t.Fatalf("refreshes before 10 minutes = %d, want 0", got)
		}
		advance(2 * time.Second)
		if got := counter.count(); got != 1 {
			t.Fatalf("refreshes after 10 minutes = %d, want 1", got)
		}
		advance(10 * time.Minute)
		if got := counter.count(); got != 2 {
			t.Fatalf("refreshes after 20 minutes = %d, want 2", got)
		}
		requireSandbox0(t, stream.Close())
		requireSandbox0(t, stream.Close())
		advance(time.Hour)
		if got := counter.count(); got != 2 {
			t.Fatalf("refreshes after close = %d, want 2", got)
		}
		if want := []string{"signal:TERM", "close"}; !reflect.DeepEqual(remote.events, want) {
			t.Fatalf("remote events = %#v, want %#v", remote.events, want)
		}
	})
}

func TestRefreshFailureLeavesStreamOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		counter := &refreshCounter{t: t, failures: 1}
		service := newMemoryService(t, nil, counter.ServeHTTP)
		remote := &fakeContextStream{outputs: []sdk.StreamOutput{{Source: "stdout", Data: "alive"}}}
		stream := service.refreshed(t.Context(), "box-1", &processStream{Stream: NewStream(remote, nil)})
		defer func() { requireSandbox0(t, stream.Close()) }()
		advance(10*time.Minute + time.Second)
		if got := counter.count(); got != 1 {
			t.Fatalf("refreshes after 10 minutes = %d, want 1", got)
		}
		if len(remote.events) != 0 {
			t.Fatalf("failed refresh touched the stream: %#v", remote.events)
		}
		data := make([]byte, 16)
		n, err := stream.Read(data)
		requireSandbox0(t, err)
		if string(data[:n]) != "alive" {
			t.Fatalf("Read after failed refresh = %q, want alive", data[:n])
		}
		advance(10 * time.Minute)
		if got := counter.count(); got != 2 {
			t.Fatalf("refreshes after a failed refresh = %d, want 2", got)
		}
	})
}

func TestRefreshStopsOnContextCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		counter := &refreshCounter{t: t}
		service := newMemoryService(t, nil, counter.ServeHTTP)
		remote := &fakeContextStream{}
		ctx, cancel := context.WithCancel(t.Context())
		service.refreshed(ctx, "box-1", &processStream{Stream: NewStream(remote, nil)})
		advance(10*time.Minute + time.Second)
		if got := counter.count(); got != 1 {
			t.Fatalf("refreshes after 10 minutes = %d, want 1", got)
		}
		cancel()
		advance(time.Hour)
		if got := counter.count(); got != 1 {
			t.Fatalf("refreshes after cancellation = %d, want 1", got)
		}
		if len(remote.events) != 0 {
			t.Fatalf("cancellation touched the stream: %#v", remote.events)
		}
	})
}
