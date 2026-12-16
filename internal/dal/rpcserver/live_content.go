package rpcserver

import (
	"container/list"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/gosuda/dalgona/internal/dal/rpc"

	"github.com/gosuda/dalgona/internal/dal/agent"
	"github.com/gosuda/dalgona/internal/dal/agent/event"
)

type liveRef struct {
	key      string
	threadID string
	turnID   string
	itemID   string
	field    string
	head     uint64
	ordinal  uint64
	blob     *event.BlobRef
	spill    *rpc.OutputSpill
	content  frozenContent
	total    int64
	digest   string
	used     time.Time
	cost     int
	reads    int
	element  *list.Element
}

type liveContents struct {
	mu     sync.Mutex
	refs   map[string]*liveRef
	order  *list.List
	bytes  int
	closed bool
}

func newLiveContents() *liveContents {
	return &liveContents{refs: map[string]*liveRef{}, order: list.New()}
}

func (c *liveContents) register(ref *liveRef) (string, error) {
	ref.prepare()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || ref.cost > liveMetadataLimit {
		return "", rpc.NativeKind(rpc.ErrorLimitExceeded)
	}
	if err := c.makeRoomLocked(1, ref.cost); err != nil {
		return "", err
	}
	c.insertLocked(ref)
	return ref.key, nil
}

func (r *liveRef) prepare() {
	r.key = newHandle()
	r.used = time.Now()
	r.cost = len(r.key) + len(r.threadID) + len(r.turnID) + len(r.itemID) + len(r.field) + len(r.digest) + 128
}

func (c *liveContents) makeRoomLocked(count, cost int) error {
	victim := c.order.Front()
	for len(c.refs)+count > liveReferenceLimit || c.bytes+cost > liveMetadataLimit {
		for victim != nil && victim.Value.(*liveRef).reads > 0 {
			victim = victim.Next()
		}
		if victim == nil {
			return rpc.NativeKind(rpc.ErrorLimitExceeded)
		}
		next := victim.Next()
		c.dropLocked(victim.Value.(*liveRef))
		victim = next
	}
	return nil
}

func (c *liveContents) insertLocked(ref *liveRef) {
	ref.element = c.order.PushBack(ref)
	c.refs[ref.key] = ref
	c.bytes += ref.cost
}

func (c *liveContents) registerSpilled(refs []*liveRef) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cost := 0
	for _, ref := range refs {
		cost += ref.cost
	}
	if c.closed || len(refs) > liveReferenceLimit || cost > liveMetadataLimit {
		return rpc.NativeKind(rpc.ErrorLimitExceeded)
	}
	if err := c.makeRoomLocked(len(refs), cost); err != nil {
		return err
	}
	for _, ref := range refs {
		c.insertLocked(ref)
	}
	return nil
}

func (c *liveContents) dropLocked(ref *liveRef) {
	c.order.Remove(ref.element)
	delete(c.refs, ref.key)
	c.bytes -= ref.cost
	ref.releaseContent()
}

func (c *liveContents) bind(refs []*liveRef, ordinal uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, ref := range refs {
		ref.ordinal = ordinal
	}
}

func (c *liveContents) withdraw(refs []*liveRef) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, ref := range refs {
		if c.refs[ref.key] == ref {
			c.dropLocked(ref)
		}
	}
}

func (c *liveContents) lookup(key string, now time.Time) (liveRef, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ref, ok := c.refs[key]
	if !ok {
		return liveRef{}, rpc.NativeKind(rpc.ErrorExpired)
	}
	if now.Sub(ref.used) > liveIdleLimit {
		c.dropLocked(ref)
		return liveRef{}, rpc.NativeKind(rpc.ErrorExpired)
	}
	ref.used = now
	ref.reads++
	c.order.MoveToBack(ref.element)
	if ref.content.acc != nil {
		ref.content.acc.mu.Lock()
		ref.content.acc.pins++
		ref.content.acc.mu.Unlock()
	}
	return *ref, nil
}

func (c *liveContents) release(ref liveRef) {
	c.mu.Lock()
	ref.element.Value.(*liveRef).reads--
	c.mu.Unlock()
	ref.releaseContent()
}

func (r *liveRef) releaseContent() {
	if r.content.acc != nil {
		r.content.release()
	}
}

func (c *liveContents) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	for _, ref := range c.refs {
		c.dropLocked(ref)
	}
}

func (c *liveContents) forgetThread(threadID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, ref := range c.refs {
		if ref.threadID == threadID {
			c.dropLocked(ref)
		}
	}
}

type activeItem struct {
	id     string
	turnID string
	kind   string
	field  string
	acc    *accumulator
}

type liveProjection struct {
	threadID string
	items    []*activeItem
	closed   bool
}

type accumulator struct {
	mu       sync.Mutex
	memory   []byte
	spill    *os.File
	path     string
	size     int64
	overflow bool
	ended    bool
	pins     int
	threadID string
}

type frozenContent struct {
	acc    *accumulator
	length int64
}

func activeField(kind string) string {
	switch kind {
	case rpc.KindAgent:
		return "text"
	case rpc.KindReasoning:
		return "content"
	case rpc.KindCommand:
		return "aggregatedOutput"
	}
	return ""
}

func (p *liveProjection) begin(it *rpc.Item, turnID string) {
	field := activeField(it.Type)
	if p.closed || field == "" || p.find(it.ID) != nil {
		return
	}
	p.items = append(p.items, &activeItem{id: it.ID, turnID: turnID, kind: it.Type, field: field, acc: &accumulator{threadID: p.threadID}})
}

func (p *liveProjection) find(id string) *activeItem {
	for _, item := range p.items {
		if item.id == id {
			return item
		}
	}
	return nil
}

func (p *liveProjection) end(id string) {
	p.drop(func(item *activeItem) bool { return item.id == id })
}

func (p *liveProjection) endTurn(turnID string) {
	p.drop(func(item *activeItem) bool { return item.turnID == turnID })
}

func (p *liveProjection) drop(match func(*activeItem) bool) {
	p.items = slices.DeleteFunc(p.items, func(item *activeItem) bool {
		if !match(item) {
			return false
		}
		item.acc.finish()
		return true
	})
}

func (p *liveProjection) append(id, delta string) {
	if item := p.find(id); item != nil {
		item.acc.append([]byte(delta))
	}
}

func (p *liveProjection) close() {
	for _, item := range p.items {
		item.acc.finish()
	}
	p.items = nil
	p.closed = true
}

func (a *accumulator) append(data []byte) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.overflow || len(data) == 0 {
		return
	}
	room := min(len(data), max(activeMemoryLimit-len(a.memory), 0))
	if a.size == int64(len(a.memory)) && room > 0 {
		a.memory = append(a.memory, data[:room]...)
		a.size += int64(room)
		data = data[room:]
	}
	if len(data) > 0 && a.spillBytes(data) != nil {
		a.overflow = true
	}
}

func (a *accumulator) spillBytes(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	cost := int64(len(data))
	if !agent.ReserveActiveSpill(a.threadID, cost) {
		return rpc.NativeKind(rpc.ErrorLimitExceeded)
	}
	written, err := a.writeSpill(data)
	a.size += int64(written)
	if err != nil {
		agent.ReleaseActiveSpill(a.threadID, cost-int64(written))
		return err
	}
	return nil
}

func (a *accumulator) writeSpill(data []byte) (int, error) {
	if a.spill == nil {
		file, err := os.CreateTemp("", "dalgona-active-*")
		if err != nil {
			return 0, fmt.Errorf("create active spill: %w", err)
		}
		a.spill = file
		a.path = file.Name()
	}
	n, err := a.spill.WriteAt(data, a.size-int64(len(a.memory)))
	if err != nil {
		return n, fmt.Errorf("write active spill: %w", err)
	}
	return n, nil
}

func (a *accumulator) freeze() (frozenContent, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.overflow {
		return frozenContent{}, rpc.NativeKind(rpc.ErrorLimitExceeded)
	}
	a.pins++
	return frozenContent{acc: a, length: a.size}, nil
}

func (a *accumulator) finish() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ended = true
	a.releaseLocked()
}

func (f frozenContent) release() {
	f.acc.mu.Lock()
	defer f.acc.mu.Unlock()
	f.acc.pins--
	f.acc.releaseLocked()
}

func (a *accumulator) releaseLocked() {
	if !a.ended || a.pins > 0 || a.path == "" {
		return
	}
	spilled := a.size - int64(len(a.memory))
	if a.spill != nil {
		_ = a.spill.Close()
		a.spill = nil
	}
	_ = os.Remove(a.path)
	a.path = ""
	agent.ReleaseActiveSpill(a.threadID, spilled)
}

func (f frozenContent) read(offset, limit int64) ([]byte, error) {
	f.acc.mu.Lock()
	defer f.acc.mu.Unlock()
	end := min(offset+limit, f.length)
	out := make([]byte, 0, max(end-offset, 0))
	memory := int64(len(f.acc.memory))
	if offset < memory {
		out = append(out, f.acc.memory[offset:min(end, memory)]...)
	}
	if end > memory {
		start := max(offset, memory)
		count := len(out)
		out = out[:count+int(end-start)]
		if err := f.acc.readSpill(out[count:], start-memory); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (a *accumulator) readSpill(p []byte, offset int64) error {
	if a.spill != nil {
		_, err := a.spill.ReadAt(p, offset)
		return err
	}
	file, err := os.Open(a.path)
	if err != nil {
		return fmt.Errorf("open live spill: %w", err)
	}
	_, err = file.ReadAt(p, offset)
	return errors.Join(err, file.Close())
}
