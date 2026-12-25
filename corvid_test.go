package rest_test

import (
	"bytes"
	"compress/gzip"
	"net/http/httptest"
	"os"
	"regexp"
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
  handler "GET" "/page" {
    cache = "1m"
    fn = <<-MN
      return <html><head><title>x</title></head><body>{string.rep('long ', 500)}</body></html>
    MN
  }
}`,
		"public/index.html": "index",
	})
	getPath := func(file, path string, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		r, err := rest.NewFile(file)
		if err != nil {
			t.Fatal(err)
		}
		s, err := r.Server()
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", path, nil)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		s.Server.Handler.ServeHTTP(w, req)
		return w
	}
	get := func(file string, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		return getPath(file, "/corvid/dom.js", headers)
	}
	ours := corvid.Files
	js, err := corvid.Unzip(ours["dom.js"])
	if err != nil {
		t.Fatal(err)
	}

	plain := get("server.rest", nil)
	if plain.Code != 200 || plain.Body.String() != string(js) || !strings.HasPrefix(plain.Header().Get("Content-Type"), "text/javascript") {
		t.Errorf("plain: %d %v", plain.Code, plain.Header())
	}
	gz := get("server.rest", map[string]string{"Accept-Encoding": "br, gzip"})
	if gz.Header().Get("Content-Encoding") != "gzip" || !bytes.Equal(gz.Body.Bytes(), ours["dom.js"]) {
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

	// every file is there, and what they import
	for name, gz := range ours {
		src, err := corvid.Unzip(gz)
		if err != nil {
			t.Fatal(err)
		}
		if w := getPath("server.rest", "/corvid/"+name, nil); w.Code != 200 || w.Body.String() != string(src) {
			t.Errorf("%s: %d", name, w.Code)
		}
		for _, m := range regexp.MustCompile(`from ?"\./([^"]+)"`).FindAllSubmatch(src, -1) {
			if ours[string(m[1])] == nil {
				t.Errorf("%s imports %s, which isn't there", name, m[1])
			}
		}
	}
	if w := getPath("server.rest", "/corvid.js", nil); !strings.Contains(w.Body.String(), "'./corvid/index.js'") {
		t.Errorf("corvid.js: %d %s", w.Code, w.Body)
	}
	// an import map, also from the cache
	for _, headers := range []map[string]string{nil, nil, {"Accept-Encoding": "gzip"}} {
		w := getPath("server.rest", "/page", headers)
		body := w.Body.Bytes()
		if w.Header().Get("Content-Encoding") == "gzip" {
			if body, err = corvid.Unzip(body); err != nil {
				t.Fatal(err)
			}
		}
		for _, want := range []string{`<script type="importmap">`, `"@taybart/corvid":"/corvid/index.js"`, `"@taybart/corvid/qr":"/corvid/qr.js"`} {
			if strings.Count(string(body), want) != 1 {
				t.Errorf("not one %s in %.300s", want, body)
			}
		}
		if strings.Contains(string(body), "runtime") {
			t.Errorf("the runtime is in %.300s", body)
		}
	}

	r, err := rest.NewFile("server.rest")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.ExportStatic(&bytes.Buffer{}, "dist"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile("dist/corvid/dom.js"); !bytes.Equal(got, js) {
		t.Errorf("exported %d bytes", len(got))
	}

	// packed w/ another version of rest: it keeps that corvid
	t.Cleanup(func() { corvid.Files = ours })
	var old bytes.Buffer
	zw := gzip.NewWriter(&old)
	zw.Write([]byte("old corvid"))
	zw.Close()
	corvid.Files = map[string][]byte{"dom.js": old.Bytes()}
	path, log, err := packServer(t)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log, "packed _lib/corvid/dom.js.gz\n") {
		t.Errorf("not packed:\n%s", log)
	}
	corvid.Files = ours
	if w := get(path, nil); w.Body.String() != "old corvid" {
		t.Errorf("packed: %d %.40q", w.Code, w.Body)
	}
	if w := getPath(path, "/corvid/qr.js", nil); w.Header().Get("ETag") != "" {
		t.Error("mixed the packed version w/ rest's")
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
