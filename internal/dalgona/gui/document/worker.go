package document

import (
	"strings"
	"sync"
)

const (
	frameParseBytes = 16 << 10
	frameCopyBlocks = 16 << 10
	parseWorkers    = 2
)

var parseSlots = make(chan struct{}, parseWorkers)

type Parsed struct {
	Doc    *Document
	Change Change
	Err    error
}

type Job struct {
	base   *Document
	done   chan struct{}
	stop   chan struct{}
	halt   sync.Once
	result Parsed
}

func Build(header Header, source string, wake func()) (*Document, *Job, error) {
	if header.Format != FormatMarkdown || len(source) <= frameParseBytes {
		d, err := New(header, source)
		return d, nil, err
	}
	d, err := newDocument(header, source)
	if err != nil {
		return nil, nil, err
	}
	d.hold()
	return d, d.start(source, header.Open, wake), nil
}

func (d *Document) hold() {
	d.placeholder, d.literal = true, true
	d.regions, d.definitions, d.diagnostics = nil, nil, nil
	d.blocks = d.literalBlocks(nil, nil, patchScan{})
	d.finish(0)
}

func (d *Document) Placeholder() bool { return d.placeholder }

func (d *Document) InFrame(source string, open bool) bool {
	switch {
	case source != d.source || d.placeholder:
		return d.header.Format != FormatMarkdown ||
			d.parseBytes(source) <= frameParseBytes && (!d.extends(source) || len(d.blocks) <= frameCopyBlocks)
	case d.header.Open && !open:
		return len(d.blocks) <= frameCopyBlocks
	}
	return true
}

func (d *Document) parseBytes(source string) int {
	switch {
	case !d.extends(source), !d.literal && len(source) > MaxMarkdownBytes:
		return len(source)
	case d.literal:
		return len(source) - len(d.source)
	}
	if tail := d.tailRegion(); tail < len(d.regions) {
		return len(source) - d.regions[tail].start
	}
	return len(source)
}

func (d *Document) extends(source string) bool {
	return !d.placeholder && d.header.Open && len(source) > len(d.source) && strings.HasPrefix(source, d.source)
}

func (d *Document) Advance(source string, open bool, wake func()) (Parsed, *Job) {
	if d.InFrame(source, open) {
		return d.step(source, open), nil
	}
	if d.source != "" || d.placeholder {
		return Parsed{}, d.start(source, open, wake)
	}
	next, change, err := d.replace(source, (*Document).hold)
	if err != nil {
		return Parsed{Err: err}, nil
	}
	return Parsed{Doc: next, Change: change}, next.start(source, open, wake)
}

func (d *Document) step(source string, open bool) Parsed {
	var p Parsed
	switch {
	case d.extends(source):
		p.Doc, p.Change, p.Err = d.Append(source[len(d.source):])
	case source != d.source || d.placeholder:
		p.Doc, p.Change, p.Err = d.Replace(source)
	case d.header.Open && !open:
		p.Doc, p.Change, p.Err = d.Close()
	}
	return p
}

func (d *Document) start(source string, open bool, wake func()) *Job {
	j := &Job{base: d, done: make(chan struct{}), stop: make(chan struct{})}
	go j.run(source, open, wake)
	return j
}

func (j *Job) run(source string, open bool, wake func()) {
	select {
	case parseSlots <- struct{}{}:
	case <-j.stop:
		close(j.done)
		return
	}
	j.result = j.base.step(source, open)
	<-parseSlots
	close(j.done)
	select {
	case <-j.stop:
	default:
		if wake != nil {
			wake()
		}
	}
}

func (j *Job) Base() *Document { return j.base }

func (j *Job) Done() <-chan struct{} { return j.done }

func (j *Job) Result() (Parsed, bool) {
	select {
	case <-j.done:
		return j.result, true
	default:
		return Parsed{}, false
	}
}

func (j *Job) Stop() {
	j.halt.Do(func() { close(j.stop) })
}
