package diagram

import (
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"strconv"
	"sync"
)

type cacheEntry struct {
	key [32]byte
	val Result
}

type Cache struct {
	mu    sync.Mutex
	limit int
	items map[[32]byte]*list.Element
	lru   *list.List
}

func NewCache(limit int) *Cache {
	if limit <= 0 {
		limit = DefaultCacheEntries
	}
	return &Cache{
		limit: limit,
		items: make(map[[32]byte]*list.Element, limit),
		lru:   list.New(),
	}
}

func CacheKey(req Request) [32]byte {
	req = req.normalized()
	h := sha256.New()
	writeHashString(h, string(req.Kind))
	writeHashString(h, req.Source)
	writeHashInt(h, req.MaxCols)
	writeHashInt(h, req.MaxRows)
	writeHashBool(h, req.Dark)
	writeHashString(h, req.Palette)
	writeHashString(h, string(req.Proto))
	writeHashBool(h, req.WantImage)
	var sum [32]byte
	h.Sum(sum[:0])
	return sum
}

func writeHashString(h interface{ Write([]byte) (int, error) }, s string) {
	var lenBuf [8]byte
	binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(s)))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write([]byte(s))
}

func writeHashInt(h interface{ Write([]byte) (int, error) }, v int) {
	var buf [32]byte
	encoded := strconv.AppendInt(buf[:0], int64(v), 10)
	writeHashString(h, string(encoded))
}

func writeHashBool(h interface{ Write([]byte) (int, error) }, v bool) {
	if v {
		_, _ = h.Write([]byte{1})
		return
	}
	_, _ = h.Write([]byte{0})
}

func (c *Cache) Get(key [32]byte) (Result, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.items[key]
	if !ok {
		return Result{}, false
	}
	c.lru.MoveToFront(elem)
	return cloneResult(elem.Value.(*cacheEntry).val), true
}

func (c *Cache) Put(key [32]byte, val Result) {
	c.mu.Lock()
	defer c.mu.Unlock()
	stored := cloneResult(val)
	if elem, ok := c.items[key]; ok {
		elem.Value.(*cacheEntry).val = stored
		c.lru.MoveToFront(elem)
		return
	}
	c.items[key] = c.lru.PushFront(&cacheEntry{key: key, val: stored})
	for c.lru.Len() > c.limit {
		back := c.lru.Back()
		if back == nil {
			break
		}
		delete(c.items, back.Value.(*cacheEntry).key)
		c.lru.Remove(back)
	}
}

func (c *Cache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

func cloneResult(r Result) Result {
	r.ImageLines = slices.Clone(r.ImageLines)
	return r
}
