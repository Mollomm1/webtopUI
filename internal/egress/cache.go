package egress

import (
	"container/list"
	"context"
	"sync"
	"time"
)

// catCache remembers the categories of domains (an empty list too) for a
// while, so the proxy and the DNS server do not query the database for
// every request. Bounded (LRU) and expiring (TTL).
type catCache struct {
	mu    sync.Mutex
	items map[string]*list.Element
	lru   *list.List
	max   int
	ttl   time.Duration
	now   func() time.Time
	gen   uint64 // bumped by purge, so lookups that started before it do not refill old data
}

type catEntry struct {
	domain string
	cats   []string
	exp    time.Time
}

func newCatCache(max int, ttl time.Duration) *catCache {
	return &catCache{items: map[string]*list.Element{}, lru: list.New(), max: max, ttl: ttl, now: time.Now}
}

func (c *catCache) purge() {
	c.mu.Lock()
	c.items = map[string]*list.Element{}
	c.lru.Init()
	c.gen++
	c.mu.Unlock()
}

func (c *catCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lru.Len()
}

// lookup wraps a database lookup with the cache.
func (c *catCache) lookup(fetch CategoryLookup) CategoryLookup {
	return func(ctx context.Context, domains []string) (map[string][]string, error) {
		out := make(map[string][]string, len(domains))
		var miss []string
		now := c.now()
		c.mu.Lock()
		gen := c.gen
		for _, d := range domains {
			if e, ok := c.items[d]; ok {
				ce := e.Value.(*catEntry)
				if now.Before(ce.exp) {
					c.lru.MoveToFront(e)
					if len(ce.cats) > 0 {
						out[d] = ce.cats
					}
					continue
				}
				c.lru.Remove(e)
				delete(c.items, d)
			}
			miss = append(miss, d)
		}
		c.mu.Unlock()
		if len(miss) == 0 {
			return out, nil
		}
		got, err := fetch(ctx, miss)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, d := range miss {
			cats := got[d]
			if len(cats) > 0 {
				out[d] = cats
			}
			if gen != c.gen {
				continue
			}
			if e, ok := c.items[d]; ok {
				c.lru.Remove(e)
			}
			c.items[d] = c.lru.PushFront(&catEntry{domain: d, cats: cats, exp: now.Add(c.ttl)})
		}
		for c.lru.Len() > c.max {
			old := c.lru.Back()
			c.lru.Remove(old)
			delete(c.items, old.Value.(*catEntry).domain)
		}
		return out, nil
	}
}
