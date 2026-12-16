package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/gosuda/dalgona/internal/dal/diagram"
)

var diagramBudget = diagram.DefaultTimeout

const (
	diagramSourceLimit = diagram.SourceLimit
	diagramRenders     = diagram.DefaultWorkers
)

func isDiagramLang(lang string) bool {
	return diagram.IsKind(lang)
}

type drawFunc func(ctx context.Context, kind, source string) (string, error)

type diagramMode uint8

const (
	diagramModeBoxArt diagramMode = iota
	diagramModeImage
	diagramModeSource
)

func (m diagramMode) label() string {
	switch m {
	case diagramModeBoxArt:
		return "box"
	case diagramModeImage:
		return "image"
	case diagramModeSource:
		return "source"
	}
	return "source"
}

type diagramEntry struct {
	kind        string
	source      string
	boxLines    []string
	imageLines  []string
	kittyUpload string
	itermSeq    string
	kittyID     uint32
	kittyGen    uint64
	imageProto  diagram.ImageProto
	sourceLines []string
	mode        diagramMode
}

func (d *diagramEntry) currentLines() []string {
	if d == nil {
		return nil
	}
	switch d.mode {
	case diagramModeImage:
		if len(d.imageLines) > 0 {
			return d.imageLines
		}
	case diagramModeBoxArt:
		if len(d.boxLines) > 0 {
			return d.boxLines
		}
	case diagramModeSource:
	}
	return d.sourceLines
}

func (d *diagramEntry) isImage() bool {
	return d != nil && d.mode == diagramModeImage && len(d.imageLines) > 0
}

func (d *diagramEntry) cycleMode() bool {
	if d == nil {
		return false
	}
	order := d.availableModes()
	if len(order) < 2 {
		return false
	}
	idx := slices.Index(order, d.mode)
	d.mode = order[(idx+1)%len(order)]
	return true
}

func (d *diagramEntry) availableModes() []diagramMode {
	var modes []diagramMode
	if len(d.boxLines) > 0 {
		modes = append(modes, diagramModeBoxArt)
	}
	if len(d.imageLines) > 0 {
		modes = append(modes, diagramModeImage)
	}
	modes = append(modes, diagramModeSource)
	return modes
}

type renderedMsg struct {
	key     string
	lines   []string
	diagram *diagramEntry
}

type heldCommit struct {
	key     string
	lines   []string
	waiting bool
	root    string
	summary *row
}

func (m *model) diagramRenderer() *diagram.Renderer {
	if m.out.diagrams != nil {
		return m.out.diagrams
	}
	opts := diagram.Options{
		Timeout:      diagramBudget,
		MaxWorkers:   diagramRenders,
		CacheEntries: diagram.DefaultCacheEntries,
	}
	if m.out.draw != nil {
		opts.RunFunc = wrapDrawFunc(m.out.draw)
	}
	m.out.diagrams = diagram.NewRenderer(opts)
	return m.out.diagrams
}

func wrapDrawFunc(draw drawFunc) func(context.Context, diagram.Request, uint32) (diagram.Result, error) {
	return func(ctx context.Context, req diagram.Request, _ uint32) (diagram.Result, error) {
		type drawn struct {
			art string
			err error
		}
		done := make(chan drawn, 1)
		go func() {
			defer func() {
				if r := recover(); r != nil {
					done <- drawn{err: fmt.Errorf("render panic: %v", r)}
				}
			}()
			art, err := draw(ctx, string(req.Kind), req.Source)
			done <- drawn{art: art, err: err}
		}()
		select {
		case out := <-done:
			if out.err != nil {
				return diagram.Result{BoxErr: out.err.Error()}, nil
			}
			return diagram.Result{BoxArt: out.art}, nil
		case <-ctx.Done():
			return diagram.Result{}, ctx.Err()
		}
	}
}

func (m *model) commitDiagram(key string, b block) {
	placeholder := diagramSourceCard("diagram "+b.diagram+m.iconSet().separator+"drawing", b)
	if !m.keepEntry(key, placeholder) {
		return
	}
	entries := m.out.entries
	if j := slices.IndexFunc(entries, func(e entry) bool { return e.key == key }); j >= 0 {
		entries[j].diagram = &diagramEntry{
			kind:        b.diagram,
			source:      b.text,
			sourceLines: placeholder,
			mode:        diagramModeSource,
		}
	}
	m.out.held = append(m.out.held, heldCommit{key: key, waiting: true, root: m.linkRoot()})
	m.out.launch = append(m.out.launch, m.renderDiagramBlock(key, b))
}

func (m *model) diagramRequest(b block) diagram.Request {
	maxCols := max(20, terminalWidth(m.screen.width)-len(rowGutter))
	maxRows := reviewBodyRows(max(12, m.screen.height))
	palette := m.screen.dockTheme().name
	dark := palette == themeNight || palette == themeSoftNight
	proto := diagram.ImageProto(m.screen.imgProto)
	return diagram.Request{
		Kind:      diagram.Kind(b.diagram),
		Source:    b.text,
		MaxCols:   maxCols,
		MaxRows:   maxRows,
		Dark:      dark,
		Palette:   string(palette),
		Proto:     proto,
		WantImage: proto != diagram.ProtoNone,
	}
}

func (m *model) renderDiagramBlock(key string, b block) tea.Cmd {
	renderer := m.diagramRenderer()
	req := m.diagramRequest(b)
	separator := m.iconSet().separator
	return m.conn.link.scope(func() tea.Msg {
		lines, diag := renderDiagramResult(renderer, req, b, separator)
		return renderedMsg{key: key, lines: lines, diagram: diag}
	})
}

func renderDiagramResult(renderer *diagram.Renderer, req diagram.Request, b block, separator string) ([]string, *diagramEntry) {
	res, err := renderer.Render(context.Background(), req)
	imageLines, itermSeq := splitDiagramImage(req.Proto, res.ImageLines)
	diag := &diagramEntry{
		kind:        b.diagram,
		source:      b.text,
		imageLines:  imageLines,
		kittyUpload: res.KittyUpload,
		itermSeq:    itermSeq,
		kittyID:     res.KittyID,
		imageProto:  req.Proto,
	}
	switch {
	case errors.Is(err, diagram.ErrTooLarge):
		diag.sourceLines = diagramSourceCard("diagram "+b.diagram+": too large to draw"+separator+"source shown", b)
		diag.mode = diagramModeSource
		return diag.sourceLines, diag
	case err != nil || res.BoxArt == "":
		diag.sourceLines = diagramSourceCard("diagram "+b.diagram+": render failed"+separator+"source shown", b)
		diag.mode = diagramModeSource
		return diag.sourceLines, diag
	}
	artLines := strings.Split(strings.TrimRight(res.BoxArt, "\n"), "\n")
	diag.boxLines = gutterCard(append([]string{"diagram " + b.diagram + separator + strconv.Itoa(len(artLines)) + " rows"}, artLines...))
	diag.sourceLines = diagramSourceCard("diagram "+b.diagram+separator+"source", b)
	diag.mode = diagramModeBoxArt
	return diag.boxLines, diag
}

func splitDiagramImage(proto diagram.ImageProto, lines []string) ([]string, string) {
	if proto != diagram.ProtoIterm || len(lines) == 0 || lines[0] == "" {
		return lines, ""
	}
	return make([]string, len(lines)), lines[0]
}

func diagramSourceCard(head string, b block) []string {
	return gutterCard(append([]string{head}, strings.Split(b.text, "\n")...))
}

func gutterCard(lines []string) []string {
	out := make([]string, 0, len(lines)+1)
	for _, line := range lines {
		if line != "" {
			line = rowGutter + line
		}
		out = append(out, line)
	}
	return append(out, "")
}

func (m *model) takeRenderCommands() tea.Cmd {
	if len(m.out.launch) == 0 {
		return nil
	}
	command := tea.Batch(m.out.launch...)
	m.out.launch = nil
	return command
}

func (m *model) applyRendered(msg renderedMsg) {
	i := slices.IndexFunc(m.out.held, func(h heldCommit) bool { return h.waiting && h.key == msg.key })
	if i < 0 {
		return
	}
	m.out.held[i] = heldCommit{lines: msg.lines, root: m.out.held[i].root}
	entries := m.out.entries
	if j := slices.IndexFunc(entries, func(e entry) bool { return e.key == msg.key }); j >= 0 {
		if msg.diagram != nil && msg.diagram.kittyUpload != "" {
			m.out.kittyGen++
			msg.diagram.kittyGen = m.out.kittyGen
		}
		updated := newEntry(msg.key, msg.lines)
		updated.diagram = msg.diagram
		entries[j] = updated
		if m.review != nil {
			m.fitReview()
		}
	}
	ready := 0
	for ready < len(m.out.held) && !m.out.held[ready].waiting {
		m.appendPending(m.out.held[ready])
		ready++
	}
	m.out.held = slices.Delete(m.out.held, 0, ready)
}

func (m *model) heldLines() int {
	n := 0
	for _, held := range m.out.held {
		n += len(held.lines)
	}
	return n
}

func (m *model) trackKittyID(id uint32) {
	if id < diagram.MinKittyImageID || slices.Contains(m.out.kittyIDs, id) {
		return
	}
	m.out.kittyIDs = append(m.out.kittyIDs, id)
}

func (m *model) hasKittyUpload(key kittyUploadKey) bool {
	_, ok := m.out.kittyUploaded[key]
	return ok
}

func (m *model) recordKittyUpload(key kittyUploadKey) {
	if m.out.kittyUploaded == nil {
		m.out.kittyUploaded = make(map[kittyUploadKey]struct{})
	}
	m.out.kittyUploaded[key] = struct{}{}
}

func (m *model) kittyCleanupSequence() string {
	clear(m.out.kittyUploaded)
	if len(m.out.kittyIDs) == 0 {
		return ""
	}
	seq := diagram.KittyDeleteAll(m.out.kittyIDs)
	m.out.kittyIDs = nil
	return seq
}
