package file_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/taybart/rest"
	"github.com/taybart/rest/file"
	"github.com/taybart/rest/request"
)

func parse(t *testing.T, filename string, expectedReqs int) *rest.Rest {
	rest, err := rest.NewFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	if len(rest.Requests) != expectedReqs {
		t.Fatalf("expected %d request(s), got %d", expectedReqs, len(rest.Requests))
	}
	return rest
}

func TestTemplateParse(t *testing.T) {
	rest := parse(t, "../doc/examples/client/template.rest", 1)

	templated := request.Request{
		Label:   "template",
		URL:     "http://localhost:18080/hello-world",
		Method:  "POST",
		Headers: map[string]string{"Content-Type": "application/json"},
		Body:    `{"myName":"foobah"}`,
	}

	built, err := rest.Request("template")
	if err != nil {
		t.Fatal(err)
	}
	if !built.Equal(templated) {
		t.Fatalf("expected request to match:\n%s\n%s\n", templated, built)
	}

}

func TestImportParse(t *testing.T) {
	rest := parse(t, "../doc/examples/client/import.rest", 2)
	built, err := rest.Request("test")
	if err != nil {
		t.Fatal(err)
	}
	headers := built.Headers
	if headers["X-imported-header"] != "success" {
		t.Fatal(`unexpected import result expected "success" got:`,
			headers["X-imported-header"])
	}
	if headers["X-imported-local"] != "success" {
		t.Fatal(`unexpected import result expected "success" got:`,
			headers["X-imported-local"])
	}
}

func TestSocketParse(t *testing.T) {
	rest := parse(t, "../doc/examples/client/socket.rest", 0)
	socket, err := rest.Parser.Socket()
	if err != nil {
		t.Fatal(err)
	}
	if len(socket.Playbook) != 3 {
		t.Fatal("expected 3 socket plays, got", len(socket.Playbook))
	}
	if len(socket.Run.Order) != 4 {
		t.Fatal("expected 4 socket calls in run, got", len(socket.Run.Order))
	}
}

func TestSocketRawParse(t *testing.T) {
	rest := parse(t, "../doc/examples/client/socket_raw.rest", 0)
	socket, err := rest.Parser.Socket()
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{
		// raw() sends the string verbatim, interpolation still resolves
		"connect": "CONNECT abc123",
		// objects are still json encoded
		"sub": `{"channel":"#general","msg":"sub"}`,
		// strings that are already json are still used as-is
		"ping": `{"msg":"ping"}`,
		// plain strings are still json encoded
		"hi": `"hello"`,
	}
	if len(socket.Playbook) != len(expected) {
		t.Fatalf("expected %d socket plays, got %d", len(expected), len(socket.Playbook))
	}
	for k, want := range expected {
		if socket.Playbook[k] != want {
			t.Fatalf("playbook %q: expected %s got %s", k, want, socket.Playbook[k])
		}
	}
}

func TestShebangParse(t *testing.T) {
	tmpDir := t.TempDir()
	filename := filepath.Join(tmpDir, "shebang.rest")
	content := `#!/usr/bin/env rest

request "shebang" {
  url = "http://localhost:18080/"
  method = "GET"
}
`
	if err := os.WriteFile(filename, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	r, err := rest.NewFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Requests) != 1 {
		t.Fatalf("expected 1 request, got %d", len(r.Requests))
	}
	req, err := r.Request("shebang")
	if err != nil {
		t.Fatal(err)
	}
	if req.URL != "http://localhost:18080/" {
		t.Fatalf("unexpected url: %s", req.URL)
	}
}

func TestHeredocLangHints(t *testing.T) {
	const scripts = `
request "midnight" {
  url   = "http://localhost:18080"
  after = <<MIDNIGHT
    print("{rest.res.status}")
  MIDNIGHT
}

request "short" {
  url   = "http://localhost:18080"
  after = <<-MN
    print("{rest.res.status}")
  MN
}

request "indented_lua" {
  url   = "http://localhost:18080"
  after = <<-LUA
    print(rest.res.status)
  LUA
}

request "plain" {
  url   = "http://localhost:18080"
  after = "print(rest.res.status)"
}

request "none" {
  url = "http://localhost:18080"
}

request "list" {
  url   = "http://localhost:18080"
  after = [
    lib.dump,
    <<MIDNIGHT
      print("{rest.res.status}")
    MIDNIGHT
  ]
}

server {
  address = "localhost:18080"
  setup = <<MIDNIGHT
    print("setup")
  MIDNIGHT
  middleware "auth" {
    fn = <<LUA
      print("auth")
    LUA
  }
  handler "GET" "/" {
    fn = <<MIDNIGHT
      return { status = 200 }
    MIDNIGHT
  }
  handler "GET" "/plain" {
    fn = "return { status = 200 }"
  }
  handler "GET" "/read_midnight" {
    fn = read("{{dir}}/script.mn")
  }
  handler "GET" "/read_lua" {
    fn = read("{{dir}}/script.lua")
  }
  handler "GET" "/read_midnight_long" {
    fn = read("{{dir}}/script.midnight")
  }
}

cli {
  fn = <<MIDNIGHT
    print("fn")
  MIDNIGHT
  loop = "print(input)"
}
`
	tests := []struct {
		name  string
		reqs  map[string]string
		setup string
		mw    string
		hdl   []string
		fn    string
		loop  string
	}{
		{
			name: "hints",
			reqs: map[string]string{
				"midnight": "midnight", "short": "midnight", "indented_lua": "lua", "plain": "lua", "none": "lua", "list": "midnight",
			},
			setup: "midnight", mw: "lua", hdl: []string{"midnight", "lua", "midnight", "lua", "midnight"}, fn: "midnight", loop: "lua",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, src := range map[string]string{"script.mn": "return { status = 200 }", "script.midnight": "return { status = 200 }", "script.lua": "return { status = 200 }"} {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(src), 0644); err != nil {
					t.Fatal(err)
				}
			}
			filename := filepath.Join(dir, "hints.rest")
			if err := os.WriteFile(filename, []byte(strings.ReplaceAll(scripts, "{{dir}}", dir)), 0644); err != nil {
				t.Fatal(err)
			}
			r, err := rest.NewFile(filename)
			if err != nil {
				t.Fatal(err)
			}
			for label, want := range tt.reqs {
				req, err := r.Request(label)
				if err != nil {
					t.Fatal(err)
				}
				if req.Lang != want {
					t.Errorf("request %s: expected lang %q, got %q", label, want, req.Lang)
				}
			}

			serv, err := r.Parser.Server()
			if err != nil {
				t.Fatal(err)
			}
			if serv.SetupLang != tt.setup {
				t.Errorf("setup: expected lang %q, got %q", tt.setup, serv.SetupLang)
			}
			if serv.Middlewares[0].Lang != tt.mw {
				t.Errorf("middleware: expected lang %q, got %q", tt.mw, serv.Middlewares[0].Lang)
			}
			for i, want := range tt.hdl {
				if serv.Handlers[i].Lang != want {
					t.Errorf("handler %d: expected lang %q, got %q", i, want, serv.Handlers[i].Lang)
				}
			}

			cli, err := r.Parser.CLI()
			if err != nil {
				t.Fatal(err)
			}
			if cli.FnLang != tt.fn || cli.LoopLang != tt.loop {
				t.Errorf("cli: expected fn/loop %q/%q, got %q/%q", tt.fn, tt.loop, cli.FnLang, cli.LoopLang)
			}
		})
	}
}

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestImportNamespacesEachRequestOnce(t *testing.T) {
	dir := t.TempDir()
	lib := `
request "one" { url = "http://x/1" }
request "two" { url = "http://x/2" }
request "three" { url = "http://x/3" }
`
	main := `
imports = ["./lib.rest"]
request "main" { url = "http://x/main" }
`
	if err := os.WriteFile(filepath.Join(dir, "lib.rest"), []byte(lib), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.rest"), []byte(main), 0644); err != nil {
		t.Fatal(err)
	}
	r, err := rest.NewFile(filepath.Join(dir, "main.rest"))
	if err != nil {
		t.Fatal(err)
	}
	// used to come out as lib::lib::lib::one, one prefix per imported request
	for _, label := range []string{"main", "lib::one", "lib::two", "lib::three"} {
		if _, ok := r.Requests[label]; !ok {
			t.Errorf("missing %s in %v", label, r.Requests)
		}
	}
	if len(r.Requests) != 4 {
		t.Errorf("expected 4 requests, got %d", len(r.Requests))
	}
}

func TestImportPathResolution(t *testing.T) {
	lib := `
locals { who = "lib" }
request "one" { url = "http://x/${locals.who}" }
`
	cases := map[string]func(libDir string) string{
		"relative": func(string) string { return "./lib/lib.rest" },
		"absolute": func(libDir string) string { return filepath.Join(libDir, "lib.rest") },
		"home":     func(string) string { return "~/lib/lib.rest" },
	}
	for name, imp := range cases {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			libDir := filepath.Join(home, "lib")
			if err := os.MkdirAll(libDir, 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(libDir, "lib.rest"), []byte(lib), 0644); err != nil {
				t.Fatal(err)
			}
			main := fmt.Sprintf(`
imports = [%q]
locals { who = "main" }
request "main" { url = "http://x/main" }
`, imp(libDir))
			// relative imports resolve from the importing file, so put main in home
			mainPath := filepath.Join(home, "main.rest")
			if err := os.WriteFile(mainPath, []byte(main), 0644); err != nil {
				t.Fatal(err)
			}
			r, err := rest.NewFile(mainPath)
			if err != nil {
				t.Fatal(err)
			}
			req, err := r.Request("lib::one")
			if err != nil {
				t.Fatal(err)
			}
			// importing file's locals still override the library's
			if req.URL != "http://x/main" {
				t.Errorf("expected url http://x/main, got %s", req.URL)
			}
		})
	}
}

func TestDeprecationWarnings(t *testing.T) {
	src := `
request "a" {
  url = "http://localhost/${try_exports("id", 1)}"
}
request "b" {
  url = "http://localhost/${ctx::try("id", 1)}"
}
`
	var out bytes.Buffer
	if _, err := file.NewParserFromSource("deprecated.rest", []byte(src), &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if strings.Count(got, "Warning: try_exports is deprecated") != 1 || !strings.Contains(got, "deprecated.rest line 3") {
		t.Errorf("expected one warning for try_exports on line 3, got:\n%s", got)
	}
}

// attributes that used to be accepted but did nothing are errors now
func TestRemovedAttributes(t *testing.T) {
	for _, src := range []string{
		`server {
  address = "localhost:0"
  origins = ["https://example.com"]
}`,
		`request "a" {
  url    = "http://localhost"
  remain = 1
}`,
		`exports = ["a"]`,
	} {
		p, err := file.NewParserFromSource("removed.rest", []byte(src), &bytes.Buffer{})
		if err == nil && p.Root.Server != nil {
			_, err = p.Server()
		}
		if err == nil && len(p.Root.Requests) > 0 {
			_, err = p.Request(p.Root.Requests[0])
		}
		if err == nil {
			t.Errorf("expected an error for:\n%s", src)
		}
	}
}
