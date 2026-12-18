package arr

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// maxCacheEntries bounds the cache; the oldest entry goes first.
const maxCacheEntries = 256

// cache keeps the raw body of successful GETs (design §4). Callers unmarshal
// afresh, so no two share a decoded value.
type cache struct {
	mu      sync.Mutex
	gen     uint64 // bumped by every write through the client
	seq     uint64
	entries map[string]*cacheEntry
	flights map[string]*flight
}

type cacheEntry struct {
	body    []byte
	expires time.Time
	seq     uint64
}

// flight is one upstream request that concurrent callers of a key share.
type flight struct {
	done chan struct{}
	body []byte
	err  error
}

func newCache() *cache {
	return &cache{entries: map[string]*cacheEntry{}, flights: map[string]*flight{}}
}

// Invalidate empties the cache and abandons running flights: a GET that
// started before a write cannot store its body afterwards, and a caller
// after the write does not join it.
func (c *Client) Invalidate() {
	if c.cache == nil {
		return
	}
	k := c.cache
	k.mu.Lock()
	k.gen++
	k.entries = map[string]*cacheEntry{}
	k.flights = map[string]*flight{}
	k.mu.Unlock()
}

// GetCached is GET path with the body kept for ttl (design §4). A ttl of 0,
// or Config.NoCache, makes it a plain get.
func (c *Client) GetCached(ctx context.Context, ttl time.Duration, path string, q url.Values, out any) error {
	return c.GetCachedAs(ctx, ttl, RequestTimeout, path+"?"+q.Encode(), path, q, out)
}

// GetCachedAs is GetCached with the request's timeout and the cache key given.
func (c *Client) GetCachedAs(ctx context.Context, ttl, timeout time.Duration, key, path string, q url.Values, out any) error {
	k := c.cache
	if k == nil || ttl <= 0 {
		return c.Do(ctx, http.MethodGet, path, q, nil, out, timeout)
	}
	now := c.now()
	k.mu.Lock()
	if e, ok := k.entries[key]; ok {
		if now.Before(e.expires) {
			body := e.body
			k.mu.Unlock()
			return c.decodeBody(body, path, out)
		}
		delete(k.entries, key)
	}
	f, shared := k.flights[key]
	if !shared {
		f = &flight{done: make(chan struct{})}
		k.flights[key] = f
		gen := k.gen
		// The request does not end with the first caller's context: the
		// others wait on it too. It has its own timeout.
		go func(ctx context.Context) {
			body, err := c.fetch(ctx, http.MethodGet, path, q, nil, timeout)
			k.mu.Lock()
			if k.flights[key] == f {
				delete(k.flights, key)
			}
			if err == nil && k.gen == gen {
				k.store(key, body, c.now().Add(ttl))
			}
			f.body, f.err = body, err
			k.mu.Unlock()
			close(f.done)
		}(context.WithoutCancel(ctx))
	}
	k.mu.Unlock()
	select {
	case <-f.done:
	case <-ctx.Done():
		return &Error{Kind: KindUnreachable, Detail: "GET " + path + ": " + ctx.Err().Error(), Timeout: isTimeout(ctx.Err())}
	}
	if f.err != nil {
		return f.err
	}
	return c.decodeBody(f.body, path, out)
}

// store keeps a body, dropping the oldest entries past the bound. k.mu is held.
func (k *cache) store(key string, body []byte, expires time.Time) {
	for len(k.entries) >= maxCacheEntries {
		oldest, first := "", true
		var min uint64
		for name, e := range k.entries {
			if first || e.seq < min {
				oldest, min, first = name, e.seq, false
			}
		}
		delete(k.entries, oldest)
	}
	k.seq++
	k.entries[key] = &cacheEntry{body: body, expires: expires, seq: k.seq}
}

func (c *Client) decodeBody(b []byte, path string, out any) error {
	if out == nil || len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		return &Error{App: c.app, Kind: KindBadResponse, Detail: "GET " + path + ": decode: " + err.Error()}
	}
	return nil
}
