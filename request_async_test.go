package rest_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/taybart/rest"
)

const asyncFile = `
locals { api = "%s" }
request "slow" {
  url    = "${locals.api}/slow/${ctx::try("id", 1)}"
  expect = 200
}
request "auth" {
  url     = "${locals.api}/slow/auth"
  headers = { "Authorization" = ctx::try("token", "") }
}
request "post" {
  url    = "${locals.api}/slow/post"
  method = "POST"
}
request "hook" {
  url   = "${locals.api}/slow/hook"
  after = <<LUA
    rest.ctx.seen = (rest.ctx.seen or '') .. 'hook'
    return 'one', 'two'
  LUA
}
request "bad" {
  url    = "${locals.api}/bad"
  expect = 200
}
request "hang" { url = "${locals.api}/hang" }
server {
  address = "localhost:0"
  handler "GET" "/parallel" {
    fn = <<-MIDNIGHT
      local a, b = rest.request_async('slow', { id = 'a' }), rest.request_async('slow', { id = 'b' })
      local early = a:ready()
      local body = b:await().body .. a:await().body
      return { status = 200, body = "{body} {early} {a:ready()} {a:await() == a:await()}" }
    MIDNIGHT
  }
  handler "GET" "/same" {
    fn = "return { status = 200, body = assert(rest.request_async('slow', { id = 'same' }):await()).body }"
  }
  handler "GET" "/sync" {
    fn = "return { status = 200, body = assert(rest.request('slow', { id = 'sync' })).body }"
  }
  handler "GET" "/auth/{token}" {
    fn = "return { status = 200, body = rest.request_async('auth', { token = rest.req:path_value('token') }):await().body }"
  }
  handler "GET" "/post" {
    fn = "return { status = 200, body = rest.request_async('post'):await().body }"
  }
  handler "GET" "/hook" {
    fn = <<-MIDNIGHT
      local r = rest.request_async('hook')
      local before = rest.ctx.seen
      local a, b = r:await()
      r:await()
      return { status = 200, body = "{before} {a} {b} {rest.ctx.seen}" }
    MIDNIGHT
  }
  handler "GET" "/bad" {
    fn = <<-MIDNIGHT
      local res, err = rest.request_async('bad'):await()
      return { status = 200, body = "{res} {err}" }
    MIDNIGHT
  }
  handler "GET" "/leave" {
    fn = "rest.request_async('hang'); sleep(0.1); return { status = 200, body = 'left' }"
  }
}
`

func TestRequestAsync(t *testing.T) {
	var hits sync.Map // path -> *atomic.Int64
	count := func(path string) int64 {
		n, _ := hits.LoadOrStore(path, new(atomic.Int64))
		return n.(*atomic.Int64).Swap(0)
	}
	cancelled := make(chan struct{})
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := hits.LoadOrStore(r.URL.Path, new(atomic.Int64))
		n.(*atomic.Int64).Add(1)
		switch {
		case r.URL.Path == "/bad":
			w.WriteHeader(500)
		case r.URL.Path == "/hang":
			<-r.Context().Done()
			close(cancelled)
		default:
			time.Sleep(300 * time.Millisecond)
			fmt.Fprint(w, strings.TrimPrefix(r.URL.Path, "/slow/")+r.Header.Get("Authorization"))
		}
	}))
	defer api.Close()
	filename := filepath.Join(t.TempDir(), "async.rest")
	if err := os.WriteFile(filename, fmt.Appendf(nil, asyncFile, api.URL), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := rest.NewFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	s, err := f.Server()
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Router)
	defer ts.Close()
	want := func(path, body string) {
		t.Helper()
		if status, got, _ := get(t, ts.URL+path); status != 200 || got != body {
			t.Errorf("%s: %d %q, want %q", path, status, got, body)
		}
	}
	// visitors loads each of these paths at the same time
	visitors := func(want func(path string) string, paths ...string) {
		t.Helper()
		var wg sync.WaitGroup
		for _, path := range paths {
			wg.Go(func() {
				res, err := http.Get(ts.URL + path)
				if err != nil {
					t.Error(err)
					return
				}
				defer res.Body.Close()
				b := make([]byte, 100)
				n, _ := res.Body.Read(b)
				if got := string(b[:n]); got != want(path) {
					t.Errorf("%s: got %q", path, got)
				}
			})
		}
		wg.Wait()
	}
	ten := func(path string) []string { return strings.Fields(strings.Repeat(path+" ", 10)) }

	start := time.Now()
	want("/parallel", "ba false true true")
	if took := time.Since(start); took > 550*time.Millisecond {
		t.Errorf("two 300ms requests took %s", took)
	}

	// identical ones are sent once, but nothing is kept
	visitors(func(string) string { return "same" }, ten("/same")...)
	if n := count("/slow/same"); n != 1 {
		t.Errorf("10 visitors made %d requests", n)
	}
	want("/same", "same")
	if n := count("/slow/same"); n != 1 {
		t.Errorf("a later visitor made %d requests", n)
	}
	// not when something they send is different, or for POSTs, or rest.request
	visitors(func(path string) string { return "auth" + strings.TrimPrefix(path, "/auth/") }, "/auth/x", "/auth/y", "/auth/x")
	if n := count("/slow/auth"); n != 2 {
		t.Errorf("2 tokens made %d requests", n)
	}
	visitors(func(string) string { return "post" }, "/post", "/post")
	if n := count("/slow/post"); n != 2 {
		t.Errorf("2 POSTs made %d requests", n)
	}
	visitors(func(string) string { return "sync" }, "/sync", "/sync")
	if n := count("/slow/sync"); n != 2 {
		t.Errorf("2 rest.requests made %d requests", n)
	}

	want("/hook", "nil one two hook")
	if _, body, _ := get(t, ts.URL+"/bad"); !strings.HasPrefix(body, "nil rest.request(bad): ") {
		t.Errorf("/bad: %q", body)
	}

	want("/leave", "left")
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Error("the request wasn't cancelled when the script was done")
	}
}
