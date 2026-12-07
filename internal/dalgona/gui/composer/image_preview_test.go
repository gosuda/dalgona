//go:build gui

package composer

import (
	"fmt"
	"image"
	"os"
	"testing"
	"time"

	"gioui.org/io/key"

	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
)

func TestMain(m *testing.M) {
	if figure.IsChild(os.Args) {
		os.Exit(figure.ServeChild(figure.Fonts{}))
	}
	os.Exit(m.Run())
}

func pastePreviewPNG(t *testing.T) (*harness, *figure.Supervisor, int) {
	t.Helper()
	sup, err := figure.NewSupervisor(figure.SupervisorConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sup.Close)
	ready := make(chan struct{}, 1)
	hub := figure.NewHub(sup, func() {
		select {
		case ready <- struct{}{}:
		default:
		}
	})
	h := idleHarness(t, Host{Figures: hub}).withClipboard(platform.ClipboardContent{Image: pngBytes(t, 64, 32)})
	t.Cleanup(h.dock.Close)
	h.view.images[testThreadKey] = true
	before := sup.Pixels().Used()
	h.press("V", key.ModShortcut)
	h.awaitWake()
	select {
	case <-ready:
	case <-time.After(30 * time.Second):
		t.Fatal("the renderer child returned no image outcome")
	}
	h.frame()
	return h, sup, before
}

func TestPastedImageChipShowsRendererThumbnail(t *testing.T) {
	h, sup, before := pastePreviewPNG(t)
	node, ok := h.node("Thumbnail of Pasted image")
	if !ok || node.Desc.Bounds.Size() != image.Pt(32, 16) {
		t.Fatalf("image chip thumbnail bounds = %v, present = %v; want 32×16", node.Desc.Bounds, ok)
	}
	if sup.Launches() != 1 || sup.Pixels().Used()-before != 32*16*4 {
		t.Fatalf("renderer launches = %d, cached thumbnail bytes = %d", sup.Launches(), sup.Pixels().Used()-before)
	}
}

func TestRemovingImageChipReleasesSharedPixels(t *testing.T) {
	h, sup, before := pastePreviewPNG(t)
	if sup.Pixels().Used() <= before {
		t.Fatal("the image chip admitted no pixels before removal")
	}
	h.click("Remove")
	if got := sup.Pixels().Used(); got != before {
		t.Fatalf("cache usage after removing the chip = %d bytes; before adding it = %d bytes", got, before)
	}
}

func awaitPreview(t *testing.T, h *harness, label string) image.Point {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		h.frame()
		if node, ok := h.node(label); ok {
			return node.Desc.Bounds.Size()
		}
	}
	t.Fatalf("the image chip never showed %q", label)
	return image.Point{}
}

func TestImageChipLabelShowsNameFormatAndByteSize(t *testing.T) {
	data := pngBytes(t, 3, 2)
	chip, err := imageChip("image-1", imageFile{name: "photo.gif", data: data})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := chipLabel(chip), fmt.Sprintf("Image · photo.gif · PNG · %d B", len(data)); got != want {
		t.Fatalf("image chip label = %q; want %q", got, want)
	}
}

func TestShowOpensImagePreviewAndHideReleasesIt(t *testing.T) {
	h, sup, before := pastePreviewPNG(t)
	const thumbnail, preview = 32 * 16 * 4, 64 * 32 * 4
	if h.shows("Preview of Pasted image") {
		t.Fatal("the image preview is open before Show")
	}
	h.click("Show")
	if size := awaitPreview(t, h, "Preview of Pasted image"); size != image.Pt(64, 32) {
		t.Fatalf("image preview size = %v; want the 64×32 source, which fits the column", size)
	}
	if !h.shows("Thumbnail of Pasted image") || !h.showsPrefix("Pasted image · PNG · 64 × 32 pixels · ") {
		t.Fatal("the open image chip must keep its thumbnail and show its details")
	}
	if got := sup.Pixels().Used() - before; got != thumbnail+preview {
		t.Fatalf("cached bytes with the preview open = %d; want %d", got, thumbnail+preview)
	}
	h.click("Hide")
	if h.shows("Preview of Pasted image") {
		t.Fatal("Hide left the image preview on screen")
	}
	if got := sup.Pixels().Used() - before; got != thumbnail {
		t.Fatalf("cached bytes after Hide = %d; want only the thumbnail's %d", got, thumbnail)
	}
	h.click("Show")
	awaitPreview(t, h, "Preview of Pasted image")
	h.click("Remove")
	if got := sup.Pixels().Used(); got != before {
		t.Fatalf("cache usage after removing the open chip = %d bytes; before adding it = %d bytes", got, before)
	}
}

func TestAttachingImageKeepsRestoredChipIdentityDistinct(t *testing.T) {
	h := newHarness(t, Host{})
	data := pngBytes(t, 4, 2)
	saved, err := imageChip("image-1", imageFile{name: "saved.png", data: data})
	if err != nil {
		t.Fatal(err)
	}
	h.view.drafts[testKey] = state.Draft{Attachments: []state.Attachment{saved}}
	h.frame()
	if err := h.dock.attachImage(h.env, imageFile{name: "new.png", data: data}); err != nil {
		t.Fatal(err)
	}
	chips := lastPut(h).Attachments
	if len(chips) != 2 || chips[0].ID != saved.ID || chips[1].ID == saved.ID {
		t.Fatalf("restored and new image chips must have distinct identities: %+v", chips)
	}
}
