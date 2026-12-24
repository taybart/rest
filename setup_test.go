package rest_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

const failingSetup = `
server {
  address = "localhost:0"
  quiet   = true
  setup   = "error('boom')"
  handler "GET" "/{$}" {
    fn = "return { status = 200, body = 'hi' }"
  }
}
`

func TestSetupErrorStopsServe(t *testing.T) {
	s, err := parseSource(t, failingSetup).Server()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve() }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "setup: ") || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("expected the setup error, got %v", err)
		}
	case <-time.After(5 * time.Second):
		s.Server.Close()
		t.Fatal("the server started")
	}
}

// dev mode stays up, so the script can be fixed
func TestSetupErrorInDev(t *testing.T) {
	r := parseSource(t, failingSetup)
	r.Dev = true
	s, err := r.Server()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetupErr(); err != nil {
		t.Fatalf("expected no error in dev mode, got %v", err)
	}
	w := httptest.NewRecorder()
	s.Router.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("got status %d", w.Code)
	}
}

// a failed export leaves the last one alone
func TestSetupErrorStopsExport(t *testing.T) {
	staticDir(t, failingSetup)
	if err := os.MkdirAll("dist", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("dist/old.html", []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := exportStatic(t, "")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected the setup error, got %v", err)
	}
	if _, err := os.Stat("dist/old.html"); err != nil {
		t.Fatal(err)
	}
}
