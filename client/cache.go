package client

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	lua "github.com/taybart/midnight"
	"github.com/taybart/midnight/luaconv"
)

// DefaultCacheEntries is how many responses a Cache keeps (the ones closest
// to expiring are dropped first).
const DefaultCacheEntries = 1000

// Cache keeps the responses of requests with `cache = "<ttl>"` (when run with
// Client.Run, ex. by rest.request). Entries are keyed by everything that's
// sent (method, url, headers, cookies, and body), only successful (2xx)
// responses are kept, and concurrent requests for the same missing entry
// share one request. It's safe for concurrent use.
//
// Requests without a ttl can use it only to share one (see restlua.JoinRequests).
type Cache struct {
	mu       sync.Mutex
	max      int
	entries  map[string]*cacheEntry
	inflight map[string]*flight
}

type cacheEntry struct {
	status  int
	proto   string
	header  http.Header
	body    []byte
	expires time.Time

	// the body decoded from json, once, as read-only tables shared by every
	// state that uses the response (see sharedJSON)
	jsonOnce sync.Once
	json     lua.LValue
	jsonErr  error
}

// sharedJSON decodes the body (once): tables are frozen, so states in other
// goroutines can share them (and pages don't each keep their own copy).
func (e *cacheEntry) sharedJSON() (lua.LValue, error) {
	e.jsonOnce.Do(func() {
		var v any
		if e.jsonErr = json.Unmarshal(e.body, &v); e.jsonErr != nil {
			return
		}
		l := lua.NewState(lua.Options{SkipOpenLibs: true})
		e.json = luaconv.FromGo(l, v)
		l.Close() // (the tables don't belong to the state)
		if t, ok := e.json.(*lua.LTable); ok {
			t.FreezeAll()
		}
	})
	return e.json, e.jsonErr
}

type flight struct {
	done  chan struct{}
	entry *cacheEntry // nil if the request failed or wasn't cacheable
	res   *http.Response
	body  []byte
	err   error
	// how many gets are waiting for it, cancel stops it when none are
	waiting int
	cancel  context.CancelFunc
}

// NewCache makes a cache that keeps up to max responses (DefaultCacheEntries
// if max <= 0).
func NewCache(max int) *Cache {
	if max <= 0 {
		max = DefaultCacheEntries
	}
	return &Cache{max: max, entries: map[string]*cacheEntry{}, inflight: map[string]*flight{}}
}

// cacheKey is everything about a request that can change its response.
func cacheKey(req *http.Request, body string, jar http.CookieJar) string {
	var b strings.Builder
	b.WriteString(req.Method)
	b.WriteByte(' ')
	b.WriteString(req.URL.String())
	keys := make([]string, 0, len(req.Header))
	for k := range req.Header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range req.Header[k] {
			b.WriteString("\n" + k + ": " + v)
		}
	}
	if jar != nil {
		for _, c := range jar.Cookies(req.URL) {
			b.WriteString("\ncookie " + c.Name + "=" + c.Value)
		}
	}
	b.WriteString("\n\n")
	b.WriteString(body)
	return b.String()
}

// response makes a response from an entry, for one request.
func (e *cacheEntry) response(req *http.Request) *http.Response {
	return &http.Response{
		Status:        http.StatusText(e.status),
		StatusCode:    e.status,
		Proto:         e.proto,
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        e.header.Clone(),
		Body:          io.NopCloser(bytes.NewReader(e.body)),
		ContentLength: int64(len(e.body)),
		Request:       req,
	}
}

// get returns the response for key, from the cache or from send (which is
// only called once for concurrent gets of the same key).
// The entry is nil if the response isn't cached. Without a ttl, it never is:
// the request is only shared by what's waiting for it at the same time.
//
// Each get only waits until its own ctx is done. The shared request keeps
// going while anything waits for it, so one caller giving up doesn't fail the
// others.
func (c *Cache) get(ctx context.Context, key string, ttl time.Duration, req *http.Request, send func(context.Context) (*http.Response, []byte, error)) (*http.Response, []byte, *cacheEntry, error) {
	if ttl <= 0 {
		// (not with ones that have a ttl, those need the response to be kept)
		key = "join " + key
	}
	c.mu.Lock()
	if e, ok := c.entries[key]; ok {
		if time.Now().Before(e.expires) {
			c.mu.Unlock()
			return e.response(req), e.body, e, nil
		}
		delete(c.entries, key)
	}
	f, ok := c.inflight[key]
	if !ok {
		flightCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		f = &flight{done: make(chan struct{}), cancel: cancel}
		c.inflight[key] = f
		go c.fly(flightCtx, f, key, ttl, send)
	}
	f.waiting++
	c.mu.Unlock()

	select {
	case <-f.done:
	case <-ctx.Done():
		c.mu.Lock()
		if f.waiting--; f.waiting == 0 {
			// nobody wants it anymore, the next get starts over
			f.cancel()
			c.land(key, f)
		}
		c.mu.Unlock()
		return nil, nil, nil, ctx.Err()
	}
	if f.entry != nil {
		return f.entry.response(req), f.entry.body, f.entry, nil
	}
	if f.err != nil {
		return nil, nil, nil, f.err
	}
	// not cacheable (ex. a 500): shared by what waited for it, as is
	return (&cacheEntry{status: f.res.StatusCode, proto: f.res.Proto, header: f.res.Header, body: f.body}).response(req), f.body, nil, nil
}

// fly sends a flight's request, and caches its response
func (c *Cache) fly(ctx context.Context, f *flight, key string, ttl time.Duration, send func(context.Context) (*http.Response, []byte, error)) {
	defer f.cancel()
	f.res, f.body, f.err = send(ctx)
	c.mu.Lock()
	c.land(key, f)
	if ttl > 0 && f.err == nil && f.res.StatusCode >= 200 && f.res.StatusCode < 300 {
		f.entry = &cacheEntry{
			status:  f.res.StatusCode,
			proto:   f.res.Proto,
			header:  f.res.Header.Clone(),
			body:    f.body,
			expires: time.Now().Add(ttl),
		}
		c.store(key, f.entry)
	}
	c.mu.Unlock()
	close(f.done)
}

// land removes a flight (the cache is locked), unless another one already
// took its place
func (c *Cache) land(key string, f *flight) {
	if c.inflight[key] == f {
		delete(c.inflight, key)
	}
}

// store adds an entry (the cache is locked), making room if needed: expired
// entries first, then the ones closest to expiring.
func (c *Cache) store(key string, e *cacheEntry) {
	if len(c.entries) >= c.max {
		now := time.Now()
		for k, old := range c.entries {
			if !now.Before(old.expires) {
				delete(c.entries, k)
			}
		}
		for len(c.entries) >= c.max {
			var soonest string
			for k, old := range c.entries {
				if soonest == "" || old.expires.Before(c.entries[soonest].expires) {
					soonest = k
				}
			}
			delete(c.entries, soonest)
		}
	}
	c.entries[key] = e
}

// Len is the number of cached responses (including expired ones not yet
// dropped).
func (c *Cache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}
