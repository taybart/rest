package file_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/taybart/rest"
	"github.com/taybart/rest/file"
	"github.com/taybart/rest/server"
)

func TestServerParse(t *testing.T) {
	// TODO: test all fields
	rest := parse(t, "../doc/examples/server/basic.rest", 0)
	config, err := rest.Parser.Server()
	if err != nil {
		t.Fatal(err)
	}
	if config.Addr != "localhost:18080" {
		t.Fatal("expected address localhost:18080, got", config.Addr)
	}
	if config.Response.Status != 418 {
		t.Fatal("expected response statuscode to be", 418, "got", config.Response.Status)
	}
	if string(config.Response.Body) != `` {
		t.Fatal("expected body to be empty got:", string(config.Response.Body))
	}
}

func TestServerKVAndSetupParse(t *testing.T) {
	r, err := rest.NewFile("../doc/examples/server/handler_fns.rest")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := r.Parser.Server()
	if err != nil {
		t.Fatal(err)
	}
	db, ok := srv.KV["db"].(map[string]any)
	if !ok {
		t.Fatalf("expected db map in server KV, got %#v", srv.KV)
	}
	users, ok := db["users"].(map[string]any)
	if !ok {
		t.Fatalf("expected users map in db, got %#v", db["users"])
	}
	u4, ok := users["4"].(map[string]any)
	if !ok || u4["name"] != "Frankie Muniz" {
		t.Fatalf("expected user 4 to be Frankie Muniz, got %#v", users["4"])
	}
}

func TestHandlerBrowserCache(t *testing.T) {
	for browser, want := range map[string]string{
		"":   "",
		"5m": "public, max-age=300",
		"0s": "no-cache",
		"0":  "no-cache",
	} {
		attr := ""
		if browser != "" {
			attr = "\n    browser_cache = \"" + browser + "\""
		}
		src := "server {\n  address = \"localhost:0\"\n  handler \"GET\" \"/\" {\n    cache = \"2400h\"" + attr + "\n    fn = \"return {}\"\n  }\n}\n"
		p, err := file.NewParserFromSource("cache.rest", []byte(src), &bytes.Buffer{})
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := p.Server()
		if err != nil {
			t.Fatalf("%q: %v", browser, err)
		}
		if got := cfg.Handlers[0].CacheControl; got != want {
			t.Errorf("browser_cache %q: CacheControl %q, want %q", browser, got, want)
		}
	}
}

func TestHandlerCacheValidation(t *testing.T) {
	cases := []struct{ handler, want string }{
		{`handler "GET" "/" { cache = "soon"; fn = "return {}" }`, "cache must be a duration"},
		{`handler "POST" "/" { cache = "1m"; fn = "return {}" }`, "only works for GET"},
		{`handler "GET" "/" { cache = "1m"; response { status = 200 } }`, "needs fn or page"},
		{`handler "GET" "/" { cache = "1m"; stateful = true; fn = "return {}" }`, "stateful"},
		{`handler "GET" "/" { vary = ["Accept"]; fn = "return {}" }`, "vary needs cache"},
		{`handler "GET" "/" { browser_cache = "1m"; fn = "return {}" }`, "browser_cache needs cache"},
		{`handler "GET" "/" { cache = "1m"; browser_cache = "1d"; fn = "return {}" }`, "browser_cache must be a duration"},
		{`handler "GET" "/" { stale = "1h"; fn = "return {}" }`, "stale needs cache"},
		{`handler "GET" "/" { cache = "1m"; stale = "1d"; fn = "return {}" }`, "stale must be a duration"},
		{`handler "GET" "/" { cache = "1m"; stale = "0s"; fn = "return {}" }`, "stale must be a duration"},
		{`handler "GET" "/" { cache = "90s"; vary = ["Accept"]; fn = "return {}" }`, ""},
	}
	for _, c := range cases {
		handler := strings.Replace(c.handler, "{ ", "{\n", 1)
		handler = strings.TrimSuffix(handler, " }") + "\n}"
		src := "server {\n  address = \"localhost:0\"\n  " + strings.ReplaceAll(handler, "; ", "\n") + "\n}\n"
		p, err := file.NewParserFromSource("cache.rest", []byte(src), &bytes.Buffer{})
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := p.Server()
		if c.want == "" {
			if err != nil || cfg.Handlers[0].CacheTTL != 90*time.Second {
				t.Errorf("%s: %v %v", c.handler, err, cfg.Handlers)
			}
		} else if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.handler, err, c.want)
		}
	}
}

func TestServerLog(t *testing.T) {
	src := `server {
  address = "localhost:0"
  log {
    headers = ["User-Agent", "Referer"]
    static  = true
  }
}
`
	p, err := file.NewParserFromSource("log.rest", []byte(src), &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := p.Server()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Log == nil || !cfg.Log.Static || strings.Join(cfg.Log.Headers, " ") != "User-Agent Referer" {
		t.Errorf("got %+v", cfg.Log)
	}
}

func TestServerLimitsParse(t *testing.T) {
	const handler = `handler "GET" "/" {
  fn    = "return {}"
  %s
}`
	parseServer := func(block string) (server.Config, error) {
		path := filepath.Join(t.TempDir(), "s.rest")
		if err := os.WriteFile(path, []byte("server {\n  address = \"localhost:0\"\n"+block+"\n}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := rest.NewFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return r.Parser.Server()
	}
	c, err := parseServer("max_body = \"1MB\"\nmax_renders = 3\n" + fmt.Sprintf(handler, "cache = \"1m\"\ncache_query = []"))
	if err != nil {
		t.Fatal(err)
	}
	// (empty isn't the same as not set)
	if q := c.Handlers[0].CacheQuery; c.MaxBody != "1MB" || c.MaxRenders != 3 || q == nil || len(q) != 0 {
		t.Errorf("got %q, %d, %#v", c.MaxBody, c.MaxRenders, q)
	}
	if c, err = parseServer(fmt.Sprintf(handler, `cache = "1m"`)); err != nil || c.Handlers[0].CacheQuery != nil {
		t.Errorf("not set: got %#v, %v", c.Handlers[0].CacheQuery, err)
	}
	for block, want := range map[string]string{
		`max_body = "lots"`:                      "max_body",
		`max_renders = -1`:                       "max_renders",
		fmt.Sprintf(handler, `cache_query = []`): "needs cache",
		fmt.Sprintf(handler, "cache = \"1m\"\ncache_query = []\nexpect {\n query = { page = is.int }\n}"): "expect.query.page",
	} {
		if _, err := parseServer(block); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", block, err, want)
		}
	}
}
