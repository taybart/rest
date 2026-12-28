package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/taybart/log"
	lua "github.com/taybart/midnight"
	"github.com/taybart/midnight/pages"
)

// Handlers with `stale = "<duration>"` keep a response (see cache.go) for that
// long after its ttl. A request for one that's stale starts a refresh (the
// handler runs again), and then:
//
//   - A browser that's loading a page gets the old one right away, and the new
//     content in the same response once it's ready, which replaces it.
//   - Anything else (crawlers, js, json responses, ...) can't be updated, so it
//     waits for the refresh.
//
// If the refresh fails, both get the old one.

const (
	// refreshLimit is how long a refresh can take
	refreshLimit = time.Minute
	// refreshRetry is how long to wait after one that failed
	refreshRetry = 10 * time.Second
	// staleWait is how long a request that can't be updated waits for a refresh
	// (less than the server's write timeout)
	staleWait = 10 * time.Second
)

func (e cachedResponse) stale() bool { return !time.Now().Before(e.expires) }

// startRefresh returns a channel that's closed when the refresh of a stale
// response is done, or nil if it can't be refreshed now (one just failed).
// started is whether it's a new one, which the caller has to run.
func (c *responseCache) startRefresh(key string) (done chan struct{}, started bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || (e.refresh == nil && time.Now().Before(e.retry)) {
		return nil, false
	}
	if e.refresh == nil {
		e.refresh, started = make(chan struct{}), true
		c.entries[key] = e
	}
	return e.refresh, started
}

// endRefresh ends a refresh. If it stored a new response, that replaced the
// stale one. If not, the stale one is kept, and can be refreshed again later.
func (c *responseCache) endRefresh(key string, done chan struct{}) (stored bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer close(done)
	e, ok := c.entries[key]
	if !ok || e.refresh != done {
		return ok
	}
	e.refresh = nil
	e.retry = time.Now().Add(refreshRetry)
	c.entries[key] = e
	return false
}

type refreshCtxKey struct{}

// isRefresh is whether req is a refresh's, which doesn't use cached responses.
func isRefresh(req *http.Request) bool {
	return req.Context().Value(refreshCtxKey{}) != nil
}

// cached returns the handler's cached response for a request, if it has one
// (which may have been sent already, see sendStale).
func (s *Server) cached(handler *Handler, key string, w http.ResponseWriter, req *http.Request) (Response, bool) {
	if isRefresh(req) {
		return Response{}, false
	}
	old, ok := handler.cache.get(key)
	if !ok {
		return Response{}, false
	}
	if !old.stale() {
		return old.response(acceptsGzip(req))
	}
	done, started := handler.cache.startRefresh(key)
	if done == nil {
		return old.response(acceptsGzip(req))
	}
	if started {
		// (a copy made here: req is only valid until its handler returns, and the
		// refresh keeps going if the visitor leaves)
		ctx := context.WithValue(context.WithoutCancel(req.Context()), refreshCtxKey{}, true)
		again := req.Clone(ctx)
		again.Body = http.NoBody
		go s.refresh(handler, key, again, done)
	}

	wait, page := staleWait, Response{}
	if w != nil && pages.CanStream(req) {
		if res, ok := old.response(false); ok && isPage(res) {
			// (if it's quick, there's no need to show the old one)
			wait, page = pages.StreamDelay, res
		}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-done:
	case <-req.Context().Done():
	case <-timer.C:
		if page.Body != nil {
			s.sendStale(handler, key, page, w, req, done)
			return Response{sent: true}, true
		}
	}
	if fresh, ok := handler.cache.get(key); ok {
		old = fresh
	}
	return old.response(acceptsGzip(req))
}

// isPage is whether a response is a whole html page.
func isPage(res Response) bool {
	k, _ := headerKey(res.Headers, "Content-Type")
	return strings.HasPrefix(res.Headers[k], "text/html") && bytes.Contains(res.Body, []byte("</body>"))
}

// sendStale sends a stale page, waits for its refresh, and sends what replaces
// the page's content if that changed.
func (s *Server) sendStale(handler *Handler, key string, old Response, w http.ResponseWriter, req *http.Request, done <-chan struct{}) {
	if k, ok := headerKey(old.Headers, "Cache-Control"); ok {
		delete(old.Headers, k)
	}
	old.Headers["Cache-Control"] = "no-cache"
	parts := pages.NewParts(w)
	parts.Start(pages.Response{Status: old.Status, Headers: old.Headers, Body: old.Body})
	select {
	case <-done:
	case <-req.Context().Done():
		return
	}
	if e, ok := handler.cache.get(key); ok && !e.stale() {
		if fresh, ok := e.response(false); ok && !bytes.Equal(fresh.Body, old.Body) {
			parts.Send(replacePage(fresh.Body))
		}
	}
	parts.End()
}

// replacePage is html that replaces the content of the page it's added to with
// another page's: its title, scoped styles, and body. It's morphed, so scroll,
// focus, and text selections are kept. (Scripts in the new body don't run.)
func replacePage(page []byte) []byte {
	// (json has no < in it, so nothing in the page can end the script)
	html, _ := json.Marshal(string(page))
	return fmt.Appendf(nil, `<script>%s</script><script>((html) => {
  const script = document.currentScript
  script.previousElementSibling.remove()
  script.remove()
  const page = new DOMParser().parseFromString(html, 'text/html')
  document.title = page.title
  const css = 'style[data-midnight-css]', from = document.querySelector(css), to = page.querySelector(css)
  if (from && to) from.textContent = to.textContent
  else if (to) document.head.append(document.importNode(to, true))
  Idiomorph.morph(document.body, page.body)
})(%s)</script>`, lua.MarkupMorphJS(), html)
}

// refresh runs a handler (and its middleware) again to replace a stale
// response. If it fails (an error, or a response that can't be cached, ex. a
// 500), the stale one is kept.
func (s *Server) refresh(handler *Handler, key string, req *http.Request, done chan struct{}) {
	ctx, cancel := context.WithTimeout(req.Context(), refreshLimit)
	defer cancel()
	res, err := func() (res Response, err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("panic: %v", r)
			}
		}()
		res, _, err = s.RunLuaPipeline(handler, req.WithContext(ctx), nil)
		return res, err
	}()
	stored := handler.cache.endRefresh(key, done)
	if err != nil {
		log.Errorf("%s%s %s: refresh failed, kept the old response: %v\n", s.logPrefix(), handler.Method, req.URL.Path, err)
	} else if !stored {
		log.Warnf("%s%s %s: refresh can't be cached (status %d), kept the old response\n", s.logPrefix(), handler.Method, req.URL.Path, res.Status)
	}
}
