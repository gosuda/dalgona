//go:build gui

package composer

import (
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"strings"

	"gioui.org/layout"
	"gioui.org/op"

	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/giodraw"
	"github.com/gosuda/dalgona/internal/dalgona/gui/state"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

const chipThumbnailSize = theme.Space8

type chipPicture struct {
	job   uint64
	key   figure.PreviewKey
	paint *figure.ImagePaint
}

type chipImage struct {
	data    []byte
	format  figure.ImageFormat
	details string
	err     error
	thumb   chipPicture
	full    chipPicture
}

func (img *chipImage) load(c state.Attachment) bool {
	if img.data == nil {
		_, payload, _ := strings.Cut(c.URL, ";base64,")
		img.data, img.err = base64.StdEncoding.DecodeString(payload)
	}
	return img.err == nil
}

func (img *chipImage) inspect(c state.Attachment) {
	if !img.load(c) {
		return
	}
	header, err := figure.InspectImage(img.data)
	if err != nil {
		img.err = err
		return
	}
	img.format = header.Format
	img.details = fmt.Sprintf("%s · %s · %d × %d pixels · %s", c.Name, strings.ToUpper(header.Format.String()), header.Width, header.Height, byteSize(len(img.data)))
}

func (d *Dock) chipImage(gtx layout.Context, c state.Attachment, open bool) *chipImage {
	if c.Kind != state.AttachmentImage {
		return nil
	}
	img := d.attach.images[c.ID]
	if img == nil {
		img = new(chipImage)
		d.attach.images[c.ID] = img
	}
	if img.format == 0 && img.err == nil {
		img.inspect(c)
	}
	if hub := d.host.Figures; hub != nil {
		img.refresh(gtx, hub.Supervisor, c, open)
	}
	return img
}

func (img *chipImage) refresh(gtx layout.Context, sup *figure.Supervisor, c state.Attachment, open bool) {
	if !open {
		img.full.drop(sup)
	}
	if img.err == nil {
		img.advance(gtx, sup, c, &img.thumb, float64(chipThumbnailSize))
	}
	if img.err == nil && open {
		img.advance(gtx, sup, c, &img.full, float64(gtx.Constraints.Max.X)/float64(gtx.Metric.PxPerDp))
	}
	if img.thumb.job != 0 && (!open || img.full.job != 0) {
		img.data = nil
	}
}

func (img *chipImage) advance(gtx layout.Context, sup *figure.Supervisor, c state.Attachment, p *chipPicture, side float64) {
	switch {
	case p.job == 0:
		img.submit(gtx, sup, c, p, side)
	case p.paint == nil:
		img.collect(gtx, sup, p)
	case !sup.Pixels().HasPreview(p.key):
		p.drop(sup)
		gtx.Execute(op.InvalidateCmd{})
	}
}

func (img *chipImage) submit(gtx layout.Context, sup *figure.Supervisor, c state.Attachment, p *chipPicture, side float64) {
	if !img.load(c) {
		return
	}
	job, _, err := sup.Image(figure.ImageRequest{Format: img.format, Data: img.data, Scale: float64(gtx.Metric.PxPerDp), Viewport: [2]float64{side, side}, Visible: true})
	if errors.Is(err, figure.ErrWaiting) {
		gtx.Execute(op.InvalidateCmd{At: gtx.Now.Add(theme.MotionQuick)})
		return
	}
	p.job, img.err = job, err
}

func (img *chipImage) collect(gtx layout.Context, sup *figure.Supervisor, p *chipPicture) {
	o, ok := sup.ImageResult(p.job)
	if !ok {
		return
	}
	if o.Err != nil {
		img.err = o.Err
		return
	}
	preview, ok := sup.Pixels().Preview(o.Preview)
	if !ok {
		p.drop(sup)
		gtx.Execute(op.InvalidateCmd{})
		return
	}
	p.key, p.paint = o.Preview, figure.NewImagePaint(preview)
}

func (p *chipPicture) drop(sup *figure.Supervisor) {
	if p.job != 0 {
		sup.ReleaseImage(p.job)
	}
	*p = chipPicture{}
}

func (img *chipImage) thumbnail(gtx layout.Context, palette theme.Palette, name string) layout.Dimensions {
	side := dp(gtx, chipThumbnailSize)
	box := gtx.Constraints.Constrain(image.Pt(side, side))
	gtx.Constraints = layout.Exact(box)
	if img.thumb.paint == nil {
		giodraw.FillRRect(gtx, palette.Tone, image.Rectangle{Max: box}, dp(gtx, theme.RadiusTag))
		return layout.Dimensions{Size: box}
	}
	return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return img.thumb.paint.Layout(gtx, box, "Thumbnail of "+name)
	})
}

func (img *chipImage) preview(gtx layout.Context, name string) layout.Dimensions {
	side := gtx.Constraints.Max.X
	return img.full.paint.Layout(gtx, image.Pt(side, side), "Preview of "+name)
}

func (d *Dock) releaseChip(id string) {
	if img, hub := d.attach.images[id], d.host.Figures; img != nil && hub != nil {
		img.thumb.drop(hub.Supervisor)
		img.full.drop(hub.Supervisor)
	}
	delete(d.attach.images, id)
	delete(d.attach.shown, id)
	delete(d.attach.rows.show, id)
	delete(d.attach.rows.remove, id)
}

func (d *Dock) releaseChips() {
	for id := range d.attach.images {
		d.releaseChip(id)
	}
	clear(d.attach.shown)
	clear(d.attach.rows.show)
	clear(d.attach.rows.remove)
}
