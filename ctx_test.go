package rest_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/taybart/rest"
	"github.com/taybart/rest/server"
)

// an api that responds w/ the path (and the bearer token)
func echoAPI(t *testing.T) string {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s %s", r.URL.Path, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}

func parseSource(t *testing.T, src string) *rest.Rest {
	t.Helper()
	r, err := rest.NewSource("ctx.rest", []byte(src), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// a client's ctx lasts for the whole run, and exports is the same thing
func TestCtxBetweenRequests(t *testing.T) {
	api := echoAPI(t)
	r := parseSource(t, fmt.Sprintf(`
request "new" {
  url   = "%[1]s/a"
  after = <<-MN
    rest.ctx.token = 'tok'
    rest.exports.old = 'x'
    assert(rest.exports == rest.ctx && rest.ctx.old == 'x')
  MN
}
request "replaced" {
  url   = "%[1]s/b"
  after = <<-MN
    rest.exports = { id = 7, f = () -> {} }
    assert(rest.ctx.id == 7)
  MN
}
request "use" {
  url          = "%[1]s/${ctx.token}/${exports.old}/${ctx.id}/${ctx::try("f", "none")}"
  bearer_token = exports::try("token", "none")
  after        = "print(rest.res.body)"
}`, api))
	out := &bytes.Buffer{}
	if err := r.RunFileTo(out, false); err != nil {
		t.Fatal(err)
	}
	if want := "/tok/x/7/none tok"; !strings.Contains(out.String(), want) {
		t.Errorf("expected %q in:\n%s", want, out)
	}
}

func TestCtxInTest(t *testing.T) {
	const src = `
request "use" {
  url   = "%s/${ctx.id}"
  after = "print(rest.res.body)"
}
test "seeded" {
  order = ["use"]
  %s
}`
	api := echoAPI(t)
	for _, attr := range []string{`ctx = { id = "a" }`, `exports = { id = "a" }`} {
		out := &bytes.Buffer{}
		if err := parseSource(t, fmt.Sprintf(src, api, attr)).RunTestsTo(out, ""); err != nil || !strings.Contains(out.String(), "/a ") {
			t.Errorf("%s: %v\n%s", attr, err, out)
		}
	}
	out := &bytes.Buffer{}
	both := "ctx = { id = 1 }\n  exports = { id = 2 }"
	if err := parseSource(t, fmt.Sprintf(src, api, both)).RunTestsTo(out, ""); err == nil || !strings.Contains(out.String(), "use one") {
		t.Errorf("expected an error for ctx and exports: %v\n%s", err, out)
	}
}

// a server's ctx is one request's: shared by its middleware, handler, and
// request blocks
func TestCtxOnServer(t *testing.T) {
	api := echoAPI(t)
	r := parseSource(t, fmt.Sprintf(`
request "use" {
  skip  = true
  url   = "%s/${ctx.user}"
  after = "rest.ctx.seen = rest.res.body"
}
request "returns cycle" {
  skip  = true
  url   = "%s/x"
  after = "local t = {}; t.t = t; return t"
}
server {
  address = ":0"
  middleware "auth" {
    fn = <<-MN
      rest.ctx.shout = s -> s:upper()
      rest.ctx.user = rest.req:query('user')
    MN
  }
  handler "GET" "/use" {
    middleware = ["auth"]
    fn = <<-MN
      rest.request('use')
      -- the request didn't touch what isn't data
      return { status = 200, body = rest.ctx.shout(rest.ctx.seen) }
    MN
  }
  handler "GET" "/user" {
    middleware = ["auth"]
    stateful   = true
    fn = <<-MN
      return { status = 200, headers = { ['X-Midnight-State'] = rest.state }, body = rest.ctx.user || 'nobody' }
    MN
  }
  handler "GET" "/cycle" {
    fn = <<-MN
      local t = {}
      t.t = t
      rest.ctx.user = t
      local ok, err = pcall(rest.request, 'use')
      return { status = 200, body = tostring(err) }
    MN
  }
  handler "GET" "/returns-cycle" {
    fn = <<-MN
      local res, err = rest.request('returns cycle')
      return { status = 200, body = tostring(err) }
    MN
  }
}`, api, api))
	s, err := r.Server()
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s.Router)
	t.Cleanup(ts.Close)

	if _, body, _ := get(t, ts.URL+"/use?user=amy"); body != "/AMY " {
		t.Errorf("use: got %q", body)
	}
	_, body, h := get(t, ts.URL+"/user?user=amy")
	if body != "amy" {
		t.Errorf("user: got %q", body)
	}
	// the same state, logged out
	if _, body, _ = get(t, ts.URL+"/user", server.StateHeader, h.Get(server.StateHeader)); body != "nobody" {
		t.Errorf("the last request's user is still in ctx: %q", body)
	}
	if _, body, _ = get(t, ts.URL+"/cycle"); !strings.Contains(body, "rest.ctx.user contains itself") {
		t.Errorf("cycle: got %q", body)
	}
	if _, body, _ = get(t, ts.URL+"/returns-cycle"); !strings.Contains(body, "returned a table that contains itself") {
		t.Errorf("returns cycle: got %q", body)
	}
}
