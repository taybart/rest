package file_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/taybart/rest"
	"github.com/taybart/rest/file"
	"github.com/taybart/rest/request"
)

func TestTryExportsArrayAndTypes(t *testing.T) {
	tmpDir := t.TempDir()
	filename := filepath.Join(tmpDir, "exports.rest")
	content := `request "restart" {
  url = "http://localhost:18080/restart"
  method = "POST"
  body = {
    dir = try_exports("dir", "/default/dir")
    args = try_exports("args", [])
  }
}
`
	if err := os.WriteFile(filename, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	r, err := rest.NewFile(filename)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Default values (empty array)
	req, err := r.Request("restart")
	if err != nil {
		t.Fatal(err)
	}
	if req.Body != `{"args":[],"dir":"/default/dir"}` {
		t.Fatalf("unexpected default body: %s", req.Body)
	}

	// 2. With exported array
	r.Parser.AddExportsCtx(map[string]any{
		"dir":  "/custom/dir",
		"args": []any{"one", "two"},
	})
	req, err = r.Request("restart")
	if err != nil {
		t.Fatal(err)
	}
	if req.Body != `{"args":["one","two"],"dir":"/custom/dir"}` {
		t.Fatalf("unexpected exported body: %s", req.Body)
	}
}

func TestJWTFunctionsAndExpectParse(t *testing.T) {
	tmpDir := t.TempDir()
	filename := filepath.Join(tmpDir, "jwt.rest")
	content := `locals {
  token = jwt::sign({ sub = "user-42", role = "admin" }, "my-secret")
}

request "admin" {
  url          = "http://localhost:18080/users/${jwt::dec(locals.token).sub}"
  bearer_token = locals.token
  body = {
    role = jwt::dec(locals.token).role
  }
  expect {
    status = 200
    body = {
      token = is.jwt
    }
  }
  after = [
    lib.expected,
    lib.inspect_jwt,
  ]
}
`
	if err := os.WriteFile(filename, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	r, err := rest.NewFile(filename)
	if err != nil {
		t.Fatal(err)
	}

	req, err := r.Request("admin")
	if err != nil {
		t.Fatal(err)
	}
	if req.URL != "http://localhost:18080/users/user-42" {
		t.Fatalf("unexpected url: %s", req.URL)
	}
	if req.Body != `{"role":"admin"}` {
		t.Fatalf("unexpected body: %s", req.Body)
	}
	if err := request.MatchExpectedBody(req.Expect.Body, `{"token":"`+req.BearerToken+`"}`, request.BodyOptions{}); err != nil {
		t.Fatalf("expected is.jwt matcher to pass, got: %v", err)
	}
	if err := request.MatchExpectedBody(req.Expect.Body, `{"token":"not-a-jwt"}`, request.BodyOptions{}); err == nil {
		t.Fatal("expected is.jwt matcher to fail on invalid jwt")
	}
}

func TestEnvDefault(t *testing.T) {
	t.Setenv("REST_TEST_ENV_SET", "from-env")
	t.Setenv("REST_TEST_ENV_EMPTY", "")
	tmpDir := t.TempDir()
	filename := filepath.Join(tmpDir, "env.rest")
	content := `request "env" {
  url = "http://localhost:18080/env"
  method = "GET"
  headers = {
    "x-set"      = env("REST_TEST_ENV_SET", "fallback")
    "x-empty"    = env("REST_TEST_ENV_EMPTY", "fallback")
    "x-unset"    = env("REST_TEST_ENV_UNSET", "fallback")
    "x-no-default" = env("REST_TEST_ENV_SET")
  }
}
`
	if err := os.WriteFile(filename, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	r, err := rest.NewFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	req, err := r.Request("env")
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]string{
		"x-set":        "from-env",
		"x-empty":      "fallback",
		"x-unset":      "fallback",
		"x-no-default": "from-env",
	}
	for k, v := range expected {
		if req.Headers[k] != v {
			t.Fatalf("header %s: expected %q, got %q", k, v, req.Headers[k])
		}
	}
}

func TestReadExpandsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(home, "body.txt"), []byte("from home"), 0644); err != nil {
		t.Fatal(err)
	}
	dir := writeFiles(t, map[string]string{"main.rest": `
request "r" {
  url  = "http://x/"
  method = "POST"
  body = read("~/body.txt")
}
`})
	r, err := rest.NewFile(filepath.Join(dir, "main.rest"))
	if err != nil {
		t.Fatal(err)
	}
	req, err := r.Request("r")
	if err != nil {
		t.Fatal(err)
	}
	if got := req.Body; got != "from home" {
		t.Errorf("expected body %q, got %q", "from home", got)
	}
}

func TestJWTEncDeprecated(t *testing.T) {
	src := `
request "a" {
  url = "http://localhost"
  bearer_token = jwt_enc({sub = "1"}, "secret")
}
`
	var out bytes.Buffer
	if _, err := file.NewParserFromSource("jwt.rest", []byte(src), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Warning: jwt_enc is deprecated") {
		t.Errorf("expected a jwt_enc warning, got:\n%s", out.String())
	}
}

// the old encoding function names (before their namespaces) still work, w/
// a warning naming the new one
func TestEncodingFuncsDeprecated(t *testing.T) {
	src := `
locals {
  a = json_enc({ x = 1 })
  b = json_dec("{\"x\": 1}")
  c = b64_enc("hi")
  d = b64_dec("aGk=")
  e = jwt_dec(jwt_sign({ sub = "1" }, "secret")).sub
  f = json::enc({ x = 1 })
  g = b64::dec(b64::enc("hi"))
  h = jwt::dec(jwt::sign({ sub = "1" }, "secret")).sub
  i = json::dec("{\"x\": 1}").x
}
request "a" {
  url = "http://localhost/${locals.e}"
}
`
	var out bytes.Buffer
	p, err := file.NewParserFromSource("enc.rest", []byte(src), &out)
	if err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if p.Locals["g"].AsString() != "hi" || p.Locals["d"].AsString() != "hi" {
		t.Errorf("b64 round trip: got %q / %q", p.Locals["g"].AsString(), p.Locals["d"].AsString())
	}
	for _, old := range []string{"json_enc", "json_dec", "b64_enc", "b64_dec", "jwt_dec", "jwt_sign"} {
		if strings.Count(got, "Warning: "+old+" is deprecated") != 1 {
			t.Errorf("expected one warning for %s, got:\n%s", old, got)
		}
	}
	for _, name := range []string{"json::", "b64::", "jwt::"} {
		if strings.Contains(got, "Warning: "+name) {
			t.Errorf("warned about %s, got:\n%s", name, got)
		}
	}
}

// lua::enc and tmpl's `lua` make lua (and midnight) literals from HCL values,
// and tmpl takes any values (not only strings)
func TestLuaEncode(t *testing.T) {
	src := `
locals {
  pages = [
    { path = "/", title = "It's \"home\"" },
    { path = "/docs", title = "Docs", tags = ["a", "b"], n = 2 },
  ]
  enc   = lua::enc(locals.pages)
  none  = lua::enc(null)
  page  = tmpl("{{.p.title}} at {{.p.path}}: {{lua .p}} of {{lua .all}}", { p = locals.pages[1], all = 2 })
  plain = tmpl("hi {{.name}}", { name = "you" })
}
request "a" {
  url = "http://localhost/"
}
`
	var out bytes.Buffer
	p, err := file.NewParserFromSource("lua.rest", []byte(src), &out)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for name, want := range map[string]string{
		"enc":   `{ { path = '/', title = 'It\'s "home"' }, { n = 2, path = '/docs', tags = { 'a', 'b' }, title = 'Docs' } }`,
		"none":  `nil`,
		"page":  `Docs at /docs: { n = 2, path = '/docs', tags = { 'a', 'b' }, title = 'Docs' } of 2`,
		"plain": `hi you`,
	} {
		if got := p.Locals[name].AsString(); got != want {
			t.Errorf("%s:\n  got  %s\n  want %s", name, got, want)
		}
	}
}
