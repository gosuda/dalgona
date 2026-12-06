package document

import (
	"container/list"
	"encoding/binary"
	"hash/maphash"
)

const shapingVersion = "gio-uax14-1"

type GeometryKey struct {
	Block      Key
	Row        int
	Revision   Revision
	Width      int
	Scale      float32
	TextScale  float32
	Fonts      string
	Shaping    string
	Inline     string
	Roles      uint32
	Projection uint64
}

func NewGeometryKey(d *Document, block, row int) GeometryKey {
	b := d.blocks[block]
	key := GeometryKey{Block: b.Key, Row: row, Projection: b.Fingerprint, Shaping: shapingVersion}
	if b.Key.Provisional {
		key.Revision = d.revision
	}
	return key
}

func projectionFingerprint(p Projection) uint64 {
	var h maphash.Hash
	h.SetSeed(hashSeed)
	_, _ = h.WriteString(p.Text)
	word := make([]byte, 0, 7*binary.MaxVarintLen64)
	word = binary.AppendVarint(word, int64(len(p.Text)))
	word = binary.AppendVarint(word, int64(len(p.Runs)))
	_, _ = h.Write(word)
	for _, r := range p.Runs {
		word = word[:0]
		for _, v := range [...]int{r.Text.Start, r.Text.End, r.Source.Start, r.Source.End, int(r.Kind), int(r.Style), r.Link} {
			word = binary.AppendVarint(word, int64(v))
		}
		_, _ = h.Write(word)
	}
	return h.Sum64()
}

type Cache[V any] struct {
	budget int
	used   int
	items  map[GeometryKey]*list.Element
	order  *list.List
}

type cached[V any] struct {
	key   GeometryKey
	value V
	size  int
}

func NewCache[V any](budget int) *Cache[V] {
	return &Cache[V]{budget: budget, items: map[GeometryKey]*list.Element{}, order: list.New()}
}

func (c *Cache[V]) Get(key GeometryKey) (V, bool) {
	element, ok := c.items[key]
	if !ok {
		var zero V
		return zero, false
	}
	c.order.MoveToFront(element)
	return element.Value.(*cached[V]).value, true
}

func (c *Cache[V]) Put(key GeometryKey, value V, size int) bool {
	if size > c.budget {
		return false
	}
	if element, ok := c.items[key]; ok {
		c.used -= element.Value.(*cached[V]).size
		c.order.Remove(element)
		delete(c.items, key)
	}
	for c.used+size > c.budget {
		oldest := c.order.Back()
		item := oldest.Value.(*cached[V])
		c.used -= item.size
		c.order.Remove(oldest)
		delete(c.items, item.key)
	}
	c.items[key] = c.order.PushFront(&cached[V]{key: key, value: value, size: size})
	c.used += size
	return true
}

func (c *Cache[V]) Used() int {
	return c.used
}

func (c *Cache[V]) Len() int {
	return len(c.items)
}
