//go:build gui

package manage

import (
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

func TestFilesIdlePreviewSchedulesNoPollingFrames(t *testing.T) {
	c := rendererRig(t)
	r, p, server := c.r, c.p, c.server
	openPicture(t, r, p, server, storedPNG(t, 64, 32))
	awaitFileWake(t, c.woke, "initial image outcome")
	r.frame(p)
	r.frame(p)
	assertFilesIdleFrames(t, r, p, 5)
	assertEvictedFilePreviewRecovers(t, c, r, p)
}

func awaitFileWake(t *testing.T, woke <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-woke:
	case <-time.After(30 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func assertFilesIdleFrames(t *testing.T, r *rig, p *Files, count int) {
	t.Helper()
	_, _ = r.router.WakeupTime()
	for i := range count {
		r.frame(p)
		if wake, woke := r.router.WakeupTime(); woke {
			t.Fatalf("settled image preview frame %d requested wakeup at %v", i, wake)
		}
	}
}

func assertEvictedFilePreviewRecovers(t *testing.T, c rendererCase, r *rig, p *Files) {
	t.Helper()
	oldJob := p.doc.picture.job
	if err := figure.SharedPixels.Charge("evict-file-preview", figure.PixelCacheLimit, func() {}); err != nil {
		t.Fatal(err)
	}
	figure.SharedPixels.Discharge("evict-file-preview")
	if p.doc.picture.paint.Live() {
		t.Fatal("SharedPixels eviction left file picture paint live")
	}
	r.frame(p)
	if wake, woke := r.router.WakeupTime(); woke {
		t.Fatalf("evicted file preview requested polling wakeup at %v", wake)
	}
	if p.doc.picture.job == 0 || p.doc.picture.job == oldJob {
		t.Fatalf("evicted file preview job = %d (old %d), want fresh resubmission", p.doc.picture.job, oldJob)
	}
	awaitFileWake(t, c.woke, "evicted file preview retry")
	r.frame(p)
	r.frame(p)
	if _, ok := r.find("Image pic.png"); !ok || p.doc.picture.paint == nil || !p.doc.picture.paint.Live() {
		t.Fatalf("evicted file preview did not recover (paint=%v)", p.doc.picture.paint)
	}
}

func TestFilesPanelIdleWithoutRendererSchedulesNoFrames(t *testing.T) {
	r, p, server := filesRig(t)
	openPicture(t, r, p, server, storedPNG(t, 8, 4))
	r.frame(p)
	_, _ = r.router.WakeupTime()
	for i := range 5 {
		r.frame(p)
		if wake, woke := r.router.WakeupTime(); woke {
			t.Fatalf("quiescent files panel frame %d requested wakeup at %v", i, wake)
		}
	}
}

func TestFilesQueueFullErrWaitingRequestsNoPollingFrames(t *testing.T) {
	c := rendererRig(t)
	r, p, server := c.r, c.p, c.server
	var filler []uint64
	for i := 1; i <= figure.PendingJobLimit; i++ {
		id, _, err := c.sup.Image(figure.ImageRequest{Format: figure.ImagePNG, Data: []byte(storedPNG(t, i+1, 2)), Scale: 1, Viewport: [2]float64{8, 8}, Visible: true})
		if err != nil {
			t.Fatalf("saturate slot %d: %v", i, err)
		}
		filler = append(filler, id)
	}
	defer func() {
		for _, id := range filler {
			c.sup.ReleaseImage(id)
		}
	}()

	r.now = r.now.Add(theme.MotionEnter + time.Millisecond)
	r.frame(p)
	_, _ = r.router.WakeupTime()
	openPicture(t, r, p, server, storedPNG(t, 64, 32))
	if wake, woke := r.router.WakeupTime(); woke {
		t.Fatalf("ErrWaiting file preview requested polling wakeup at %v", wake)
	}
	if p.doc.picture.job != 0 {
		t.Fatalf("saturated queue admitted file preview job %d", p.doc.picture.job)
	}
	deadline := time.Now().Add(30 * time.Second)
	for p.doc.picture.paint == nil {
		if time.Now().After(deadline) {
			t.Fatal("Hub wake did not drive ErrWaiting file preview retry")
		}
		<-c.woke
		r.frame(p)
	}
}
