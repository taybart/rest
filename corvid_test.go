package rest_test

import (
	"bytes"
	"compress/gzip"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/taybart/rest"
	"github.com/taybart/rest/corvid"
	"github.com/taybart/rest/pack"
)

// corvid = true serves the library, and packs and exports it
func TestCorvid(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Cleanup(func() { pack.Use(nil) })
	writeFiles(t, ".", map[string]string{
		"server.rest": `server {
  address = "localhost:0"
  directory = "public"
  spa = true
  corvid = true
  handler "GET" "/{$}" { fn = "return { status = 200, body = 'home' }" }
}`,
		"public/index.html": "index",
	})
	get := func(file string, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		r, err := rest.NewFile(file)
		if err != nil {
			t.Fatal(err)
		}
		s, err := r.Server()
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", "/corvid.js", nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		s.Server.Handler.ServeHTTP(w, req)
		return w
	}
	js, err := corvid.Unzip(corvid.Gzipped)
	if err != nil {
		t.Fatal(err)
	}

	plain := get("server.rest", nil)
	if plain.Code != 200 || plain.Body.String() != string(js) || !strings.HasPrefix(plain.Header().Get("Content-Type"), "text/javascript") {
		t.Errorf("plain: %d %v", plain.Code, plain.Header())
	}
	gz := get("server.rest", map[string]string{"Accept-Encoding": "br, gzip"})
	if gz.Header().Get("Content-Encoding") != "gzip" || !bytes.Equal(gz.Body.Bytes(), corvid.Gzipped) {
		t.Errorf("gzip: %d %v", gz.Code, gz.Header())
	}
	etag := gz.Header().Get("ETag")
	if etag == plain.Header().Get("ETag") {
		t.Error("plain and gzip have the same etag")
	}
	if w := get("server.rest", map[string]string{"Accept-Encoding": "gzip", "If-None-Match": etag}); w.Code != 304 {
		t.Errorf("w/ its etag: %d", w.Code)
	}
	part := get("server.rest", map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=0-9"})
	if part.Code != 206 || part.Body.String() != string(js[:10]) {
		t.Errorf("range: %d %q", part.Code, part.Body)
	}

	r, err := rest.NewFile("server.rest")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.ExportStatic(&bytes.Buffer{}, "dist"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile("dist/corvid.js"); !bytes.Equal(got, js) {
		t.Errorf("exported %d bytes", len(got))
	}

	// packed w/ another version of rest: it keeps that corvid
	ours := corvid.Gzipped
	t.Cleanup(func() { corvid.Gzipped = ours })
	var old bytes.Buffer
	zw := gzip.NewWriter(&old)
	zw.Write([]byte("old corvid"))
	zw.Close()
	corvid.Gzipped = old.Bytes()
	path, log, err := packServer(t)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log, "packed _lib/corvid.js.gz\n") {
		t.Errorf("not packed:\n%s", log)
	}
	corvid.Gzipped = ours
	if w := get(path, nil); w.Body.String() != "old corvid" {
		t.Errorf("packed: %d %.40q", w.Code, w.Body)
	}
	pack.Use(nil)

	// opt in
	writeFiles(t, ".", map[string]string{"server.rest": `server {
  address = "localhost:0"
  corvid = false
  handler "GET" "/" { fn = "return { status = 404 }" }
}`})
	if w := get("server.rest", nil); w.Code != 404 {
		t.Errorf("corvid = false: %d", w.Code)
	}
	if _, log, err := packServer(t); err != nil || strings.Contains(log, "corvid") {
		t.Errorf("corvid = false: %v\n%s", err, log)
	}
}
