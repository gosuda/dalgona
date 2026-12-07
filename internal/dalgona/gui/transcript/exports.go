//go:build gui

package transcript

import (
	"context"
	"errors"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/gosuda/dalgona/internal/dalgona/gui/document"
	"github.com/gosuda/dalgona/internal/dalgona/gui/figure"
	"github.com/gosuda/dalgona/internal/dalgona/gui/platform"
	"github.com/gosuda/dalgona/internal/dalgona/gui/theme"
)

var errNoFaces = errors.New("figure export needs the bundled text faces; restart dalgona")

type saver func(context.Context, platform.DialogRequest) (platform.DialogResult, error)

type exporter struct {
	mu     sync.Mutex
	busy   bool
	status string
	done   bool
	stop   context.CancelFunc
}

func (e *exporter) claim() (context.Context, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.busy {
		return nil, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.busy, e.stop = true, cancel
	return ctx, true
}

func (e *exporter) finish(status string) {
	e.mu.Lock()
	e.stop()
	e.stop = nil
	e.busy, e.status, e.done = false, status, true
	e.mu.Unlock()
}

func (e *exporter) cancel() {
	e.mu.Lock()
	stop := e.stop
	e.mu.Unlock()
	if stop != nil {
		stop()
	}
}

func (e *exporter) take() (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	status, done := e.status, e.done
	e.done = false
	return status, done
}

func (t *Transcript) startSave(title, name string, write func(io.Writer) error) {
	t.beginSave(saveRequest{title: title, filename: name, write: plain(write)})
}

func (t *Transcript) startImageSave(title, name string, data []byte, release func()) {
	t.beginSave(saveRequest{title: title, filename: name, release: release, write: plain(func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})})
}

func plain(write func(io.Writer) error) func(io.Writer, int) error {
	return func(w io.Writer, _ int) error { return write(w) }
}

func (t *Transcript) startPNGSave(title, name string, density float32, raster func(io.Writer, float32) error) {
	choice, scales := pngScales(density)
	t.beginSave(saveRequest{title: title, filename: name, choice: choice, write: func(w io.Writer, picked int) error {
		return raster(w, scales[picked])
	}})
}

const maxPNGScale = 4

func pngScales(density float32) (platform.DialogChoice, []float32) {
	density = max(density, 1)
	scales := []float32{density}
	for s := float32(1); s <= maxPNGScale; s++ {
		if math.Abs(float64(s-density)) >= 0.005 {
			scales = append(scales, s)
		}
	}
	slices.Sort(scales)
	choice := platform.DialogChoice{Label: "Scale", Options: make([]string, len(scales))}
	for i, s := range scales {
		choice.Options[i] = strconv.FormatFloat(math.Round(float64(s)*100)/100, 'f', -1, 64) + "×"
		if s == density {
			choice.Options[i] += " (this display)"
			choice.Default = i
		}
	}
	return choice, scales
}

type saveRequest struct {
	title, filename string
	choice          platform.DialogChoice
	release         func()
	write           func(io.Writer, int) error
}

func (r *saveRequest) releaseSource() {
	r.write = nil
	if r.release != nil {
		r.release()
		r.release = nil
	}
}

func (t *Transcript) beginSave(req saveRequest) {
	if t.deps.Save == nil {
		req.releaseSource()
		t.notice = "Export failed: " + errNoSave.Error()
		return
	}
	ctx, ok := t.exports.claim()
	if !ok {
		req.releaseSource()
		t.notice = "An export is still running; wait for it to finish."
		return
	}
	t.notice = "Choose where to save the " + req.title + "."
	save, wake := saver(t.deps.Save), t.deps.Wake
	go func() {
		status := saveTo(ctx, save, req)
		req.releaseSource()
		t.exports.finish(status)
		if wake != nil {
			wake()
		}
	}()
}

func saveTo(ctx context.Context, save saver, req saveRequest) string {
	answer, err := save(ctx, platform.DialogRequest{Kind: platform.DialogSaveFile, Title: "Save " + req.title, SuggestedName: req.filename, Choice: req.choice})
	if err != nil || answer.Cancelled || len(answer.Files) != 1 {
		return exportOutcome(err, answer)
	}
	picked, err := req.choice.Chosen(answer.Choice)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return exportOutcome(err, platform.DialogResult{})
	}
	if err := document.SaveFile(ctx, answer.Files[0], func(w io.Writer) error { return req.write(w, picked) }); err != nil {
		return "Export failed; the destination was not replaced: " + err.Error()
	}
	saved := "Saved the " + req.title
	if len(req.choice.Options) > 0 {
		saved += " at " + strings.TrimSuffix(req.choice.Options[picked], " (this display)")
	}
	return saved + " to " + answer.Files[0]
}

func (t *Transcript) saveFormula(source, ext string, scale float32) {
	l, err := t.mathLayout(source, float32(theme.SizeBody)*1.2, true)
	if err != nil {
		t.notice = "Export failed: " + err.Error()
		return
	}
	if ext == ".png" {
		t.startPNGSave("formula as png", "formula.png", scale, l.WritePNG)
		return
	}
	t.startSave("formula as "+ext[1:], "formula"+ext, l.WriteSVG)
}

func (t *Transcript) saveDiagram(list *figure.List, ext string, scale float32) {
	faces := t.deps.FigureText
	if faces == nil {
		t.notice = "Export failed: " + errNoFaces.Error()
		return
	}
	if ext == ".png" {
		t.startPNGSave("figure as png", "figure.png", scale, func(w io.Writer, s float32) error {
			return figure.WritePNG(w, list, faces, s)
		})
		return
	}
	t.startSave("figure as "+ext[1:], "figure"+ext, func(w io.Writer) error { return figure.WriteSVG(w, list, faces) })
}
