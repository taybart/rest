package server

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/taybart/log"
)

// Handlers with `cache = "<ttl>"` (fn or page handlers for GET) keep their
// responses for that long, keyed by path, query, and the `vary` headers. It's
// the handler's promise that its response only depends on those: rest can't
// tell (a script can read cookies, kv, the time, ...). So only plain 200s are
// kept: not ones that set cookies, and not interactive pages (whose html has
// the id of the visitor's own lua state).
//
// With `stale = "<duration>"`, a response is kept for that long after its ttl
// too, to show while a new one is made (see stale.go).

// A handler keeps at most cacheEntries responses, and cacheBytes of them
// (the oldest are dropped first). Bodies worth compressing are kept gzipped:
// served as is to clients that accept gzip (most), and decompressed for the
// rest.
const (
	cacheEntries = 1000
	cacheBytes   = 64 << 20
)

type responseCache struct {
	mu      sync.Mutex
	ttl     time.Duration
	stale   time.Duration // how long after ttl responses are still served
	entries map[string]cachedResponse
	bytes   int // of the entries' bodies
	// warned about an interactive page (once)
	warned sync.Once
}

type cachedResponse struct {
	res     Response
	gzipped bool // res.Body is gzipped
	expires time.Time
	// ownCacheControl is whether the script set Cache-Control (not store)
	ownCacheControl bool
	// once expired: closed when the refresh that's running is done (nil if none
	// is), and when the next one can start (after one that failed)
	refresh chan struct{}
	retry   time.Time
}

func newResponseCache(ttl, stale time.Duration) *responseCache {
	return &responseCache{ttl: ttl, stale: stale, entries: map[string]cachedResponse{}}
}

// gone is whether a response is too old to serve, even as a stale one.
func (c *responseCache) gone(e cachedResponse, now time.Time) bool {
	return !now.Before(e.expires.Add(c.stale))
}

// responseCacheKey is the path, query (sorted), and the handler's vary
// headers.
func responseCacheKey(h *Handler, req *http.Request) string {
	var b strings.Builder
	b.WriteString(req.URL.Path)
	b.WriteByte('?')
	b.WriteString(req.URL.Query().Encode())
	for _, name := range h.Vary {
		b.WriteString("\n" + strings.ToLower(name) + ": " + strings.Join(req.Header.Values(name), ", "))
	}
	return b.String()
}

// onlyQuery is req with only these query params. The script gets it too, so what
// isn't in the cache key can't end up in a response others get.
func onlyQuery(req *http.Request, names []string) *http.Request {
	if req.URL.RawQuery == "" {
		return req
	}
	all, kept := req.URL.Query(), url.Values{}
	for _, name := range names {
		if vals, ok := all[name]; ok {
			kept[name] = vals
		}
	}
	u := *req.URL
	u.RawQuery = kept.Encode()
	req = req.WithContext(req.Context()) // (a copy)
	req.URL = &u
	return req
}

// get returns the cached response for a key, which can be a stale one (see
// stale.go).
func (c *responseCache) get(key string) (cachedResponse, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if ok && c.gone(e, time.Now()) {
		c.remove(key)
		return cachedResponse{}, false
	}
	return e, ok
}

// response is what's sent for a cached response: gzipped (with
// Content-Encoding) if it's stored that way and the client accepts it.
func (e cachedResponse) response(acceptGzip bool) (Response, bool) {
	res := e.res
	res.Headers = maps.Clone(e.res.Headers)
	if e.stale() && !e.ownCacheControl {
		// (with the usual max-age, browsers would keep the old one even longer)
		k, _ := headerKey(res.Headers, "Cache-Control")
		res.Headers[k] = "no-cache"
	}
	if e.gzipped {
		if acceptGzip {
			res.Headers["Content-Encoding"] = "gzip"
		} else {
			body, err := gunzip(res.Body)
			if err != nil {
				return Response{}, false
			}
			res.Body = body
		}
	}
	return res, true
}

func (c *responseCache) remove(key string) {
	c.bytes -= len(c.entries[key].res.Body)
	delete(c.entries, key)
}

// store keeps a handler's response if it can be (and adds Cache-Control to
// it, so a CDN / proxy in front of rest can cache it too). If it's stored gzipped
// and the client accepts it, res is too, so it's only compressed once.
func (c *responseCache) store(h *Handler, key string, res *Response, interactive, acceptGzip bool) {
	if interactive {
		c.warned.Do(func() {
			log.Warnf("%s %s: not cached, it's an interactive page (its html is for one visitor)\n", h.Method, h.Path)
		})
		return
	}
	if res.Status != http.StatusOK || len(res.Cookies) > 0 {
		return
	}
	_, ownCacheControl := headerKey(res.Headers, "Cache-Control")
	if !ownCacheControl {
		if res.Headers == nil {
			res.Headers = map[string]string{}
		}
		cc := h.CacheControl
		if cc == "" {
			cc = fmt.Sprintf("public, max-age=%d", int(c.ttl.Seconds()))
		}
		res.Headers["Cache-Control"] = cc
	}

	stored := cachedResponse{res: *res, ownCacheControl: ownCacheControl}
	stored.res.Headers = maps.Clone(res.Headers)
	stored.res.sent = false // (to this visitor, not to the next ones)
	if worthGzipping(res) {
		if gz, err := gzipBytes(res.Body); err == nil {
			stored.res.Body, stored.gzipped = gz, true
			if acceptGzip {
				res.Body = gz
				res.Headers["Content-Encoding"] = "gzip"
			}
		}
	}
	size := len(stored.res.Body)
	if size > cacheBytes/4 {
		return // (one response shouldn't push out most of the others)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[key]; ok {
		c.remove(key)
	}
	if len(c.entries) >= cacheEntries || c.bytes+size > cacheBytes {
		now := time.Now()
		for k, e := range c.entries {
			if c.gone(e, now) {
				c.remove(k)
			}
		}
		for len(c.entries) > 0 && (len(c.entries) >= cacheEntries || c.bytes+size > cacheBytes) {
			var oldest string
			for k, e := range c.entries {
				if oldest == "" || e.expires.Before(c.entries[oldest].expires) {
					oldest = k
				}
			}
			c.remove(oldest)
		}
	}
	stored.expires = time.Now().Add(c.ttl)
	c.entries[key] = stored
	c.bytes += size
}

// worthGzipping is whether a response would be gzipped by gzipHandler.
func worthGzipping(res *Response) bool {
	if len(res.Body) < gzipMinSize {
		return false
	}
	if _, ok := headerKey(res.Headers, "Content-Encoding"); ok {
		return false
	}
	contentType := http.DetectContentType(res.Body)
	if k, ok := headerKey(res.Headers, "Content-Type"); ok {
		contentType = res.Headers[k]
	}
	return isCompressible(contentType)
}

func gzipBytes(b []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(b); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func gunzip(b []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(zr)
}

func headerKey(headers map[string]string, key string) (string, bool) {
	for k := range headers {
		if strings.EqualFold(k, key) {
			return k, true
		}
	}
	return "", false
}
