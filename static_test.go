package rest_test

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/taybart/rest"
	"github.com/taybart/rest/exports"
)

const staticSite = `
server {
  address   = "localhost:0"
  directory = "public"

  handler "GET" "/{$}" {
    fn = <<-MN
      local Home = require('pages/home')
      return <Home url={rest.req.url}/>
    MN
  }
  handler "GET" "/about" {
    fn = <<-MN
      return <html><body><h1>about</h1></body></html>
    MN
  }
  handler "GET" "/404.html" {
    fn = <<-MN
      return { status = 404, body = <html><body><h1>nope</h1></body></html> }
    MN
  }
  handler "GET" "/posts/{slug}" {
    export = ["/posts/a", "/posts/b.html"]
    fn = <<-MN
      return <p>post {rest.req:path_value('slug')}</p>
    MN
  }
  handler "GET" "/drafts/{slug}" {
    fn = "return 'draft'"
  }
  handler "GET" "/_preview" {
    export = false
    fn = "return 'preview'"
  }
  handler "GET" "/data.json" {
    response {
      status = 200
      body   = { ok = true }
    }
  }
  handler "POST" "/form" {
    fn = "return 'posted'"
  }
  export {
    base_url = "https://example.com"
  }
}
`

// a static site in a temp dir (the working dir for the test)
func staticDir(t *testing.T, src string) string {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	files := map[string]string{
		"site.rest":            src,
		"pages/home.mn":        "return (props) -> <html><body><a href={props.url}>home</a></body></html>",
		"public/css/site.css":  "body{}",
		"public/index.html":    "stale",
		"public/.well-known/x": "keep",
		"public/.DS_Store":     "drop",
		"public/_dev/notes.md": "drop",
	}
	for name, body := range files {
		os.MkdirAll(filepath.Dir(name), 0o755)
		if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// (require finds ./pages/home.mn)
	return dir
}

func exportStatic(t *testing.T, out string) (string, error) {
	t.Helper()
	f, err := rest.NewFile("site.rest")
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	err = f.ExportStatic(&log, out)
	return log.String(), err
}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestExportStatic(t *testing.T) {
	staticDir(t, staticSite)
	os.MkdirAll("dist/old", 0o755)
	os.WriteFile("dist/old/gone.html", []byte("old"), 0o644)

	log, err := exportStatic(t, "")
	if err != nil {
		t.Fatalf("%v\n%s", err, log)
	}
	want := map[string]string{
		"dist/index.html":         `<a href="https://example.com/">home</a>`,
		"dist/about/index.html":   "<h1>about</h1>",
		"dist/404.html":           "<h1>nope</h1>",
		"dist/posts/a/index.html": "post a",
		"dist/posts/b.html":       "post b.html",
		"dist/data.json":          `"ok"`,
		"dist/css/site.css":       "body{}",
		"dist/.well-known/x":      "keep",
	}
	for name, sub := range want {
		if got := read(t, name); !strings.Contains(got, sub) {
			t.Errorf("%s: want %q in:\n%s", name, sub, got)
		}
	}
	for _, name := range []string{"dist/old/gone.html", "dist/.DS_Store", "dist/_dev", "dist/_preview", "dist/form", "dist/drafts"} {
		if _, err := os.Stat(name); err == nil {
			t.Errorf("%s shouldn't be exported", name)
		}
	}
	if strings.Contains(read(t, "dist/index.html"), "_rest") {
		t.Error("the dev script is in the export")
	}
	for _, line := range []string{
		"/ -> dist/index.html (over public/index.html)",
		`skipped GET /drafts/{slug}`,
		"copied 3 files from public",
	} {
		if !strings.Contains(log, line) {
			t.Errorf("log is missing %q:\n%s", line, log)
		}
	}

	// --out
	if _, err := exportStatic(t, "site"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, "site/about/index.html"), "about") {
		t.Error("--out didn't write there")
	}
}

func TestExportStaticRefuses(t *testing.T) {
	for _, out := range []string{".", "public", "public/x", ".."} {
		staticDir(t, staticSite)
		if _, err := exportStatic(t, out); err == nil {
			t.Errorf("output %q: no error", out)
		}
	}
}

// a failing page fails the export before anything is written
func TestExportStaticFails(t *testing.T) {
	cases := map[string]string{
		"redirect": `handler "GET" "/{$}" {
      fn = "return { status = 302, headers = { Location = '/x' } }"
    }`,
		"error": `handler "GET" "/{$}" {
      fn = "error('boom')"
    }`,
		"interactive": `handler "GET" "/{$}" {
      page = <<-MN
        return <html><body><button onclick={() -> {}}>x</button></body></html>
      MN
    }`,
		"stateful": `handler "GET" "/{$}" {
      stateful = true
      fn = "return { status = 200, body = 'x' }"
    }`,
		"not found": `handler "GET" "/about" {
      fn = "return { status = 404 }"
    }`,
		"no pages": `handler "POST" "/x" {
      fn = "return 'x'"
    }`,
	}
	for name, handler := range cases {
		t.Run(name, func(t *testing.T) {
			staticDir(t, "server {\n  address = \"localhost:0\"\n  directory = \"public\"\n  "+handler+"\n}\n")
			os.MkdirAll("dist", 0o755)
			os.WriteFile("dist/keep.html", []byte("last export"), 0o644)
			if log, err := exportStatic(t, ""); err == nil {
				t.Fatalf("no error:\n%s", log)
			}
			if read(t, "dist/keep.html") != "last export" {
				t.Error("the last export was changed")
			}
		})
	}
}

func TestExportStaticParse(t *testing.T) {
	for name, attr := range map[string]string{
		"not a list": `export = "/x"`,
		"no slash":   `export = ["x"]`,
		"empty":      `export = []`,
	} {
		t.Run(name, func(t *testing.T) {
			staticDir(t, "server {\n  address = \"localhost:0\"\n  handler \"GET\" \"/{x}\" {\n    "+attr+"\n    fn = \"return 'x'\"\n  }\n}\n")
			if _, err := exportStatic(t, ""); err == nil {
				t.Error("no error")
			}
		})
	}
	staticDir(t, "server {\n  address = \"localhost:0\"\n  handler \"POST\" \"/x\" {\n    export = [\"/x\"]\n    fn = \"return 'x'\"\n  }\n}\n")
	if _, err := exportStatic(t, ""); err == nil || !strings.Contains(err.Error(), "only works for GET") {
		t.Errorf("POST w/ export: %v", err)
	}
}

func TestStaticFile(t *testing.T) {
	for path, want := range map[string]string{
		"/":         "index.html",
		"/{$}":      "index.html",
		"/x/":       "x/index.html",
		"/x/{$}":    "x/index.html",
		"/x":        "x/index.html",
		"/x.html":   "x.html",
		"/a/b.json": "a/b.json",
	} {
		if got := exports.StaticFile(path); got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
}

// dev mode ignores the export's output dir
func TestExportStaticOutIgnoredInDev(t *testing.T) {
	staticDir(t, staticSite)
	f, err := rest.NewFile("site.rest")
	if err != nil {
		t.Fatal(err)
	}
	f.Dev = true
	s, err := f.Server()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(s.Config.DevIgnore, "dist") {
		t.Errorf("DevIgnore: %v", s.Config.DevIgnore)
	}
}
