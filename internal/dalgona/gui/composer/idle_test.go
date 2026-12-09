//go:build gui

package composer

import (
	"testing"
	"time"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
)

func TestIdleComposerImagePreviewRequestsNoFrames(t *testing.T) {
	sup, ready, h := newIdleComposerPreviewHarness(t)
	h.press("V", key.ModShortcut)
	h.awaitWake()
	awaitPreviewWake(t, ready, "initial image outcome")
	h.frame()
	assertComposerIdleFrames(t, h, 5)
	assertEvictedPreviewRecovers(t, sup, ready, h)
}

func newIdleComposerPreviewHarness(t *testing.T) (*figure.Supervisor, <-chan struct{}, *harness) {
	t.Helper()
	sup, err := figure.NewSupervisor(figure.SupervisorConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sup.Close)
	ready := make(chan struct{}, 16)
	hub := figure.NewHub(sup, func() {
		select {
		case ready <- struct{}{}:
		default:
		}
	})
	h := idleHarness(t, Host{Figures: hub}).withClipboard(platform.ClipboardContent{Image: pngBytes(t, 64, 32)})
	t.Cleanup(h.dock.Close)
	h.view.images[testThreadKey] = true
	return sup, ready, h
}

func awaitPreviewWake(t *testing.T, ready <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ready:
	case <-time.After(30 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func assertComposerIdleFrames(t *testing.T, h *harness, count int) {
	t.Helper()
	_, _ = h.router.WakeupTime()
	for i := range count {
		h.frame()
		if wake, woke := h.router.WakeupTime(); woke {
			t.Fatalf("settled image preview frame %d requested wakeup at %v", i, wake)
		}
	}
}

func assertEvictedPreviewRecovers(t *testing.T, sup *figure.Supervisor, ready <-chan struct{}, h *harness) {
	t.Helper()
	chip := lastPut(h).Attachments[0]
	img := h.dock.attach.images[chip.ID]
	oldJob := img.thumb.job
	if err := figure.SharedPixels.Charge("evict-composer-preview", figure.PixelCacheLimit, func() {}); err != nil {
		t.Fatal(err)
	}
	figure.SharedPixels.Discharge("evict-composer-preview")
	img.thumb.paint = nil
	h.frame()
	if wake, woke := h.router.WakeupTime(); woke {
		t.Fatalf("evicted preview frame requested polling wakeup at %v", wake)
	}
	if img.thumb.job == 0 || img.thumb.job == oldJob {
		t.Fatalf("evicted preview job = %d (old %d), want fresh resubmission", img.thumb.job, oldJob)
	}
	awaitPreviewWake(t, ready, "evicted composer preview retry")
	h.frame()
	if img.thumb.paint == nil || !sup.Pixels().HasPreview(img.thumb.key) {
		t.Fatal("evicted composer preview did not recover")
	}
}

func TestIdleComposerWithoutAttachmentsRequestsNoFrames(t *testing.T) {
	h := idleHarness(t, Host{})
	h.frame()
	_, _ = h.router.WakeupTime()
	for i := range 5 {
		h.frame()
		if wake, woke := h.router.WakeupTime(); woke {
			t.Fatalf("idle composer frame %d requested wakeup at %v", i, wake)
		}
	}
}

func TestComposerQueueFullErrWaitingRequestsNoPollingFrames(t *testing.T) {
	sup, err := figure.NewSupervisor(figure.SupervisorConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sup.Close)
	ready := make(chan struct{}, 16)
	hub := figure.NewHub(sup, func() {
		select {
		case ready <- struct{}{}:
		default:
		}
	})
	h := idleHarness(t, Host{Figures: hub}).withClipboard(platform.ClipboardContent{Image: pngBytes(t, 64, 32)})
	t.Cleanup(h.dock.Close)
	h.view.images[testThreadKey] = true

	saturateImageQueue(t, sup)

	h.press("V", key.ModShortcut)
	h.awaitWake()
	if wake, woke := h.router.WakeupTime(); woke {
		t.Fatalf("ErrWaiting image preview requested polling wakeup at %v", wake)
	}
	chip := lastPut(h).Attachments[0]
	img := h.dock.attach.images[chip.ID]
	if img.thumb.job != 0 {
		t.Fatalf("saturated queue admitted thumbnail job %d", img.thumb.job)
	}
	deadline := time.Now().Add(30 * time.Second)
	for img.thumb.paint == nil {
		if time.Now().After(deadline) {
			t.Fatal("Hub wake did not drive ErrWaiting thumbnail retry")
		}
		<-ready
		h.frame()
	}
}

func saturateImageQueue(t *testing.T, sup *figure.Supervisor) {
	t.Helper()
	var filler []uint64
	for i := 1; i <= figure.PendingJobLimit; i++ {
		id, _, err := sup.Image(figure.ImageRequest{Format: figure.ImagePNG, Data: pngBytes(t, i+1, 2), Scale: 1, Viewport: [2]float64{8, 8}, Visible: true})
		if err != nil {
			t.Fatalf("saturate slot %d: %v", i, err)
		}
		filler = append(filler, id)
	}
	t.Cleanup(func() {
		for _, id := range filler {
			sup.ReleaseImage(id)
		}
	})
}
