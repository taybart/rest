package server

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	restlua "github.com/taybart/rest/lua"
)

// staleServer serves handlers whose scripts call rest.request, which waits for a
// value from the returned channel ("fail" is an error).
func staleServer(t *testing.T, handlers ...*Handler) (*Server, chan string) {
	t.Helper()
	upstream := make(chan string, 1)
	s := New(Config{
		Addr: "localhost:0", Quiet: true, Handlers: handlers,
		Middlewares: []*Middleware{{Name: "mw", Fn: `
			kv.set('mw', (kv.get('mw') or 0) + 1)
			rest.ctx.from = 'mw'`}},
		Requester: func(ctx context.Context, _ any, _ map[string]any) (*restlua.RequestResult, error) {
			select {
			case v := <-upstream:
				if v == "fail" {
					return nil, context.DeadlineExceeded
				}
				return &restlua.RequestResult{Returns: []any{v}}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	})
	return s, upstream
}

func staleGet(t *testing.T, s *Server, path string) (string, http.Header) {
	t.Helper()
	// (like net/http, the request's context is done once it's served)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := httptest.NewRecorder()
	s.Router.ServeHTTP(w, httptest.NewRequest("GET", path, nil).WithContext(ctx))
	return w.Body.String(), w.Result().Header
}

// age makes a handler's cached responses older.
func age(h *Handler, by time.Duration) {
	h.cache.mu.Lock()
	defer h.cache.mu.Unlock()
	for k, e := range h.cache.entries {
		e.expires, e.retry = e.expires.Add(-by), e.retry.Add(-by)
		h.cache.entries[k] = e
	}
}

// waitRefresh waits until no refresh of the handler is running.
func waitRefresh(t *testing.T, h *Handler) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		running := false
		h.cache.mu.Lock()
		for _, e := range h.cache.entries {
			running = running || e.refresh != nil
		}
		h.cache.mu.Unlock()
		if !running {
			return
		}
	}
	t.Fatal("the refresh didn't finish")
}

func staleHandler(path string) *Handler {
	return &Handler{
		Method: "GET", Path: path, CacheTTL: time.Minute, StaleTTL: time.Hour,
		Fn: `return { status = 200, body = assert(rest.request('x')) .. ' ' .. (rest.req:path_value('id') or '') .. (rest.ctx.from or '') }`,
	}
}

// Requests that can't be updated (not a browser's page load) wait for the
// refresh, and get the old response if it fails.
func TestStale(t *testing.T) {
	h := staleHandler("/p/{id}")
	s, upstream := staleServer(t, h)
	want := func(body, cacheControl string) {
		t.Helper()
		got, header := staleGet(t, s, "/p/7")
		if got != body || header.Get("Cache-Control") != cacheControl {
			t.Fatalf("got %q (%s), want %q (%s)", got, header.Get("Cache-Control"), body, cacheControl)
		}
	}
	upstream <- "one"
	want("one 7", "public, max-age=60")
	want("one 7", "public, max-age=60")

	// expired: one refresh for all of them
	age(h, 2*time.Minute)
	got := make(chan string)
	for range 5 {
		go func() {
			w := httptest.NewRecorder()
			s.Router.ServeHTTP(w, httptest.NewRequest("GET", "/p/7", nil))
			got <- w.Body.String()
		}()
	}
	upstream <- "two"
	for range 5 {
		if b := <-got; b != "two 7" {
			t.Errorf("got %q", b)
		}
	}
	want("two 7", "public, max-age=60")

	// a failed refresh keeps the old one, and isn't tried again right away
	age(h, 2*time.Minute)
	upstream <- "fail"
	want("two 7", "no-cache")
	upstream <- "three"
	want("two 7", "no-cache")
	if len(upstream) != 1 {
		t.Fatal("refreshed again right after a failure")
	}
	age(h, refreshRetry)
	want("three 7", "public, max-age=60")

	// too old to keep: rendered again
	age(h, 2*time.Hour)
	upstream <- "four"
	want("four 7", "public, max-age=60")
}

// loadPage requests a page like a browser does.
func loadPage(t *testing.T, url string) (*http.Response, *bufio.Reader) {
	t.Helper()
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return res, bufio.NewReader(res.Body)
}

func readUntil(t *testing.T, r *bufio.Reader, want string) string {
	t.Helper()
	var b strings.Builder
	for !strings.Contains(b.String(), want) {
		c, err := r.ReadByte()
		if err != nil {
			t.Fatalf("no %q (%v) in\n%s", want, err, b.String())
		}
		b.WriteByte(c)
	}
	return b.String()
}

func readRest(r io.Reader) string {
	b, _ := io.ReadAll(r)
	return string(b)
}

func pageHandler(body string) *Handler {
	return &Handler{
		Method: "GET", Path: "/", CacheTTL: time.Minute, StaleTTL: time.Hour, Lang: "midnight",
		Page: `local { Loading, Errored } = require('midnight.markup')
local Data = () -> <b>{assert(rest.request('x'))}</b>
return <html><head><title>t</title></head><body>` + body + `</body></html>`,
	}
}

// A browser gets the stale page right away, and then what replaces it.
func TestStalePage(t *testing.T) {
	h := pageHandler(`<Data/>`)
	s, upstream := staleServer(t, h)
	s.Config.Quiet = false
	ts := httptest.NewServer(s.Router) // (through gzip, and the log)
	defer ts.Close()
	upstream <- "one"
	loadPage(t, ts.URL)

	age(h, 2*time.Minute)
	res, r := loadPage(t, ts.URL)
	if old := readUntil(t, r, "<b>one</b>"); strings.Contains(old, "</body>") || res.Header.Get("Cache-Control") != "no-cache" || !res.Uncompressed {
		t.Fatalf("old: %v\n%s", res.Header, old)
	}
	upstream <- "two"
	if got := readRest(r); !strings.Contains(got, "Idiomorph.morph(document.body") || !strings.Contains(got, `\u003cb\u003etwo`) || !strings.HasSuffix(got, "</body></html>") {
		t.Fatalf("got\n%.300s", got)
	}
	if _, r := loadPage(t, ts.URL); !strings.Contains(readRest(r), "<b>two</b>") {
		t.Error("the new page wasn't cached")
	}

	// nothing changed, or it failed: nothing more to send
	for _, v := range []string{"two", "fail"} {
		age(h, 2*time.Minute)
		_, r = loadPage(t, ts.URL)
		readUntil(t, r, "<b>two</b>")
		upstream <- v
		if got := readRest(r); got != "</body></html>" {
			t.Errorf("%s: got\n%.300s", v, got)
		}
	}

	// quick: only the new one
	age(h, 2*time.Minute)
	upstream <- "three"
	if _, r := loadPage(t, ts.URL); !strings.Contains(readUntil(t, r, "</html>"), "<body><b>three</b></body>") {
		t.Error("a quick refresh still sent the old page")
	}
}

// Pages with <Loading> are sent in parts, and what's cached is the whole page.
func TestStreamPage(t *testing.T) {
	h := pageHandler(`<h1>hi</h1><Errored fallback="sorry"><Loading fallback="hold on"><Data/></Loading></Errored>`)
	s, upstream := staleServer(t, h)
	ts := httptest.NewUnstartedServer(s.Router)
	ts.Config.WriteTimeout = 200 * time.Millisecond // (for each part, not the page)
	ts.Start()
	defer ts.Close()

	_, r := loadPage(t, ts.URL)
	readUntil(t, r, "hold on")
	time.Sleep(300 * time.Millisecond)
	upstream <- "one"
	if got := readRest(r); !strings.Contains(got, "<b>one</b>") || !strings.HasSuffix(got, "</body></html>") {
		t.Fatalf("got\n%s", got)
	}
	res, r := loadPage(t, ts.URL)
	if got := readRest(r); !strings.Contains(got, "<body><h1>hi</h1><b>one</b></body>") || res.Header.Get("Cache-Control") != "public, max-age=60" {
		t.Fatalf("cached: %v\n%s", res.Header, got)
	}

	// an <Errored> fallback isn't cached, and doesn't replace a stale page
	age(h, 2*time.Minute)
	upstream <- "fail"
	if got, _ := staleGet(t, s, "/"); !strings.Contains(got, "<b>one</b>") {
		t.Errorf("got\n%s", got)
	}
	age(h, 2*time.Hour)
	upstream <- "fail"
	if got, _ := staleGet(t, s, "/"); !strings.Contains(got, "sorry") {
		t.Errorf("got\n%s", got)
	}
	upstream <- "two"
	if got, _ := staleGet(t, s, "/"); !strings.Contains(got, "<b>two</b>") {
		t.Errorf("the failed page was cached:\n%s", got)
	}
}

// A visitor who leaves doesn't stop the refresh.
func TestStaleLeave(t *testing.T) {
	h := pageHandler(`<Data/>`)
	s, upstream := staleServer(t, h)
	upstream <- "one"
	staleGet(t, s, "/")
	age(h, 2*time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.Router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil).WithContext(ctx))
	upstream <- "two"
	waitRefresh(t, h)
	if got, _ := staleGet(t, s, "/"); !strings.Contains(got, "<b>two</b>") {
		t.Errorf("got\n%s", got)
	}
}

// Without stale, an expired response isn't served.
func TestStaleOff(t *testing.T) {
	h := staleHandler("/")
	h.StaleTTL = 0
	s, upstream := staleServer(t, h)
	upstream <- "one"
	staleGet(t, s, "/")
	age(h, 2*time.Minute)
	upstream <- "two"
	if got, _ := staleGet(t, s, "/"); got != "two " {
		t.Fatalf("got %q", got)
	}
}

// Refreshes run the middleware too, and a script's own Cache-Control is kept.
func TestStaleMiddleware(t *testing.T) {
	h := staleHandler("/")
	h.Middleware = []string{"mw"}
	h.Fn = strings.Replace(h.Fn, "status = 200", "status = 200, headers = { ['cache-control'] = 'private' }", 1)
	s, upstream := staleServer(t, h)
	upstream <- "one"
	staleGet(t, s, "/")
	age(h, 2*time.Minute)
	upstream <- "two"
	if got, header := staleGet(t, s, "/"); got != "two mw" || header.Get("Cache-Control") != "private" {
		t.Fatalf("refreshed: %q, %v", got, header)
	}
	age(h, 2*time.Minute)
	upstream <- "fail"
	if got, header := staleGet(t, s, "/"); got != "two mw" || header.Get("Cache-Control") != "private" {
		t.Fatalf("stale: %q, %v", got, header)
	}
	s.kvMu.RLock()
	defer s.kvMu.RUnlock()
	if n := s.kv["mw"]; n != float64(5) {
		t.Errorf("middleware ran %v times, want 5 (3 requests, 2 refreshes)", n)
	}
}

// Responses that can't be cached don't replace the stale one, and a refresh
// that renders an interactive page doesn't keep its state.
func TestStaleNotCacheable(t *testing.T) {
	status := staleHandler("/status")
	status.Fn = `local v = rest.request('x'); return { status = v == 'one' and 200 or 500, body = v }`
	page := staleHandler("/page")
	page.Fn, page.Lang = "", "midnight"
	page.Page = `local v = rest.request('x')
return <p onclick={v != 'one' && (() -> {})}>{v}</p>`
	s, upstream := staleServer(t, status, page)
	for _, h := range []*Handler{status, page} {
		upstream <- "one"
		first, _ := staleGet(t, s, h.Path)
		age(h, 2*time.Minute)
		upstream <- "two"
		staleGet(t, s, h.Path)
		waitRefresh(t, h)
		if got, _ := staleGet(t, s, h.Path); got != first || !strings.Contains(got, "one") {
			t.Errorf("%s: got %q, want %q", h.Path, got, first)
		}
	}
	if n := s.KeptStates(); n != 0 {
		t.Errorf("%d states kept", n)
	}
}
