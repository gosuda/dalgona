package figure

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

var testTheme = Theme{
	Canvas: Color{R: 0xFF, G: 0xFC, B: 0xF0, A: 0xFF}, Surface: Color{R: 0xE6, G: 0xE4, B: 0xD9, A: 0xFF}, Tone: Color{R: 0xCE, G: 0xCD, B: 0xC3, A: 0xFF},
	Line: Color{R: 0xB7, G: 0xB5, B: 0xAC, A: 0xFF}, Strong: Color{R: 0x6F, G: 0x6E, B: 0x69, A: 0xFF}, Text: Color{R: 0x10, G: 0x0F, B: 0x0F, A: 0xFF},
	Dim: Color{R: 0x40, G: 0x3E, B: 0x3C, A: 0xFF}, Accent: Color{R: 0x71, G: 0x32, B: 0x0D, A: 0xFF},
}

func newTestSupervisor(t *testing.T, args ...string) *Supervisor {
	t.Helper()
	cfg := SupervisorConfig{Fonts: testFonts()}
	if len(args) > 0 {
		cfg.Args = args
	}
	s, err := NewSupervisor(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func figureRequestOf(kind Kind, source string) Request {
	return Request{Document: "doc", Revision: 1, Kind: kind, Source: []byte(source), Theme: testTheme, Scale: 1, Viewport: [2]float64{640, 480}, Visible: true}
}

func awaitOutcome(t *testing.T, s *Supervisor, job uint64, limit time.Duration) Outcome {
	t.Helper()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for {
		select {
		case o := <-s.Outcomes():
			if o.Job == job {
				return o
			}
		case <-timer.C:
			t.Fatalf("job %d produced no outcome within %s", job, limit)
		}
	}
}

const testChildHangD2 = "--test-figure-child-hang-d2"

func init() { testChildren[testChildHangD2] = hangD2Child }

func hangD2Child() int {
	c := &child{in: bufio.NewReader(os.Stdin), out: os.Stdout}
	nonce, err := c.launch()
	if err != nil {
		return childExitInvalid
	}
	c.engines = newEngines(testFonts())
	defer c.engines.close()
	hello := &envelope{Type: messageHello, Version: ProtocolVersion, Engines: engineManifest(), Fonts: testFonts().manifest(), Nonce: nonce}
	if writeFrame(c.out, hello, nil, ReplyFrameLimit) != nil {
		return 1
	}
	return serveHangD2(c)
}

func serveHangD2(c *child) int {
	for {
		env, payload, err := readFrame(c.in, requestFrameLimit)
		if errors.Is(err, io.EOF) {
			return 0
		}
		if err != nil {
			return childExitInvalid
		}
		if env.Type == messageRender && env.Kind == KindD2.String() {
			time.Sleep(time.Hour)
			return 0
		}
		if c.job(env, payload) != nil {
			return 1
		}
	}
}

func TestSupervisorKillsDiagramAtDeadlineAndStaysResponsive(t *testing.T) {
	s := newTestSupervisor(t, testChildHangD2)
	awaitRendered(t, s, `<svg xmlns="http://www.w3.org/2000/svg" width="4" height="4"/>`)
	first := s.worker
	started := time.Now()
	slow, _, err := s.Render(figureRequestOf(KindD2, "a -> b\n"))
	if err != nil {
		t.Fatal(err)
	}
	requireResponsiveUntil(t, s, started.Add(RenderDeadline))
	o := awaitOutcome(t, s, slow, RenderDeadline+TerminationGrace+5*time.Second)
	elapsed := time.Since(started)
	if o.Err == nil || o.Err.Code != FailureTimeout {
		t.Fatalf("slow figure outcome = %+v, want a timeout failure", o.Err)
	}
	if elapsed > RenderDeadline+TerminationGrace+time.Second {
		t.Fatalf("timeout arrived after %s; the deadline plus grace is %s", elapsed, RenderDeadline+TerminationGrace)
	}
	requireKilled(t, first)
	if next := awaitRendered(t, s, `<svg xmlns="http://www.w3.org/2000/svg" width="8" height="8"/>`); next.List == nil || next.List.Width != 8 {
		t.Fatalf("figure after restart = %+v, want an 8 pixel figure", next)
	}
	if got := s.Launches(); got != 2 {
		t.Fatalf("renderer launches = %d, want one restart after the timeout", got)
	}
}

func awaitRendered(t *testing.T, s *Supervisor, source string) Outcome {
	t.Helper()
	id, _, err := s.Render(figureRequestOf(KindSVG, source))
	if err != nil {
		t.Fatal(err)
	}
	o := awaitOutcome(t, s, id, 3*helloTimeout)
	if o.Err != nil {
		t.Fatalf("figure %s failed: %v", source, o.Err)
	}
	return o
}

func requireResponsiveUntil(t *testing.T, s *Supervisor, deadline time.Time) {
	t.Helper()
	for time.Now().Before(deadline) {
		probe := time.Now()
		if s.Paused() {
			t.Fatal("supervisor paused after one slow figure")
		}
		if d := time.Since(probe); d > 50*time.Millisecond {
			t.Fatalf("supervisor call blocked for %s while a figure rendered", d)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func requireKilled(t *testing.T, w *workerProcess) {
	t.Helper()
	select {
	case <-w.exited:
	case <-time.After(10 * time.Second):
		t.Fatal("timed-out renderer process was not reaped")
	}
	if w.cmd.ProcessState == nil || w.cmd.ProcessState.Success() {
		t.Fatalf("timed-out renderer state = %v, want a killed process", w.cmd.ProcessState)
	}
}

func TestSupervisorRejectsMismatchedNonce(t *testing.T) {
	s := newTestSupervisor(t, testChildWrongNonce)
	id, _, err := s.Render(figureRequestOf(KindSVG, `<svg/>`))
	if err != nil {
		t.Fatal(err)
	}
	o := awaitOutcome(t, s, id, helloTimeout)
	if o.Err == nil || o.Err.Code != FailureProtocol || !strings.Contains(o.Err.Message, "nonce") {
		t.Fatalf("outcome = %+v, want a nonce protocol failure", o.Err)
	}
}

func TestSupervisorRejectsOversizedReplyBeforeAllocation(t *testing.T) {
	s := newTestSupervisor(t, testChildOversized)
	id, _, err := s.Render(figureRequestOf(KindSVG, `<svg/>`))
	if err != nil {
		t.Fatal(err)
	}
	o := awaitOutcome(t, s, id, helloTimeout)
	if o.Err == nil || o.Err.Code != FailureProtocol || !strings.Contains(o.Err.Message, "declares") {
		t.Fatalf("outcome = %+v, want a frame-length protocol failure", o.Err)
	}
}

func TestSupervisorPausesAfterThreeFailures(t *testing.T) {
	s := newTestSupervisor(t, testChildWrongNonce)
	for i := range FailureWindowLimit {
		id, _, err := s.Render(figureRequestOf(KindSVG, fmt.Sprintf(`<svg id="f%d"/>`, i)))
		if err != nil {
			t.Fatalf("render %d: %v", i, err)
		}
		awaitOutcome(t, s, id, helloTimeout)
	}
	if !s.Paused() {
		t.Fatal("supervisor kept rendering after three failures within the window")
	}
	if _, _, err := s.Render(figureRequestOf(KindSVG, `<svg id="later"/>`)); !errors.Is(err, ErrPaused) {
		t.Fatalf("render while paused = %v, want ErrPaused", err)
	}
	s.Resume()
	if _, _, err := s.Render(figureRequestOf(KindSVG, `<svg id="resumed"/>`)); err != nil {
		t.Fatalf("render after Resume = %v", err)
	}
}

func TestSupervisorReportsChildCrashMidJobAndRestartsOnce(t *testing.T) {
	s := newTestSupervisor(t, testChildCrash)
	id, _, err := s.Render(figureRequestOf(KindSVG, `<svg id="crash"/>`))
	if err != nil {
		t.Fatal(err)
	}
	o := awaitOutcome(t, s, id, helloTimeout+10*time.Second)
	if o.Err == nil || o.Err.Code != FailureEngine || o.Err.Message != "figure renderer stopped: renderer crashed on purpose" {
		t.Fatalf("outcome = %+v, want the engine failure that quotes the child's last words", o.Err)
	}
	next, _, err := s.Render(figureRequestOf(KindSVG, `<svg id="after-crash"/>`))
	if err != nil {
		t.Fatal(err)
	}
	awaitOutcome(t, s, next, helloTimeout+10*time.Second)
	if got := s.Launches(); got != 2 {
		t.Fatalf("renderer launches = %d, want one restart for the next figure", got)
	}
}

func TestSupervisorRunsVisibleJobBeforeEarlierOverscanJob(t *testing.T) {
	s := &Supervisor{wake: make(chan struct{}, 1), failed: map[string]int{}, images: map[uint64]imageResult{}, refs: map[PreviewKey]int{}}
	overscan := figureRequestOf(KindSVG, `<svg id="overscan"/>`)
	overscan.Visible = false
	below, _, err := s.Render(overscan)
	if err != nil {
		t.Fatal(err)
	}
	shown, _, err := s.Render(figureRequestOf(KindSVG, `<svg id="visible"/>`))
	if err != nil {
		t.Fatal(err)
	}
	if first, second := s.take().id, s.take().id; first != shown || second != below {
		t.Fatalf("dispatch order = %d then %d, want visible job %d before overscan job %d", first, second, shown, below)
	}
}

func TestSupervisorQueueSaturationWaits(t *testing.T) {
	s := newTestSupervisor(t, testChildSilent)
	for i := range PendingJobLimit {
		if _, _, err := s.Render(figureRequestOf(KindSVG, fmt.Sprintf(`<svg id="q%d"/>`, i))); err != nil {
			t.Fatalf("render %d: %v", i, err)
		}
	}
	if _, _, err := s.Render(figureRequestOf(KindSVG, `<svg id="overflow"/>`)); !errors.Is(err, ErrWaiting) {
		t.Fatalf("render past the queue = %v, want ErrWaiting", err)
	}
}

func TestSupervisorDiscardsCancelledPendingJob(t *testing.T) {
	s := newTestSupervisor(t, testChildSilent)
	running, _, err := s.Render(figureRequestOf(KindSVG, `<svg id="running"/>`))
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); s.Launches() == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the renderer did not launch within 10 seconds")
		}
	}
	pending, _, err := s.Render(figureRequestOf(KindSVG, `<svg id="pending"/>`))
	if err != nil {
		t.Fatal(err)
	}
	s.Cancel(pending)
	s.Cancel(running)
	select {
	case o := <-s.Outcomes():
		t.Fatalf("cancelled jobs produced outcome %+v", o)
	case <-time.After(RenderDeadline + TerminationGrace + time.Second):
	}
	if got := s.Launches(); got != 1 {
		t.Fatalf("renderer launches = %d; the cancelled pending job must not launch a renderer", got)
	}
}

func TestReleasedRunningImageDoesNotAdmitLatePixels(t *testing.T) {
	s := &Supervisor{
		wake: make(chan struct{}, 1), pixels: NewPixelCache(NewPixelLedger(PixelCacheLimit)),
		images: map[uint64]imageResult{}, refs: map[PreviewKey]int{},
	}
	released := false
	req := ImageRequest{Format: ImagePNG, Data: []byte("image"), Scale: 1, Viewport: [2]float64{8, 8}, ReleaseSource: func() { released = true }}
	id, key, err := s.Image(req)
	if err != nil {
		t.Fatal(err)
	}
	running := s.take()
	s.ReleaseImage(id)
	if released {
		t.Fatal("cancellation released the image before the running request acknowledged it")
	}
	_, published := s.finish(running, Outcome{Job: id, Key: key, Image: solidPreview(8, 1)})
	if !released || published || s.Pixels().Used() != 0 {
		t.Fatalf("cancelled source released = %v, outcome published = %v, cache usage = %d bytes", released, published, s.Pixels().Used())
	}
}

func TestSupervisorRetriesFailedInputOnce(t *testing.T) {
	s := newTestSupervisor(t)
	broken := figureRequestOf(KindSVG, `<svg xmlns="http://www.w3.org/2000/svg"><script/></svg>`)
	id, _, err := s.Render(broken)
	if err != nil {
		t.Fatal(err)
	}
	if o := awaitOutcome(t, s, id, 3*helloTimeout); o.Err == nil || o.Err.Code != FailureForbidden {
		t.Fatalf("script figure outcome = %+v, want a forbidden failure", o.Err)
	}
	if _, _, err = s.Render(broken); !errors.Is(err, ErrFailedInput) {
		t.Fatalf("resubmitting failed input = %v, want ErrFailedInput", err)
	}
	broken.Retry = true
	id, _, err = s.Render(broken)
	if err != nil {
		t.Fatalf("explicit retry = %v", err)
	}
	awaitOutcome(t, s, id, 3*helloTimeout)
	if _, _, err := s.Render(broken); !errors.Is(err, ErrFailedInput) {
		t.Fatalf("second retry = %v, want ErrFailedInput", err)
	}
	if s.Launches() != 1 {
		t.Fatalf("invalid input restarted the renderer %d times", s.Launches()-1)
	}
}

func TestChildRefusesInvocationWithoutWorkerPipes(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	cmd := exec.Command(exe, ChildArgument)
	cmd.Stdin = devNull
	start := time.Now()
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != childExitInvalid {
		t.Fatalf("child without pipes = %v %q, want exit %d", err, out, childExitInvalid)
	}
	if time.Since(start) > 2*time.Second || !strings.Contains(string(out), "worker pipes") {
		t.Fatalf("child without pipes took %s and said %q", time.Since(start), out)
	}
}

func TestSupervisorTimesOutWhenRendererStopsReading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader, writer := io.Pipe()
		defer reader.Close()
		defer writer.Close()
		s := &Supervisor{worker: &workerProcess{stdin: writer}}
		j := &job{request: envelope{Type: messageImage}, payload: []byte("image")}
		started := time.Now()
		o, healthy := s.exchange(j, RenderDeadline)
		if healthy || o.Err == nil || o.Err.Code != FailureTimeout {
			t.Fatalf("unread request outcome = %+v, healthy = %t, want timeout and worker retirement", o.Err, healthy)
		}
		if elapsed := time.Since(started); elapsed < 2*time.Second || elapsed > 2250*time.Millisecond {
			t.Fatalf("unread request timed out after %s, want 2s to 2.25s from dispatch", elapsed)
		}
	})
}

func TestSupervisorKeepsImageLeaseUntilBlockedWriteReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader, writer := io.Pipe()
		defer writer.Close()
		worker := &workerProcess{stdin: writer, exited: make(chan struct{})}
		s, err := NewSupervisor(SupervisorConfig{})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		s.worker = worker
		released := make(chan struct{})
		id, _, err := s.Image(ImageRequest{
			Format: ImagePNG, Data: []byte("image"), Scale: 1, Viewport: [2]float64{640, 480},
			ReleaseSource: func() { close(released) },
		})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		worker.stopOnce.Do(func() { close(worker.exited) })
		s.Cancel(id)
		synctest.Wait()
		select {
		case <-released:
			t.Error("image lease released while the renderer write was blocked")
		default:
		}
		if err := reader.Close(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		select {
		case <-released:
		default:
			t.Error("image lease still held after the renderer write returned")
		}
	})
}

func TestSupervisorReleasesSourceAfterUnreadRendererIsKilled(t *testing.T) {
	s := newTestSupervisor(t, testChildDeaf)
	if err := s.ensureWorker(); err != nil {
		t.Fatal(err)
	}
	worker := s.worker
	data := make([]byte, 1<<20)
	released := make(chan struct{})
	id, _, err := s.Image(ImageRequest{Format: ImagePNG, Data: data, Scale: 1, Viewport: [2]float64{640, 480}, Visible: true, ReleaseSource: func() { close(released) }})
	if err != nil {
		t.Fatal(err)
	}
	o := awaitOutcome(t, s, id, RenderDeadline+TerminationGrace+5*time.Second)
	select {
	case <-released:
	default:
		t.Fatal("timeout was published before the image request released its source")
	}
	if o.Err == nil || o.Err.Code != FailureTimeout {
		t.Fatalf("unread request outcome = %+v, want a timeout failure", o.Err)
	}
	requireKilled(t, worker)
	if got := s.Launches(); got != 1 {
		t.Fatalf("renderer launches = %d, want exactly one launch with no restart loop", got)
	}
	if s.Paused() {
		t.Fatal("supervisor paused after one unread request")
	}
}

func TestSupervisorHighlightNormalizesLanguage(t *testing.T) {
	s := newTestSupervisor(t)
	if _, _, err := s.Highlight(HighlightRequest{Document: "doc", Revision: 1, Language: "klingon", Source: []byte("x")}); err == nil {
		t.Fatal("Highlight of an unknown language was accepted instead of failing fast")
	}
	_, aliasKey, err := s.Highlight(HighlightRequest{Document: "doc", Revision: 1, Language: "ts", Source: []byte("const x = 1\n")})
	if err != nil {
		t.Fatal(err)
	}
	_, canonicalKey, err := s.Highlight(HighlightRequest{Document: "doc", Revision: 1, Language: "typescript", Source: []byte("const x = 1\n")})
	if err != nil {
		t.Fatal(err)
	}
	if aliasKey != canonicalKey {
		t.Fatalf("alias highlight key = %s, canonical key = %s, want one shared content key", aliasKey, canonicalKey)
	}
}
