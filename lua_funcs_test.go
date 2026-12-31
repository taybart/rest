package rest_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	lua "github.com/taybart/midnight"
	"github.com/taybart/rest"
	restlua "github.com/taybart/rest/lua"
)

// Go functions are in every kind of script a server runs.
func TestServerLuaFuncs(t *testing.T) {
	restlua.LuaFuncs("test.app", map[string]lua.LGFunction{
		"hi": func(l *lua.LState) int {
			if err := restlua.Context(l).Err(); err != nil {
				l.RaiseError("%s", err)
			}
			l.Push(lua.LString("hi " + l.CheckString(1)))
			return 1
		},
	})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, "upstream")
	}))
	defer up.Close()

	file := filepath.Join(t.TempDir(), "server.rest")
	if err := os.WriteFile(file, []byte(`
request "up" {
  url   = "`+up.URL+`"
  after = <<MN
    return { said = require('test.app').hi(rest.res.body) }
  MN
}
server {
  address = "localhost:0"
  quiet   = true
  setup = <<MN
    kv.set("setup", require('test.app').hi('setup'))
  MN
  middleware "mw" {
    fn = <<MN
      rest.ctx.mw = require('test.app').hi('middleware')
    MN
  }
  handler "GET" "/fn" {
    middleware = ["mw"]
    fn = <<MN
      local app = require('test.app')
      local body = "{kv.get("setup")}, {rest.ctx.mw}, {app.hi('handler')}, {rest.request('up').said}"
      return { status = 200, body = body }
    MN
  }
  handler "GET" "/ws" {
    ws = <<MN
      return { status = 403, body = require('test.app').hi('ws') }
    MN
  }
  handler "GET" "/page" {
    page = <<MN
      return <p>{require('test.app').hi('page')}</p>
    MN
  }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := rest.NewFile(file)
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.Server()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetupErr(); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Router)
	defer ts.Close()
	req, _ := http.NewRequest("GET", ts.URL+"/ws", nil)
	for k, v := range map[string]string{
		"Connection": "Upgrade", "Upgrade": "websocket",
		"Sec-WebSocket-Version": "13", "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ==",
	} {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if body, _ := io.ReadAll(res.Body); res.StatusCode != 403 || !strings.Contains(string(body), "hi ws") {
		t.Errorf("ws: got %d %q", res.StatusCode, body)
	}
	for path, want := range map[string]string{
		"/fn":   "hi setup, hi middleware, hi handler, hi upstream",
		"/page": "hi page",
	} {
		w := httptest.NewRecorder()
		s.Router.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: got %d %q, want %q", path, w.Code, w.Body.String(), want)
		}
	}
}
