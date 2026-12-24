package rest_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/taybart/rest/server"
)

// serve runs a file's server (w/ its jobs) until the test is done
func serve(t *testing.T, src string) *server.Server {
	t.Helper()
	s, err := parseSource(t, src).Server()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve() }()
	t.Cleanup(func() {
		s.Server.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("the server's jobs didn't stop")
		}
	})
	return s
}

// jobs report what they did by requesting /<something>
func reportAPI(t *testing.T) (string, chan string) {
	t.Helper()
	got := make(chan string, 100)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hang" {
			<-r.Context().Done()
			return
		}
		got <- strings.TrimPrefix(r.URL.Path, "/")
	}))
	t.Cleanup(ts.Close)
	return ts.URL, got
}

func next(t *testing.T, got chan string) string {
	t.Helper()
	select {
	case s := <-got:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("the job didn't run")
		return ""
	}
}

const jobRequests = `
request "report" {
  skip = true
  url  = "%[1]s/${ctx.msg}"
}
request "hang" {
  skip = true
  url  = "%[1]s/hang"
}
`

func TestJobs(t *testing.T) {
	api, got := reportAPI(t)
	serve(t, fmt.Sprintf(jobRequests+`
server {
  address = "localhost:0"
  quiet   = true
  setup   = "rest.ctx.from = 'setup'; kv.set('n', 0)"
  job "counts" {
    every = "50ms"
    fn    = <<-MN
      local n = kv.get('n') + 1
      kv.set('n', n)
      assert(rest.req == nil)
      rest.request('report', { msg = "{rest.ctx.from}-{n}" })
      error('jobs keep running after an error')
    MN
  }
}`, api))
	for i := 1; i <= 3; i++ {
		if msg, want := next(t, got), fmt.Sprintf("setup-%d", i); msg != want {
			t.Fatalf("run %d: got %q, want %q", i, msg, want)
		}
	}
}

func TestJobOnce(t *testing.T) {
	api, got := reportAPI(t)
	serve(t, fmt.Sprintf(jobRequests+`
server {
  address = "localhost:0"
  quiet   = true
  job "once" {
    fn = "rest.request('report', { msg = 'once' })"
  }
}`, api))
	if msg := next(t, got); msg != "once" {
		t.Fatalf("got %q", msg)
	}
	select {
	case msg := <-got:
		t.Fatalf("ran again: %q", msg)
	case <-time.After(150 * time.Millisecond):
	}
}

// whatever a job is stuck on, its timeout stops it, and it runs again
func TestJobTimeout(t *testing.T) {
	for name, stuck := range map[string]string{
		"request": "rest.request('hang')",
		"sleep":   "sleep(60)",
		"loop":    "while true { }",
		"pcall":   "while true { pcall(sleep, 60) }",
	} {
		t.Run(name, func(t *testing.T) {
			api, got := reportAPI(t)
			serve(t, fmt.Sprintf(jobRequests+`
server {
  address = "localhost:0"
  quiet   = true
  job "stuck" {
    every   = "200ms"
    timeout = "100ms"
    fn      = <<-MN
      rest.request('report', { msg = 'start' })
      %[2]s
      rest.request('report', { msg = 'end' })
    MN
  }
}`, api, stuck))
			for range 2 {
				if msg := next(t, got); msg != "start" {
					t.Fatalf("got %q", msg)
				}
			}
		})
	}
}

// a job without a limit still stops with the server (see serve's cleanup)
func TestJobStopsWithServer(t *testing.T) {
	api, got := reportAPI(t)
	serve(t, fmt.Sprintf(jobRequests+`
server {
  address = "localhost:0"
  quiet   = true
  job "worker" {
    fn = <<-MN
      rest.request('report', { msg = 'start' })
      while true { sleep(60) }
    MN
  }
}`, api))
	next(t, got)
}

// only serving runs jobs, not making a server (ex. for the static export), and
// a server with jobs isn't a mock one, w/ a __quit__ anyone can use
func TestJobsServer(t *testing.T) {
	api, got := reportAPI(t)
	s, err := parseSource(t, fmt.Sprintf(jobRequests+`
server {
  address = "localhost:0"
  quiet   = true
  job "a" { fn = "rest.request('report', { msg = 'ran' })" }
}`, api)).Server()
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.Router.ServeHTTP(w, httptest.NewRequest("POST", "/__quit__", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("__quit__: got %d", w.Code)
	}
	select {
	case <-got:
		t.Error("the job ran without serving")
	case <-time.After(50 * time.Millisecond):
	}
}
