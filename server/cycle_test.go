package server_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/taybart/rest/server"
)

// A table that contains itself is an error for the request that made it.
// Copying one overflowed the stack, which took the whole server down.
func TestTablesThatContainThemselves(t *testing.T) {
	scripts := map[string]struct{ fn, want string }{
		"/kv":       {`local t = {}; t.list = { t }; kv.set("t", t); return "set"`, `kv.set: the value for "t" contains itself`},
		"/sign":     {`local t = {}; t.t = t; return jwt.sign(t, "secret")`, "jwt.sign: the claims table contains itself"},
		"/opts":     {`local t = {}; t.t = t; return jwt.sign({}, "secret", t)`, "jwt: the options table contains itself"},
		"/copy":     {`local t = {}; t.t = t; return tostring(copy(t))`, "false"},
		"/json":     {`local t = {}; t.t = t; return json.encode(t)`, "circular reference"},
		"/inspect":  {`local t = {}; t.t = t; return inspect(t)`, "<table 1>"},
		"/response": {`local t = {}; t.t = t; return { status = 200, body = t }`, ""},
		// the same table twice isn't a cycle
		"/shared": {`local s = { n = 1 }; kv.set("s", { a = s, b = s }); local r = kv.get("s"); return tostring(r.a.n + r.b.n)`, "2"},
		"/after":  {`return tostring(kv.get("t"))`, "nil"},
	}
	var handlers []*server.Handler
	for path, s := range scripts {
		handlers = append(handlers, &server.Handler{Method: "GET", Path: path, Fn: `
			local ok, v = pcall(function() ` + s.fn + ` end)
			if type(v) == "table" then return v end
			return { status = 200, body = tostring(v) }
		`})
	}
	ts := newServer(server.Config{Quiet: true, Handlers: handlers})
	defer ts.Close()

	for _, path := range []string{"/kv", "/sign", "/opts", "/copy", "/json", "/inspect", "/response", "/shared", "/after"} {
		res, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if want := scripts[path].want; !strings.Contains(string(body), want) {
			t.Errorf("%s: got %d %q, want %q", path, res.StatusCode, body, want)
		}
	}
}
