package client_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/taybart/rest/client"
	"github.com/taybart/rest/request"
)

// hangs before (/headers) or during (/body) the response, or takes 200ms
func hangingServer(t *testing.T) string {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/headers":
			<-r.Context().Done()
		case "/body":
			w.Write([]byte("partial"))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			time.Sleep(200 * time.Millisecond)
			w.Write([]byte("ok"))
		}
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}

func TestTimeout(t *testing.T) {
	url := hangingServer(t)
	cfg := request.DefaultConfig()
	cfg.Timeout = "50ms"
	c, err := client.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []request.Request{
		{URL: url + "/headers"},
		{URL: url + "/body"},
		{URL: url + "/body", After: "print('not run')"},
		{URL: url + "/headers", CacheTTL: time.Minute},
		{URL: url + "/slow", Timeout: "40ms", Delay: "10ms"},
	} {
		r.Method = "GET"
		_, runErr := c.Run(r)
		_, _, doErr := c.Do(r)
		for name, err := range map[string]error{"Run": runErr, "Do": doErr} {
			if err == nil || !strings.Contains(err.Error(), "timed out after") {
				t.Errorf("%s %s: got %v", name, r.URL, err)
			}
		}
	}
	// a request's own timeout wins, and the delay isn't part of it
	for _, r := range []request.Request{
		{URL: url + "/slow", Timeout: "0s"},
		{URL: url + "/slow", Timeout: "2s"},
		{URL: url + "/slow", Timeout: "1s", Delay: "1s"},
	} {
		r.Method = "GET"
		if _, err := c.Run(r); err != nil {
			t.Errorf("Run %s: %v", r.Timeout, err)
		}
		if _, _, err := c.Do(r); err != nil {
			t.Errorf("Do %s: %v", r.Timeout, err)
		}
	}
}

// one caller giving up on a shared (cached) request doesn't fail the others
func TestCacheCallerGivesUp(t *testing.T) {
	ts, hits := countingServer(t, 200*time.Millisecond)
	c, err := client.New(request.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	first := make(chan error, 1)
	go func() {
		_, err := c.RunContext(ctx, cachedRequest(ts.URL, time.Minute))
		first <- err
	}()
	time.Sleep(20 * time.Millisecond)
	if _, err := c.Run(cachedRequest(ts.URL, time.Minute)); err != nil {
		t.Errorf("second: %v", err)
	}
	if err := <-first; !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("first: %v", err)
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("%d requests, want 1", n)
	}
}

// a request everything gave up on isn't waited for by the next one
func TestCacheAbandoned(t *testing.T) {
	ts, hits := countingServer(t, 100*time.Millisecond)
	c, err := client.New(request.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	r := cachedRequest(ts.URL, time.Minute)
	r.Timeout = "20ms"
	if _, err := c.Run(r); err == nil {
		t.Fatal("no timeout")
	}
	r.Timeout = ""
	if _, err := c.Run(r); err != nil {
		t.Error(err)
	}
	if n := hits.Load(); n != 2 {
		t.Errorf("%d requests, want 2", n)
	}
}
