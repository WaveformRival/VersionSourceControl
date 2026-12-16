package trees

import (
	"container/list"
	"sync"

	"avcs/pkg/core/hash"
)

type cacheKey struct {
	repo int64
	h    hash.Hash
}

type cacheItem struct {
	key     cacheKey
	entries []Entry
	size    int64
}

// lru is a least-recently-used cache of decoded trees bounded by an estimate
// of their memory. A tree larger than the whole limit is not cached.
type lru struct {
	mu   sync.Mutex
	max  int64
	used int64
	ll   *list.List
	m    map[cacheKey]*list.Element
}

func newLRU(limit int64) *lru {
	return &lru{max: limit, ll: list.New(), m: map[cacheKey]*list.Element{}}
}

// estimate is the memory of a decoded tree: the entries, their strings and a
// fixed overhead.
func estimate(entries []Entry) int64 {
	n := int64(96)
	for _, e := range entries {
		n += 64 + int64(len(e.Name)+len(e.Hash)+len(e.Type))
	}
	return n
}

func (c *lru) get(k cacheKey) ([]Entry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.m[k]
	if !ok {
		return nil, false
	}
	c.ll.MoveToFront(el)
	item, _ := el.Value.(*cacheItem)
	return item.entries, true
}

func (c *lru) add(k cacheKey, entries []Entry) {
	size := estimate(entries)
	if size > c.max {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.m[k]; ok {
		c.ll.MoveToFront(el)
		return
	}
	c.m[k] = c.ll.PushFront(&cacheItem{key: k, entries: entries, size: size})
	c.used += size
	for c.used > c.max {
		el := c.ll.Back()
		item, _ := el.Value.(*cacheItem)
		c.ll.Remove(el)
		delete(c.m, item.key)
		c.used -= item.size
	}
}

func (c *lru) size() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.used
}
