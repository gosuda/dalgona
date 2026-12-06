//go:build gui

package manage

import (
	"errors"
	"fmt"
	"image"
	"path"

	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const imageViewHeight = 480

type filePicture struct {
	header figure.ImageHeader
	err    error
	sup    *figure.Supervisor
	job    uint64
	paint  *figure.ImagePaint
}

func inspectPicture(data []byte) (docKind, filePicture) {
	header, err := figure.InspectImage(data)
	switch {
	case errors.Is(err, figure.ErrImageLimit):
		return docImage, filePicture{err: err}
	case err != nil:
		return docBinary, filePicture{}
	}
	return docImage, filePicture{header: header}
}

func (p *filePicture) render(gtx layout.Context, hub *figure.Hub, data []byte, box image.Point) {
	if p.err != nil || hub == nil || box.X <= 0 || box.Y <= 0 {
		return
	}
	switch {
	case p.job == 0:
		p.submit(gtx, hub.Supervisor, data, box)
	case p.paint == nil || !p.paint.Live():
		p.collect(gtx)
	}
}

func (p *filePicture) submit(gtx layout.Context, sup *figure.Supervisor, data []byte, box image.Point) {
	scale := float64(gtx.Metric.PxPerDp)
	viewport := [2]float64{float64(box.X) / scale, float64(box.Y) / scale}
	job, _, err := sup.Image(figure.ImageRequest{Format: p.header.Format, Data: data, Scale: scale, Viewport: viewport, Visible: true})
	if errors.Is(err, figure.ErrWaiting) {
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(theme.MotionQuick)})
		return
	}
	p.sup, p.job, p.err = sup, job, err
}

func (p *filePicture) collect(gtx layout.Context) {
	o, ok := p.sup.ImageResult(p.job)
	if !ok {
		return
	}
	if o.Err != nil {
		p.err = o.Err
		return
	}
	pic, ok := p.sup.Pixels().Paint(o.Preview)
	if !ok {
		p.release()
		gtx.Execute(op.InvalidateCmd{})
		return
	}
	if p.paint != nil {
		p.paint.Release()
	}
	p.paint = pic
}

func (p *filePicture) release() {
	if p.paint != nil {
		p.paint.Release()
	}
	if p.sup != nil {
		p.sup.ReleaseImage(p.job)
	}
	p.sup, p.job, p.paint = nil, 0, nil
}

func (p *filePicture) caption(hub *figure.Hub) (tone, string) {
	size := fmt.Sprintf("Image %d × %d pixels", p.header.Width, p.header.Height)
	switch {
	case p.err != nil:
		return toneFailed, "No preview: " + p.err.Error()
	case hub == nil:
		return toneWarning, size + ". No preview: the figure renderer is not running in this window."
	case p.paint == nil:
		return toneDim, size + ". Rendering the preview…"
	}
	return toneDim, size
}

func (d *document) imageView(hub *figure.Hub) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		box := image.Pt(gtx.Constraints.Max.X, min(gtx.Constraints.Max.Y, gtx.Dp(unit.Dp(imageViewHeight))))
		d.picture.render(gtx, hub, d.loaded.Data, box)
		if d.picture.paint == nil {
			return layout.Dimensions{}
		}
		return d.picture.paint.Layout(gtx, box, "Image "+path.Base(d.path))
	}
}

func (d *document) imageCaption(env scene, hub *figure.Hub) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		t, text := d.picture.caption(hub)
		return say(gtx, env, t, text)
	}
}
