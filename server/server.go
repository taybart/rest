// Package server provides a simple http server for handling/dumping requests
package server

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/rs/cors"
	"github.com/taybart/log"
	lua "github.com/taybart/midnight"
	"github.com/taybart/midnight/pages"
	restlua "github.com/taybart/rest/lua"
)

const (
	httpTimeout = 15 * time.Second
)

type Response struct {
	Status  int               `json:"status" hcl:"status"`
	Headers map[string]string `json:"headers" hcl:"headers,optional"`
	Cookies []*http.Cookie    `json:"-"`
	Body    json.RawMessage   `json:"body"`
	BodyHCL hcl.Expression    `hcl:"body,optional"`
	// sent is set if it was already sent, in parts (see page.go and stale.go)
	sent bool
}
type Middleware struct {
	Name string `json:"name" hcl:"name,label"`
	Fn   string `json:"fn" hcl:"fn"`
	Lang string `json:"-"`
}

type Handler struct {
	Method     string   `json:"method" hcl:"method,label"`
	Path       string   `json:"path" hcl:"path,label"`
	Middleware []string `json:"middleware" hcl:"middleware,optional"`
	Fn         string   `json:"fn" hcl:"fn,optional"`
	// proxy = "target" lands in ProxyHCL and is moved into Proxy by the
	// parser; a proxy { } block decodes straight into Proxy
	ProxyHCL hcl.Expression `json:"-" hcl:"proxy,optional"`
	Proxy    *Proxy         `json:"proxy,omitempty" hcl:"proxy,block"`
	// ws = true (echo) or a script lands in WSHCL, and is moved into WS and
	// WSFn (the script, see ws.go) by the parser
	WSHCL hcl.Expression `json:"-" hcl:"ws,optional"`
	WS    bool           `json:"ws"`
	WSFn  string         `json:"ws_fn,omitempty"`
	// Stateful keeps the lua state between requests (see state.go).
	Stateful bool `json:"stateful" hcl:"stateful,optional"`
	// Page is like Fn, but returns a markup element that's served as an
	// interactive page (see page.go).
	Page string `json:"page,omitempty" hcl:"page,optional"`
	// Cache keeps the handler's responses for this long (ex. "1m"), see
	// cache.go. Vary lists request headers that are part of the cache key
	// (besides the path and query).
	// BrowserCache is the Cache-Control max-age sent with cached responses
	// (default: Cache), "0s" sends no-cache. CacheControl is that header,
	// set by the parser.
	// Stale is how long after Cache a page is still shown, until a new one is
	// ready and replaces it (see stale.go).
	Cache string   `json:"cache,omitempty" hcl:"cache,optional"`
	Stale string   `json:"stale,omitempty" hcl:"stale,optional"`
	Vary  []string `json:"vary,omitempty" hcl:"vary,optional"`
	// CacheQuery are the query params that a cached handler uses: it doesn't see
	// others, and they aren't in the cache key. nil is all of them, empty is none.
	CacheQuery   []string      `json:"cache_query,omitempty" hcl:"cache_query,optional"`
	BrowserCache string        `json:"browser_cache,omitempty" hcl:"browser_cache,optional"`
	CacheTTL     time.Duration `json:"-"`
	StaleTTL     time.Duration `json:"-"`
	CacheControl string        `json:"-"`
	cache        *responseCache
	// noStream is set once a page can't be sent in parts (see renderPage)
	noStream atomic.Bool
	// set on the POST handler rest adds for a page's actions
	pageActions bool
	Response    *Response `hcl:"response,block"`
	Expect      *Expect   `json:"expect,omitempty" hcl:"expect,block"`
	Lang        string    `json:"-"`
	// export = false | ["/paths", ...]: what the static export (rest -e
	// static) writes for this handler, set by the parser from ExportHCL.
	// ExportPaths are the concrete paths of a handler w/ path params.
	ExportHCL   hcl.Expression `json:"-" hcl:"export,optional"`
	ExportPaths []string       `json:"export,omitempty"`
	NoExport    bool           `json:"-"`
}

// Log configures the request log (Quiet turns it off).
type Log struct {
	// Headers are request headers added to each line (ex. "User-Agent")
	Headers []string `json:"headers,omitempty" hcl:"headers,optional"`
	// Static logs every request for a file (from Dir, and corvid's), not only
	// the ones that fail
	Static bool `json:"static,omitempty" hcl:"static,optional"`
}

// Export configures the static export (rest -e static, see
// exports/static.go).
type Export struct {
	// Out is the output dir (default DefaultExportOut)
	Out string `json:"out,omitempty" hcl:"out,optional"`
	// BaseURL is the site's url, the scheme and host of the export's requests
	// (so rest.req.url is the real one, ex. for canonical links)
	BaseURL string `json:"base_url,omitempty" hcl:"base_url,optional"`
}

// Pack configures packing the server into one file (rest -e roost, see
// exports/pack.go).
type Pack struct {
	// Include are files to pack that it can't tell the server uses: paths,
	// folders, or globs (ex. "posts/**"). They aren't evaluated, so they have to
	// be literals
	Include []string `hcl:"include,optional"`
	// Env is a file of env vars to pack, encrypted to Recipients (age public
	// keys), and w/ a password that's asked for if Password is true. They're
	// only for packing: running the unpacked file doesn't use them
	Env        string   `hcl:"env,optional"`
	Recipients []string `hcl:"recipients,optional"`
	Password   bool     `hcl:"password,optional"`
}

// DefaultExportOut is the static export's output dir
const DefaultExportOut = "dist"

// ExportOut is the static export's output dir
func (c Config) ExportOut() string {
	if c.Export != nil && c.Export.Out != "" {
		return c.Export.Out
	}
	return DefaultExportOut
}

// Expect declares what a handler accepts. Requests that don't match get a
// 400 with {"error": "<path>: <reason>"} before the handler's fn, proxy or
// response runs (but after its middleware).
type Expect struct {
	Headers map[string]string `json:"headers,omitempty" hcl:"headers,optional"`
	Query   map[string]string `json:"query,omitempty" hcl:"query,optional"`
	Path    map[string]string `json:"path,omitempty" hcl:"path,optional"`
	// Additional allows body fields (at any depth) that aren't listed in body.
	Additional bool           `json:"additional,omitempty" hcl:"additional,optional"`
	Body       string         `json:"body,omitempty"`
	BodyHCL    hcl.Expression `json:"-" hcl:"body,optional"`
}

type Server struct {
	Server *http.Server
	Router *http.ServeMux
	Config Config
	kvMu   sync.RWMutex
	kvOnce sync.Once
	kv     map[string]any
	// what setup set in rest.ctx (read only after kvOnce)
	setupCtx map[string]any
	// why setup failed (see SetupErr)
	setupErr error
	// lua states of stateful handlers (set up by Routes)
	states *pages.StateStore
	// has an item for each request running lua (max_renders), nil without a limit
	renders chan struct{}
	// websocket connections, by topic (see ws.go)
	ws wsHub
	// dev mode (see dev.go), nil without it
	dev *devMode
	// corvid = true (see corvid.go): its import map, and the paths it's at
	corvidMap   map[string]string
	corvidPaths []string
}

type Config struct {
	// the site's name: used for exports (systemd unit, openapi title) and
	// log lines
	Name     string         `json:"name,omitempty" hcl:"name,optional"`
	Addr     string         `hcl:"address"`
	Dir      string         `hcl:"directory,optional"`
	ProxyHCL hcl.Expression `json:"-" hcl:"proxy,optional"`
	Proxy    *Proxy         `json:"proxy,omitempty" hcl:"proxy,block"`
	Quiet    bool           `hcl:"quiet,optional"`
	Log      *Log           `json:"log,omitempty" hcl:"log,block"`
	// limits for stateful handlers (see state.go): the max number of states
	// (default 1000) and how long unused ones are kept (ex. "10m", default
	// 30m)
	MaxStates int    `json:"max_states,omitempty" hcl:"max_states,optional"`
	StateTTL  string `json:"state_ttl,omitempty" hcl:"state_ttl,optional"`
	// MaxRenders is how many requests can run lua at once (0 is no limit), see
	// limits.go
	MaxRenders int `json:"max_renders,omitempty" hcl:"max_renders,optional"`
	// MaxBody is the biggest request body that's read (ex. "50MB", default
	// "10MB", "0" is no limit), see limits.go
	MaxBody  string    `json:"max_body,omitempty" hcl:"max_body,optional"`
	Response *Response `hcl:"response,block"`
	Cors     bool      `hcl:"cors,optional"`
	TLS      string    `hcl:"tls,optional"`
	// serve https with this machine's tailscale cert (needs the tailscale cli)
	Tailscale   bool           `hcl:"tailscale,optional"`
	Setup       string         `hcl:"setup,optional"`
	KV          map[string]any `json:"-"`
	KVHCL       hcl.Expression `hcl:"kv,optional"`
	Middlewares []*Middleware  `hcl:"middleware,block"`
	Handlers    []*Handler     `hcl:"handler,block"`
	Jobs        []*Job         `json:"jobs,omitempty" hcl:"job,block"`
	SPA         bool           `hcl:"spa,optional"`
	// Listing lists the files of folders without an index.html (see files.go)
	Listing bool `json:"listing,omitempty" hcl:"listing,optional"`
	// Corvid serves the corvid js library, and adds an import map for it to
	// pages (see corvid.go)
	Corvid bool    `json:"corvid,omitempty" hcl:"corvid,optional"`
	Export *Export `json:"export,omitempty" hcl:"export,block"`
	Pack   *Pack   `json:"-" hcl:"pack,block"`
	// Dev is dev mode (see dev.go), DevSources the files a change to
	// restarts it (the rest file, imports, read()'s)
	Dev        bool     `json:"-"`
	DevSources []string `json:"-"`
	// DevIgnore are dirs whose changes dev mode ignores (the static export's
	// output, so an export doesn't reload pages)
	DevIgnore []string `json:"-"`
	// set by the parser
	SetupLang string
	// runs the file's request blocks (rest.request in lua)
	Requester restlua.Requester `json:"-"`
}

// New makes a server. It's a pointer because its routes are bound to it:
// handlers use its kv, setup ctx, and states, so a copy wouldn't see them.
func New(c Config) *Server {
	// every request requires its scripts' modules in a new state: check their
	// files at most once a second (edits are still seen right away, ~1s)
	lua.StatCacheTTL = time.Second

	s := &Server{
		Router: http.NewServeMux(),
		Config: c,
	}
	if c.Dev {
		// (a reload right after a save has to see it)
		lua.StatCacheTTL = 0
		s.dev = newDevMode(c)
	}

	server := &http.Server{
		Addr:         c.Addr,
		WriteTimeout: httpTimeout,
		ReadTimeout:  httpTimeout,
		// keep-alive connections (without it, the read timeout): longer than a
		// proxy's (ex. nginx's 60s), so it never reuses one rest just closed
		IdleTimeout: 75 * time.Second,
	}
	// weird thing: pass server in for shutdown route
	s.Routes(server)
	server.Handler = s.Router
	if c.Cors {
		server.Handler = cors.AllowAll().Handler(s.Router)
	}
	s.Server = server
	return s
}

// logPrefix is "<name>: " for named servers
func (s *Server) logPrefix() string {
	if s.Config.Name == "" {
		return ""
	}
	return s.Config.Name + ": "
}

// listen binds the configured address. The returned addr is what was asked for
// with the port that was actually bound, since port 0 lets the os pick one
func (s *Server) listen() (ln net.Listener, addr string, err error) {
	host, _, err := net.SplitHostPort(s.Config.Addr)
	if err != nil {
		return nil, "", err
	}
	ln, err = net.Listen("tcp", s.Config.Addr)
	if err != nil {
		return nil, "", err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	return ln, net.JoinHostPort(host, strconv.Itoa(port)), nil
}

// SetupErr is the setup script's error. Serve returns it instead of starting,
// anything that uses Router without Serve has to check it. It's nil in dev
// mode, which only logs the error.
func (s *Server) SetupErr() error {
	return s.setupErr
}

func (s *Server) Serve() error {
	if s.setupErr != nil {
		return s.setupErr
	}
	if s.dev != nil {
		go s.dev.listen()
	}
	if s.Config.Tailscale {
		return s.serveTailscale()
	}
	ln, addr, err := s.listen()
	if err != nil {
		return err
	}
	defer ln.Close()
	if !s.Config.Quiet {
		log.Infof("%slistening to %s...\n", s.logPrefix(), addr)
	}
	defer s.startJobs()()
	if s.Config.TLS != "" {
		crt := fmt.Sprintf("%s.crt", s.Config.TLS)
		key := fmt.Sprintf("%s.key", s.Config.TLS)
		if err := s.Server.ServeTLS(ln, crt, key); err != nil {
			if !errors.Is(err, http.ErrServerClosed) {
				return err
			}
		}
		return nil
	}
	if err := s.Server.Serve(ln); err != nil {
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	return nil
}

func (s *Server) serveTailscale() error {
	if s.Config.TLS != "" {
		return errors.New("tls and tailscale can't be used together")
	}
	ts, err := newTailscaleCert()
	if err != nil {
		return err
	}
	ln, addr, err := s.listen()
	if err != nil {
		return err
	}
	defer ln.Close()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
		log.Warnf("%slistening on %s, other tailnet devices can't reach it (use -a :%s)\n", s.logPrefix(), host, port)
	}
	if !s.Config.Quiet {
		log.Infof("%slistening to https://%s:%s...\n", s.logPrefix(), ts.Domain, port)
	}
	defer s.startJobs()()
	s.Server.TLSConfig = &tls.Config{GetCertificate: ts.GetCertificate}
	if err := s.Server.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (s *Server) MustParseURL(in string) *url.URL {
	u, err := url.Parse(in)
	if err != nil || u.Host == "" {
		u, err = url.Parse("http://" + in)
		if err != nil {
			log.Fatalf("could not proxy url: %s, error: %v", in, err)
		}
	}
	return u
}

func (s *Server) WriteConfigResponse(w http.ResponseWriter) error {

	if s.Config.Response != nil {
		for k, v := range s.Config.Response.Headers {
			w.Header().Add(k, v)
		}
	}

	status := http.StatusOK
	body := `{"status": "ok"}`
	// overrides
	if res := s.Config.Response; res != nil {
		if res.Status != 0 {
			status = res.Status
		}
		if len(res.Body) != 0 {
			body = string(res.Body)
		}
	}
	w.WriteHeader(status)
	fmt.Fprint(w, body)
	return nil
}
func (s *Server) WriteResponseWithDefault(w http.ResponseWriter, res Response) error {

	if s.Config.Response != nil {
		for k, v := range s.Config.Response.Headers {
			w.Header().Add(k, v)
		}
	} else {
		for k, v := range res.Headers {
			w.Header().Add(k, v)
		}
	}

	status := res.Status
	body := res.Body
	if cres := s.Config.Response; cres != nil {
		if cres.Status != 0 {
			status = cres.Status
		}
		if len(cres.Body) != 0 {
			body = cres.Body
		}
	}
	w.WriteHeader(status)
	fmt.Fprint(w, string(body))
	return nil
}
