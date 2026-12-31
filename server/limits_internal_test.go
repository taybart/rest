package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	restlua "github.com/taybart/rest/lua"
)

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"0": 0, "12": 12, "3b": 3, "2 KB": 2048, "10MB": 10 << 20, "1gb": 1 << 30} {
		if got, err := ParseSize(in); err != nil || got != want {
			t.Errorf("%q: got %d, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "MB", "-1", "1.5MB", "10TB", "9999999999GB"} {
		if got, err := ParseSize(in); err == nil {
			t.Errorf("%q: got %d, want an error", in, got)
		}
	}
}

func TestMaxBody(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(w, r.Body)
	}))
	defer upstream.Close()
	proxy := &Proxy{Target: upstream.URL}
	mws := []*Middleware{{Name: "mw", Fn: `return nil`}}
	s := New(Config{Addr: "localhost:0", Quiet: true, MaxBody: "8B", Middlewares: mws, Handlers: []*Handler{
		{Method: "*", Path: "/fn", Fn: `return { body = rest.req.body }`},
		{Method: "POST", Path: "/expect", Expect: &Expect{Body: `"is.any"`}, Response: &Response{Status: 200}},
		{Method: "POST", Path: "/proxy", Proxy: proxy},
		{Method: "POST", Path: "/proxy-mw", Proxy: proxy, Middleware: []string{"mw"}},
	}})
	ts := httptest.NewServer(s.Router)
	defer ts.Close()
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{"POST", "/fn", "12345678", 200},
		{"POST", "/fn", "123456789", 413},
		{"GET", "/fn", "123456789", 413},
		{"POST", "/expect", `"123456789"`, 413},
		{"POST", "/proxy", "123456789", 200}, // (streamed)
		{"POST", "/proxy-mw", "12345678", 200},
		{"POST", "/proxy-mw", "123456789", 413},
	} {
		// (a reader without a length: it's chunked)
		req, _ := http.NewRequest(c.method, ts.URL+c.path, io.MultiReader(strings.NewReader(c.body)))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != c.want {
			t.Errorf("%s %s %s: got %d, want %d", c.method, c.path, c.body, res.StatusCode, c.want)
		}
	}
	if n, err := (Config{}).maxBody(); n != DefaultMaxBody || err != nil {
		t.Errorf("default: got %d, %v", n, err)
	}
}

// What a script waits for is stopped once its visitor left, unless it could
// change something. A stopped script's response isn't cached.
func TestAbandoned(t *testing.T) {
	started, ended := make(chan struct{}, 1), make(chan error, 1)
	release := make(chan struct{})
	fn := `local res, err = rest.request('x'); return { body = res or err }`
	cached := &Handler{Method: "GET", Path: "/cached", Fn: fn, CacheTTL: time.Minute}
	s := New(Config{
		Addr: "localhost:0", Quiet: true,
		Handlers: []*Handler{{Method: "*", Path: "/", Fn: fn}, cached, {Method: "GET", Path: "/kept", Stateful: true, Fn: `
			co = co or coroutine.wrap(function() while true do coroutine.yield((rest.request('x'))) end end)
			return { body = co() or 'none', headers = { state = rest.state } }`}},
		Requester: func(ctx context.Context, _ any, _ map[string]any) (*restlua.RequestResult, error) {
			started <- struct{}{}
			select {
			case <-ctx.Done():
			case <-release:
			}
			ended <- ctx.Err()
			return &restlua.RequestResult{Returns: []any{"done"}}, ctx.Err()
		},
	})
	leave := func(method, path string) (done chan *httptest.ResponseRecorder) {
		ctx, cancel := context.WithCancel(context.Background())
		w := httptest.NewRecorder()
		done = make(chan *httptest.ResponseRecorder, 1)
		go func() {
			s.Router.ServeHTTP(w, httptest.NewRequest(method, path, nil).WithContext(ctx))
			done <- w
		}()
		<-started
		cancel()
		return done
	}
	stopped := func(within time.Duration) bool {
		select {
		case <-ended:
			return true
		case <-time.After(within):
			return false
		}
	}

	done := leave("GET", "/")
	if !stopped(3 * time.Second) {
		t.Fatal("GET: still running")
	}
	<-done
	done = leave("POST", "/")
	if stopped(200 * time.Millisecond) {
		t.Error("POST: stopped")
	}
	release <- struct{}{}
	<-ended
	<-done

	// one that's cached gets more time, then stops
	done = leave("GET", "/cached")
	if stopped(200 * time.Millisecond) {
		t.Fatal("cached: stopped right away")
	}
	if !stopped(abandonGrace + 3*time.Second) {
		t.Fatal("cached: still running")
	}
	<-done
	if n := len(cached.cache.entries); n != 0 {
		t.Errorf("cached a stopped script's response")
	}
	// and is kept if it finishes in time
	done = leave("GET", "/cached")
	release <- struct{}{}
	<-ended
	<-done
	if n := len(cached.cache.entries); n != 1 {
		t.Errorf("%d cached", n)
	}

	// a kept state (and its coroutines) works after a request of it was stopped
	done = leave("GET", "/kept")
	<-ended
	w := <-done
	req := httptest.NewRequest("GET", "/kept", nil)
	req.Header.Set(StateHeader, w.Result().Header.Get("State"))
	next := httptest.NewRecorder()
	go func() { <-started; release <- struct{}{}; <-ended }()
	s.Router.ServeHTTP(next, req)
	if got := next.Body.String(); w.Body.String() != "none" || got != "done" {
		t.Errorf("kept state: got %q, then %q", w.Body.String(), got)
	}
}

func TestHiddenFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{".env", ".git/config", "a/.secret", "a/b.txt", "site/index.html", ".well-known/security.txt", "index.html"} {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte("file "+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	get := func(c Config, path string) (int, string) {
		c.Addr, c.Quiet, c.Dir = "localhost:0", true, dir
		w := httptest.NewRecorder()
		New(c).Router.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Code, w.Body.String()
	}
	for _, listing := range []bool{false, true} {
		c := Config{Listing: listing}
		for _, path := range []string{"/.env", "/%2eenv", "/.git/config", "/.git/", "/a/.secret"} {
			if code, body := get(c, path); code != 404 {
				t.Errorf("listing %v, %s: got %d %q", listing, path, code, body)
			}
		}
		for _, path := range []string{"/", "/site/", "/a/b.txt", "/.well-known/security.txt"} {
			if code, body := get(c, path); code != 200 || !strings.HasPrefix(body, "file ") {
				t.Errorf("listing %v, %s: got %d %q", listing, path, code, body)
			}
		}
	}
	if code, _ := get(Config{}, "/a/"); code != 404 {
		t.Errorf("/a/: got %d", code)
	}
	if code, body := get(Config{Listing: true}, "/a/"); code != 200 || !strings.Contains(body, "b.txt") || strings.Contains(body, "secret") {
		t.Errorf("/a/ with listing: got %d %q", code, body)
	}
	// (the app's page, not the file)
	if code, body := get(Config{SPA: true}, "/.env"); code != 200 || body != "file index.html" {
		t.Errorf("spa: got %d %q", code, body)
	}
}

// Only max_renders requests run lua at once, others wait. Cached ones don't.
func TestMaxRenders(t *testing.T) {
	started, release := make(chan struct{}, 10), make(chan struct{})
	fn := `return { body = rest.request('x') }`
	s := New(Config{
		Addr: "localhost:0", Quiet: true, MaxRenders: 1,
		Handlers: []*Handler{
			{Method: "GET", Path: "/slow", Fn: fn},
			{Method: "GET", Path: "/slow-cached", Fn: fn, CacheTTL: time.Minute},
			{Method: "GET", Path: "/cached", Fn: `return { body = 'hit' }`, CacheTTL: time.Minute},
			{Method: "GET", Path: "/fails", Fn: `error('no')`},
		},
		Requester: func(context.Context, any, map[string]any) (*restlua.RequestResult, error) {
			started <- struct{}{}
			<-release
			return &restlua.RequestResult{Returns: []any{"done"}}, nil
		},
	})
	get := func(ctx context.Context, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.Router.ServeHTTP(w, httptest.NewRequest("GET", path, nil).WithContext(ctx))
		return w
	}
	start := func(ctx context.Context, path string) chan *httptest.ResponseRecorder {
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- get(ctx, path) }()
		return done
	}
	bg := context.Background()
	get(bg, "/fails") // (gives its turn back)
	get(bg, "/cached")

	first := start(bg, "/slow-cached")
	<-started
	if got := get(bg, "/cached").Body.String(); got != "hit" {
		t.Errorf("cached: got %q", got)
	}
	// one that leaves while it waits
	ctx, cancel := context.WithCancel(bg)
	left := start(ctx, "/slow")
	cancel()
	if w := <-left; w.Code != statusClientClosed {
		t.Errorf("left: got %d", w.Code)
	}
	// one that waits too long
	if w := get(bg, "/slow"); w.Code != 503 || w.Header().Get("Retry-After") != "5" {
		t.Errorf("busy: got %d %v", w.Code, w.Header())
	}
	// one that waits for the same page gets it without rendering it again
	second := start(bg, "/slow-cached")
	time.Sleep(50 * time.Millisecond)
	if len(started) != 0 {
		t.Error("two at once")
	}
	release <- struct{}{}
	for _, done := range []chan *httptest.ResponseRecorder{first, second} {
		if w := <-done; w.Code != 200 || w.Body.String() != "done" {
			t.Errorf("got %d %q", w.Code, w.Body.String())
		}
	}
	if len(started) != 0 || len(s.renders) != 0 {
		t.Errorf("%d rendered again, %d turns kept", len(started), len(s.renders))
	}
}

func TestCacheQuery(t *testing.T) {
	fn := `kv.set('n', (kv.get('n') or 0) + 1); return { body = rest.req.url .. ' ' .. (rest.req:query('x') or '-') }`
	for _, c := range []struct {
		query   []string
		renders float64
		last    string
	}{
		{nil, 4, "/?x=2&page=1 2"},
		{[]string{}, 1, "/ -"},
		{[]string{"page"}, 2, "/?page=1 -"},
	} {
		s := New(Config{Addr: "localhost:0", Quiet: true, Handlers: []*Handler{
			{Method: "GET", Path: "/", Fn: fn, CacheTTL: time.Minute, CacheQuery: c.query},
		}})
		var last string
		for _, path := range []string{"/", "/?x=1", "/?page=1&x=1", "/?x=2&page=1"} {
			last, _ = staleGet(t, s, path)
		}
		if n := s.kv["n"]; n != c.renders || last != c.last {
			t.Errorf("%v: rendered %v times, want %v; got %q, want %q", c.query, n, c.renders, last, c.last)
		}
	}
}
