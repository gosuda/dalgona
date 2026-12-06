//go:build gui

package manage

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"testing"
	"time"

	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
)

func TestMain(m *testing.M) {
	if figure.IsChild(os.Args) {
		os.Exit(figure.ServeChild(figure.Fonts{}))
	}
	os.Exit(m.Run())
}

func storedPNG(t *testing.T, w, h int) string {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

type rendererCase struct {
	r      *rig
	p      *Files
	server *workspaceServer
	sup    *figure.Supervisor
	woke   <-chan struct{}
}

func rendererRig(t *testing.T) rendererCase {
	t.Helper()
	sup, err := figure.NewSupervisor(figure.SupervisorConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sup.Close)
	woke := make(chan struct{}, 1)
	hub := figure.NewHub(sup, func() {
		select {
		case woke <- struct{}{}:
		default:
		}
	})
	r, p, server := filesRig(t)
	r.hub.deps.Figures = hub
	return rendererCase{r: r, p: p, server: server, sup: sup, woke: woke}
}

func openPicture(t *testing.T, r *rig, p *Files, server *workspaceServer, data string) {
	t.Helper()
	server.replace("pic.png", "rp", data)
	r.click(p, "Refresh")
	r.settle(p, &p.work)
	r.click(p, "File pic.png")
	r.settle(p, &p.work)
}

func TestFilesPreviewAnImageThroughTheRendererChild(t *testing.T) {
	c := rendererRig(t)
	r, p, server, sup := c.r, c.p, c.server, c.sup
	before := sup.Pixels().Used()
	openPicture(t, r, p, server, storedPNG(t, 64, 32))
	select {
	case <-c.woke:
	case <-time.After(30 * time.Second):
		t.Fatal("the renderer child returned no image outcome")
	}
	r.frame(p)
	r.frame(p)
	node, ok := r.find("Image pic.png")
	if !ok || node.Desc.Bounds.Size() != image.Pt(64, 32) {
		t.Fatalf("image preview bounds %v (present %v), want 64 × 32 among %s", node.Desc.Bounds, ok, r.labels())
	}
	r.mustShow("Image 64 × 32 pixels")
	r.mustHide("Rendering the preview")
	if sup.Launches() != 1 || sup.Pixels().Used() <= before {
		t.Fatalf("renderer launches %d, cached preview bytes %d; want the child to decode the file", sup.Launches(), sup.Pixels().Used()-before)
	}
	mustLackEditor(t, r, p)
	p.doc.reset()
	if p.doc.picture.job != 0 || p.doc.picture.paint != nil {
		t.Fatalf("closing the file kept its render job %d", p.doc.picture.job)
	}
}

func TestFilesShowTheImageLimitWithoutStartingTheRenderer(t *testing.T) {
	c := rendererRig(t)
	r, p, server, sup := c.r, c.p, c.server, c.sup
	openPicture(t, r, p, server, string(pngHeader(9000, 9000)))
	r.frame(p)
	r.mustShow("No preview: image attachment limit exceeded: the image has 81000000 pixels")
	r.button("Export file")
	mustLackEditor(t, r, p)
	if sup.Launches() != 0 {
		t.Fatalf("an image over the pixel limit launched the renderer %d times", sup.Launches())
	}
}

func TestFilesShowAnUndecodableImageAsBinary(t *testing.T) {
	c := rendererRig(t)
	r, p, server, sup := c.r, c.p, c.server, c.sup
	openPicture(t, r, p, server, "\x89PNG but not really")
	r.mustShow("Binary file; it is not shown as text.")
	if sup.Launches() != 0 {
		t.Fatalf("bytes without an image header launched the renderer %d times", sup.Launches())
	}
}

func TestFilesNameTheMissingRendererInsteadOfDecodingInProcess(t *testing.T) {
	r, p, server := filesRig(t)
	openPicture(t, r, p, server, storedPNG(t, 8, 4))
	r.mustShow("Image 8 × 4 pixels. No preview: the figure renderer is not running in this window.")
	if _, ok := r.find("Image pic.png"); ok {
		t.Fatal("the panel drew an image without the renderer child")
	}
}

func TestFilesStopLoadingAnImageLargerThanThePreviewLimit(t *testing.T) {
	c := rendererRig(t)
	r, p, server, sup := c.r, c.p, c.server, c.sup
	openPicture(t, r, p, server, string(make([]byte, figure.ImageEncodedLimit+1<<20)))
	r.mustShow("This file is 6.0 MiB; the viewer loads at most 5.0 MiB. Export it to open it elsewhere.")
	if len(p.doc.loaded.Data) != 0 || sup.Launches() != 0 {
		t.Fatalf("the viewer kept %d bytes and launched the renderer %d times for an image over the limit", len(p.doc.loaded.Data), sup.Launches())
	}
}
