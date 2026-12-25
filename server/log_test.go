package server_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/taybart/log"
	"github.com/taybart/rest/server"
)

func TestRequestLog(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "site.css"), []byte("a{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	old := log.Output
	log.SetOutputWriter(&buf)
	t.Cleanup(func() { log.SetOutputWriter(old) })

	headers := []string{"User-Agent"}
	for _, c := range []struct {
		name  string
		quiet bool
		log   *server.Log
		path  string
		want  string // "" for not logged
	}{
		{"handler", false, nil, "/page", "GET /page "},
		{"handler w/ headers", false, &server.Log{Headers: headers}, "/page", `GET /page ua="bot"`},
		{"file", false, nil, "/site.css", ""},
		{"file w/ headers", false, &server.Log{Headers: headers}, "/site.css", ""},
		{"file w/ static", false, &server.Log{Static: true}, "/site.css", "GET /site.css "},
		{"corvid", false, nil, "/corvid.js", ""},
		{"corvid w/ static", false, &server.Log{Static: true}, "/corvid.js", "GET /corvid.js "},
		{"missing file", false, nil, "/.env", "GET /.env "},
		{"missing file w/ headers", false, &server.Log{Headers: headers}, "/.env", `GET /.env ua="bot"`},
		{"quiet", true, &server.Log{Headers: headers, Static: true}, "/.env", ""},
	} {
		s := server.Server{Router: http.NewServeMux(), Config: server.Config{
			Quiet: c.quiet, Log: c.log, Dir: dir, Corvid: true,
			Handlers: []*server.Handler{{Method: "GET", Path: "/page", Response: &server.Response{Status: 200}}},
		}}
		s.Routes(&http.Server{})
		buf.Reset() // (the handlers it registered)
		r := httptest.NewRequest("GET", c.path, nil)
		r.Header.Set("User-Agent", "bot")
		s.Router.ServeHTTP(httptest.NewRecorder(), r)
		if got := buf.String(); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}
