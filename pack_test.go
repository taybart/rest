package rest_test

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/taybart/rest"
	"github.com/taybart/rest/corvid"
	"github.com/taybart/rest/exports"
	"github.com/taybart/rest/file"
	"github.com/taybart/rest/pack"
)

const packSite = `
imports = ["./shared.rest", "../outside.rest", { auth = "lib:work/auth" }]

server {
  address   = "localhost:0"
  directory = "public"
  spa       = true

  handler "GET" "/{$}" {
    fn = <<-MN
      local Home = require('pages/home')
      return <Home/>
    MN
  }
  handler "GET" "/hello" {
    fn = read("hello.mn")
  }
  handler "GET" "/values" {
    response {
      status = 200
      body = {
        shared  = locals.shared
        outside = locals.outside
        auth    = imports.auth.token
        note    = read("note.txt")
      }
    }
  }
  handler "GET" "/posts/{slug}" {
    fn = <<-MN
      local slug = rest.req:path_value('slug')
      local f = io.open('posts/' .. slug .. '.md')
      if f == nil { return { status = 404 } }
      return { status = 200, body = f:read('*a') }
    MN
  }
  handler "POST" "/count" {
    fn = <<-MN
      local db = sqlite.open('site.db')
      db:exec('create table if not exists n (v integer)')
      db:exec('insert into n values (1)')
      return { status = 200, body = tostring(db:query('select count(*) as c from n')[1].c) }
    MN
  }
  pack {
    include = ["posts/**/*.md"]
  }
}
`

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, src := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// packServer packs server.rest in the working directory
func packServer(t *testing.T) (path, log string, err error) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "site.zzz")
	var buf bytes.Buffer
	err = exports.ToPack("server.rest", exports.PackOptions{Out: path, Log: &buf})
	return path, buf.String(), err
}

func siteDir(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	lib := filepath.Join(root, "lib")
	t.Setenv("REST_LIB", lib)
	t.Cleanup(func() { pack.Use(nil) })
	writeFiles(t, root, map[string]string{
		"lib/work/auth.rest":     `locals { token = "lib token" }`,
		"outside.rest":           `locals { outside = "from outside" }`,
		"site/server.rest":       packSite,
		"site/shared.rest":       `locals { shared = read("shared.txt") }`,
		"site/shared.txt":        "from shared",
		"site/note.txt":          "a note",
		"site/hello.mn":          "return { status = 200, body = require('parts.name') }",
		"site/parts/name.lua":    "return 'hello from a module'",
		"site/pages/home.mn":     "local title = require('parts/title')\nreturn () -> <html><body><h1>{title}</h1></body></html>",
		"site/parts/title.mn":    "return 'home page'",
		"site/posts/a.md":        "post a",
		"site/posts/old/b.md":    "post b",
		"site/posts/draft.txt":   "draft",
		"site/public/app.js":     "let app",
		"site/public/index.html": "spa index",
		"site/unused.txt":        "unused",
		"site/.env":              "SECRET=1",
	})
	t.Chdir(filepath.Join(root, "site"))
	return root
}

func responses(t *testing.T, r *rest.Rest) map[string]string {
	t.Helper()
	s, err := r.Server()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetupErr(); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Server.Handler)
	defer ts.Close()
	out := map[string]string{}
	for _, path := range []string{"/", "/hello", "/values", "/posts/a", "/posts/old%2Fb", "/posts/nope", "/app.js", "/app.js?v=1", "/spa/route"} {
		res, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		var body bytes.Buffer
		body.ReadFrom(res.Body)
		res.Body.Close()
		out[path] = res.Status + " " + res.Header.Get("Last-Modified") + " " + body.String()
	}
	return out
}

// a packed server answers like the server it was packed from, w/o its files
func TestPack(t *testing.T) {
	root := siteDir(t)
	path, log, err := packServer(t)
	if err != nil {
		t.Fatal(err)
	}
	for _, not := range []string{"unused.txt", ".env", "draft.txt"} {
		if strings.Contains(log, "packed "+not) || strings.Contains(log, "/"+not) {
			t.Errorf("%s was packed:\n%s", not, log)
		}
	}
	r, err := rest.NewFile("server.rest")
	if err != nil {
		t.Fatal(err)
	}
	want := responses(t, r)
	for p, sub := range map[string]string{
		"/": "home page", "/hello": "hello from a module", "/values": "lib token", "/posts/a": "post a",
		"/posts/old%2Fb": "post b", "/posts/nope": "404", "/app.js": "let app", "/app.js?v=1": "let app", "/spa/route": "spa index",
	} {
		if !strings.Contains(want[p], sub) {
			t.Errorf("unpacked %s: %s", p, want[p])
		}
	}

	// somewhere else, w/ the original gone
	if err := os.Rename(root, root+"-gone"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Rename(root+"-gone", root) })
	cwd := t.TempDir()
	t.Chdir(cwd)
	writeFiles(t, cwd, map[string]string{"public/private.txt": "not the site's"})
	if r, err = rest.NewFile(path); err != nil {
		t.Fatal(err)
	}
	got := responses(t, r)
	for p := range want {
		if got[p] != want[p] {
			t.Errorf("%s: packed\n%s\nunpacked\n%s", p, got[p], want[p])
		}
	}

	s, err := r.Server()
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, path string) string {
		w := httptest.NewRecorder()
		s.Server.Handler.ServeHTTP(w, httptest.NewRequest(method, path, nil))
		return w.Body.String()
	}
	if body := do("GET", "/private.txt"); strings.Contains(body, "not the site's") {
		t.Error("served a file from where it was started")
	}
	// the database is where it was started
	do("POST", "/count")
	if body := do("POST", "/count"); body != "2" {
		t.Errorf("count: %s", body)
	}
	if _, err := os.Stat(filepath.Join(cwd, "site.db")); err != nil {
		t.Error(err)
	}

	r.Dev = true
	if _, err := r.Server(); err == nil {
		t.Error("dev mode works w/ a packed server")
	}
}

func TestPackNotes(t *testing.T) {
	siteDir(t)
	writeFiles(t, ".", map[string]string{"server.rest": `
server {
  address = "localhost:0"
  tls     = "keys/site"
  directory = "public"
  handler "GET" "/" {
    fn = <<-MN
      local name = 'x'
      local a = require("parts/{name}")
      local b = require(name)
      local c = io.open('note.txt', 'w')
      local d = io.open('made-later.txt', 'w')
      local e = require('sqlite')
    MN
  }
  handler "GET" "/a" {
    fn = "return require(\"parts.name\")"
  }
  handler "GET" "/b" {
    response { body = [read(".env"), read("/etc/hosts"), read(env("X")), read("../outside.rest")] }
  }
}
`, "public/.env": "x", "public/keys.txt": "x", "keys/site.key": "k", "keys/site.crt": "c"})
	_, log, err := packServer(t)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"packed parts/name.lua\n",
		"packed public/keys.txt\n",
		"tls keys aren't packed",
		"server.rest:9: require() path isn't a literal",
		"server.rest:10: require() path isn't a literal",
		"server.rest:11: note.txt isn't packed (it could be written to)",
		"server.rest:20: .env isn't packed (it could have secrets)",
		"/etc/hosts isn't packed",
		"read() path isn't a literal",
		"../outside.rest isn't packed",
		"public/.env isn't packed",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("missing %q in\n%s", want, log)
		}
	}
	for _, not := range []string{"made-later", "sqlite", "packed keys/", "packed note.txt"} {
		if strings.Contains(log, not) {
			t.Errorf("%q in\n%s", not, log)
		}
	}
}

func TestPackInclude(t *testing.T) {
	siteDir(t)
	for include, want := range map[string]string{
		`["posts"]`:             "packed posts/a.md\npacked posts/draft.txt\npacked posts/old/b.md\npacked server.rest\n",
		`["posts/*.md"]`:        "packed posts/a.md\npacked server.rest\n",
		`["*.txt"]`:             "packed note.txt\npacked server.rest\npacked shared.txt\npacked unused.txt\n",
		`["./.env"]`:            "packed .env\npacked server.rest\n",
		`["nope/*"]`:            "doesn't match",
		`["*.env"]`:             "doesn't match",
		`["../outside.rest"]`:   "isn't in this folder",
		`[env("HOME")]`:         "isn't evaluated",
		`["keys/a.key", "x"]`:   "doesn't match",
		`["posts/", "posts/*"]`: "packed posts/a.md\npacked posts/draft.txt\npacked posts/old/b.md\npacked server.rest\n",
	} {
		writeFiles(t, ".", map[string]string{
			"server.rest": "server {\n address = \"localhost:0\"\n tls = \"keys/a\"\n pack {\n include = " + include + "\n }\n}\n",
			"keys/a.key":  "k",
		})
		_, log, err := packServer(t)
		if err != nil {
			log = err.Error()
		}
		if !strings.Contains(log, want) {
			t.Errorf("%s:\n%s\nwant %s", include, log, want)
		}
	}
}

func TestPackRefuses(t *testing.T) {
	siteDir(t)
	if err := exports.ToPack("server.rest", exports.PackOptions{Out: "note.txt"}); err == nil {
		t.Error("replaced a file that isn't a packed server")
	}
	for range 2 { // (a packed server can be replaced)
		if err := exports.ToPack("./server.rest", exports.PackOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if left, _ := filepath.Glob("." + pack.Name + "-*"); len(left) != 0 {
		t.Errorf("left %v", left)
	}
	if err := exports.ToPack("server.zzz", exports.PackOptions{}); err == nil {
		t.Error("packed a packed server")
	}
	if err := exports.ToPack("shared.rest", exports.PackOptions{}); err == nil {
		t.Error("packed a file w/o a server")
	}
	if err := exports.ToPack("../outside.rest", exports.PackOptions{}); err == nil {
		t.Error("packed a file from outside")
	}

	// a folder's server file is used over a packed server of it
	if got, err := file.Resolve("."); err != nil || got != "server.rest" {
		t.Errorf("Resolve = %q, %v", got, err)
	}
	os.Remove("server.rest")
	if got, err := file.Resolve("."); err != nil || got != "server.zzz" {
		t.Errorf("Resolve = %q, %v", got, err)
	}
}

// a static export can be made from a packed server too
func TestPackStatic(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Cleanup(func() { pack.Use(nil) })
	writeFiles(t, ".", map[string]string{
		"server.rest": `server {
  address = "localhost:0"
  directory = "public"
  handler "GET" "/{$}" { fn = "return { status = 200, body = 'home' }" }
}`,
		"public/css/a.css": "a{}",
	})
	path, _, err := packServer(t)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	r, err := rest.NewFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.ExportStatic(&bytes.Buffer{}, "dist"); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"dist/index.html": "home", "dist/css/a.css": "a{}"} {
		if got, _ := os.ReadFile(name); string(got) != want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestPackInfo(t *testing.T) {
	siteDir(t)
	t.Setenv("PACK_SET", "secret value")
	writeFiles(t, ".", map[string]string{"server.rest": `#!/usr/bin/env rest
imports = ["lib:work/auth"]
server {
  name    = "my site"
  address = "localhost:${env("PACK_PORT", "8080")}"
  tls     = "keys/site"
  handler "get" "/a" {
    fn = "return { status = 200, body = os.getenv('PACK_SCRIPT') }"
  }
  handler "POST" "/b" {
    response {
      status = 200
      body   = [env("PACK_SET"), read("note.txt"), fail_if_evaluated()]
    }
  }
}
`})
	path, _, err := packServer(t)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := exports.PackInfo(&buf, path); err != nil {
		t.Fatal(err)
	}
	// (columns are padded)
	got := strings.Join(strings.Fields(buf.String()), " ")
	for _, want := range []string{
		"3 files", "entry server.rest", "name my site", `address "localhost:${env("PACK_PORT", "8080")}"`,
		"GET /a POST /b", "PACK_PORT not set here, has a default", "PACK_SCRIPT not set here PACK_SET set here",
		"lib:work/auth _lib/auth.rest", "note.txt 6B", "tls keys aren't packed",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, buf.String())
		}
	}
	if strings.Contains(got, "secret value") {
		t.Error("printed an env var's value")
	}
}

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
