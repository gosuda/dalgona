//go:build gui

package terminal

import (
	"container/list"
	"hash/maphash"
	"runtime"
	"sync"
	"weak"

	"gioui.org/font"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/text"
	"gioui.org/unit"

	"github.com/gosuda/dalgona/internal/dalgona/vtstate"
)

const (
	maxCachedRows    = 512
	maxCachedMetrics = 32
)

var (
	shaperCachesMu sync.Mutex
	shaperCaches   = map[weak.Pointer[text.Shaper]]*rowCache{}
	linkedCell     = new(vtstate.Link)
	rowHashSeed    = maphash.MakeSeed()
)

type metricsKey struct {
	font     font.Font
	textSize unit.Sp
	pxPerSp  float32
	locale   system.Locale
}

type rowStyleKey struct {
	palette  Palette
	font     font.Font
	textSize unit.Sp
	pxPerDp  float32
	pxPerSp  float32
	locale   system.Locale
	columns  int
}

type rowCacheKey struct {
	lineID int64
	style  rowStyleKey
}

type rowCursor struct {
	visible bool
	column  int
	shape   vtstate.CursorShape
}

type rowSelection struct {
	active bool
	start  int
	end    int
}

func (s rowSelection) covers(x int) bool {
	return s.active && x >= s.start && x <= s.end
}

type rowSpec struct {
	metrics   cellMetrics
	boundary  bool
	cursor    rowCursor
	selection rowSelection
	hash      uint64
	cells     []vtstate.Cell
}

type cachedRow struct {
	key  rowCacheKey
	spec rowSpec
	call op.CallOp
}

func (e *cachedRow) matches(spec rowSpec, cells []vtstate.Cell) bool {
	return e.spec.hash == spec.hash &&
		e.spec.metrics == spec.metrics &&
		e.spec.boundary == spec.boundary &&
		e.spec.cursor == spec.cursor &&
		e.spec.selection == spec.selection &&
		cellsMatch(e.spec.cells, cells)
}

type rowCache struct {
	shaper  weak.Pointer[text.Shaper]
	limit   int
	mu      sync.Mutex
	items   map[rowCacheKey]*list.Element
	order   *list.List
	metrics map[metricsKey]cellMetrics
}

func newRowCache(shaper weak.Pointer[text.Shaper], limit int) *rowCache {
	return &rowCache{
		shaper:  shaper,
		limit:   limit,
		items:   make(map[rowCacheKey]*list.Element),
		order:   list.New(),
		metrics: make(map[metricsKey]cellMetrics),
	}
}

func cacheForShaper(shaper *text.Shaper) *rowCache {
	if shaper == nil {
		return newRowCache(weak.Pointer[text.Shaper]{}, maxCachedRows)
	}
	wp := weak.Make(shaper)
	shaperCachesMu.Lock()
	if c, ok := shaperCaches[wp]; ok {
		shaperCachesMu.Unlock()
		runtime.KeepAlive(shaper)
		return c
	}
	c := newRowCache(wp, maxCachedRows)
	shaperCaches[wp] = c
	shaperCachesMu.Unlock()
	runtime.AddCleanup(shaper, func(key weak.Pointer[text.Shaper]) {
		shaperCachesMu.Lock()
		if shaperCaches[key] == c {
			delete(shaperCaches, key)
		}
		shaperCachesMu.Unlock()
	}, wp)
	runtime.KeepAlive(shaper)
	return c
}

func (c *rowCache) metricsFor(p *Painter, gtx layout.Context) cellMetrics {
	key := metricsKey{
		font:     p.Font,
		textSize: p.TextSize,
		pxPerSp:  gtx.Metric.PxPerSp,
		locale:   gtx.Locale,
	}
	c.mu.Lock()
	if m, ok := c.metrics[key]; ok {
		c.mu.Unlock()
		return m
	}
	c.mu.Unlock()
	m := p.computeMetrics(gtx)
	c.mu.Lock()
	if len(c.metrics) >= maxCachedMetrics {
		clear(c.metrics)
	}
	c.metrics[key] = m
	c.mu.Unlock()
	return m
}

func (c *rowCache) lookup(key rowCacheKey, spec rowSpec, cells []vtstate.Cell) (op.CallOp, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.items[key]
	if !ok {
		return op.CallOp{}, false
	}
	entry := elem.Value.(*cachedRow)
	if !entry.matches(spec, cells) {
		return op.CallOp{}, false
	}
	c.order.MoveToFront(elem)
	return entry.call, true
}

func (c *rowCache) store(key rowCacheKey, spec rowSpec, cells []vtstate.Cell, call op.CallOp) int {
	spec.cells = cloneCells(cells)
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, ok := c.items[key]; ok {
		entry := elem.Value.(*cachedRow)
		entry.spec = spec
		entry.call = call
		c.order.MoveToFront(elem)
		return 0
	}
	evicted := 0
	for len(c.items) >= c.limit && c.order.Len() > 0 {
		oldest := c.order.Back()
		item := oldest.Value.(*cachedRow)
		c.order.Remove(oldest)
		delete(c.items, item.key)
		evicted++
	}
	c.items[key] = c.order.PushFront(&cachedRow{key: key, spec: spec, call: call})
	return evicted
}

func (c *rowCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

func (c *rowCache) callFor(key rowCacheKey) (op.CallOp, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.items[key]
	if !ok {
		return op.CallOp{}, false
	}
	return elem.Value.(*cachedRow).call, true
}

func hashCells(cells []vtstate.Cell) uint64 {
	var h maphash.Hash
	h.SetSeed(rowHashSeed)
	var buf [19]byte
	for _, c := range cells {
		_, _ = h.WriteString(c.Text)
		_ = h.WriteByte(0)
		buf[0] = c.Width
		buf[1] = byte(c.Style.Attributes)
		buf[2] = byte(c.Style.Underline)
		buf[3] = boolByte(c.Link != nil)
		packColor(buf[4:9], c.Style.Foreground)
		packColor(buf[9:14], c.Style.Background)
		packColor(buf[14:19], c.Style.UnderlineColor)
		_, _ = h.Write(buf[:])
	}
	return h.Sum64()
}

func boolByte(v bool) byte {
	if v {
		return 1
	}
	return 0
}

func packColor(dst []byte, c vtstate.Color) {
	dst[0] = byte(c.Kind)
	dst[1] = c.Index
	dst[2] = c.Red
	dst[3] = c.Green
	dst[4] = c.Blue
}

func cloneCells(cells []vtstate.Cell) []vtstate.Cell {
	if len(cells) == 0 {
		return nil
	}
	out := make([]vtstate.Cell, len(cells))
	for i, c := range cells {
		if c.Link != nil {
			c.Link = linkedCell
		}
		out[i] = c
	}
	return out
}

func cellsMatch(a, b []vtstate.Cell) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !cellEqual(a[i], b[i]) {
			return false
		}
	}
	return true
}

func cellEqual(a, b vtstate.Cell) bool {
	return a.Text == b.Text &&
		a.Width == b.Width &&
		a.Style == b.Style &&
		(a.Link != nil) == (b.Link != nil)
}
