package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httputil"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/taybart/log"
	"github.com/taybart/midnight/pages"
	"github.com/taybart/rest/pack"
)

func (s *Server) Routes(server *http.Server) {
	if err := s.initKV(); err != nil {
		err = fmt.Errorf("%ssetup: %w", s.logPrefix(), err)
		if s.dev != nil {
			// (stay up while the script is being edited)
			log.Error(err)
		} else {
			s.setupErr = err
		}
	}
	var ttl time.Duration
	if s.Config.StateTTL != "" {
		var err error
		if ttl, err = time.ParseDuration(s.Config.StateTTL); err != nil {
			panic(fmt.Errorf("invalid state_ttl %q: %w", s.Config.StateTTL, err))
		}
	}
	if s.Config.MaxRenders > 0 {
		s.renders = make(chan struct{}, s.Config.MaxRenders)
	}
	s.states = pages.NewStateStore(s.Config.MaxStates, ttl)
	if s.dev != nil {
		s.dev.routes(s.Router)
	}
	if s.Config.Corvid {
		if err := s.corvidRoutes(); err != nil && s.setupErr == nil {
			s.setupErr = err
		}
	}

	// a directory (or else a server-level proxy) serves anything the handlers
	// don't match
	var fallback http.HandlerFunc
	if s.Config.Dir != "" {
		fallback = s.loggedStatic(gzipHandler(s.HandleDir()))
	} else if s.Config.Proxy != nil {
		fallback = s.logged(s.ProxyHandler(s.Config.Proxy))
	}
	if len(s.Config.Handlers) > 0 || len(s.Config.Jobs) > 0 {
		s.registerHandlerFns(fallback)
		return
	}
	if fallback != nil {
		s.Router.HandleFunc("/", fallback)
		return
	}
	// The built in routes are only for a bare (mock) server: a server with
	// handlers, jobs, a directory, or a proxy is a real site, and anyone could stop
	// it with __quit__. (POST only, so a link preview or a prefetch can't.)
	s.Router.HandleFunc("POST /__quit__", s.HandleQuit(server))
	s.Router.HandleFunc("/__ws__", s.HandleWSEcho("*"))
	s.Router.HandleFunc("/__echo__", s.logged(gzipHandler(s.limitBody(s.HandleEcho()))))
	s.Router.HandleFunc("/", s.logged(gzipHandler(s.limitBody(s.HandleRoot()))))
}

// logged logs fn's requests, unless the server is quiet.
func (s *Server) logged(fn http.HandlerFunc) http.HandlerFunc {
	return s.loggedWith(nil, fn)
}

// loggedStatic is logged for files: only the requests that fail (ex. a 404),
// unless the log block has static = true.
func (s *Server) loggedStatic(fn http.HandlerFunc) http.HandlerFunc {
	if s.Config.Log != nil && s.Config.Log.Static {
		return s.logged(fn)
	}
	return s.loggedWith(func(_ *http.Request, status int) bool { return status < 400 }, fn)
}

func (s *Server) loggedWith(skip func(*http.Request, int) bool, fn http.HandlerFunc) http.HandlerFunc {
	if s.Config.Quiet {
		return fn
	}
	opts := log.MiddlewareOptions{Skip: skip}
	if s.Config.Log != nil {
		opts.Headers = s.Config.Log.Headers
	}
	return log.MiddlewareWith(opts, fn)
}

// handlerPattern builds a ServeMux pattern. Including the method lets
// handlers share a path ("GET /x" and "POST /x"); "*" matches any method.
func handlerPattern(h *Handler) string {
	if h.Method == "*" || h.Method == "" {
		return h.Path
	}
	return strings.ToUpper(h.Method) + " " + h.Path
}

func (s *Server) registerHandlerFns(fallback http.HandlerFunc) {
	if err := checkPages(s.Config.Handlers); err != nil {
		panic(err) // like ServeMux's panics for conflicting patterns
	}
	rootRegistered := false
	for _, handler := range s.Config.Handlers {
		if handler.CacheTTL > 0 && s.dev == nil { // (dev mode doesn't cache)
			handler.cache = newResponseCache(handler.CacheTTL, handler.StaleTTL)
		}
		pattern := handlerPattern(handler)
		if pattern == "/" {
			rootRegistered = true
		}
		if !s.Config.Quiet {
			log.Infof("registering handler %s%s%s\n", log.Blue, pattern, log.Reset)
		}
		switch {
		case handler.WS:
			s.Router.HandleFunc(pattern, s.limitBody(s.HandleWS(handler)))
		default:
			serve := s.CustomHandlerFn(handler)
			if handler.readsBody() {
				serve = s.limitBody(serve)
			}
			s.Router.HandleFunc(pattern, s.logged(gzipHandler(serve)))
		}
		if handler.Page != "" {
			actions := pageActionsHandler(handler)
			if !s.Config.Quiet {
				log.Infof("registering page actions %s%s%s\n", log.Blue, handlerPattern(actions), log.Reset)
			}
			s.Router.HandleFunc(handlerPattern(actions), s.logged(gzipHandler(s.limitBody(s.CustomHandlerFn(actions)))))
		}
	}
	if rootRegistered {
		return
	}
	if fallback != nil {
		s.Router.HandleFunc("/", fallback)
		return
	}
	// catch all with s.Config.Response as default if specified
	s.Router.HandleFunc("/", s.logged(func(w http.ResponseWriter, r *http.Request) {
		s.WriteResponseWithDefault(w, Response{Status: http.StatusNotFound})
	}))
}

// CustomHandlerFn serves a handler block. Method matching is done by the
// router pattern (see handlerPattern).
func (s *Server) CustomHandlerFn(handler *Handler) http.HandlerFunc {
	var proxy http.HandlerFunc
	if handler.Proxy != nil {
		proxy = s.ProxyHandler(handler.Proxy)
	}

	return func(w http.ResponseWriter, r *http.Request) {
		if len(handler.Middleware) > 0 || handler.Fn != "" || handler.Page != "" {
			// validation runs inside the pipeline, after middleware
			res, handled, err := s.RunLuaPipeline(handler, r, w)
			if err != nil {
				s.scriptFailed(w, r, err)
				return
			}
			if handled {
				if res.sent {
					return
				}
				if s.dev != nil {
					res = s.dev.inject(res)
				}
				writeHandlerResponse(w, res)
				return
			}
		} else if err := ValidateRequest(handler.Expect, r); err != nil {
			log.Warnf("%s %s: %v\n", r.Method, r.URL.Path, err)
			res, ok := tooLarge(err)
			if !ok {
				res = validationResponse(err)
			}
			writeHandlerResponse(w, res)
			return
		}
		if proxy != nil {
			proxy(w, r)
			return
		}
		if handler.Response != nil {
			s.WriteResponseWithDefault(w, *handler.Response)
			return
		}
		s.WriteResponseWithDefault(w, Response{Status: http.StatusNotFound})
	}
}

func writeHandlerResponse(w http.ResponseWriter, res Response) {
	for k, v := range res.Headers {
		w.Header().Add(k, v)
	}
	for _, c := range res.Cookies {
		http.SetCookie(w, c)
	}
	// (the body's complete: with its length, gzipHandler skips small ones)
	if w.Header().Get("Content-Length") == "" && w.Header().Get("Content-Encoding") == "" {
		w.Header().Set("Content-Length", strconv.Itoa(len(res.Body)))
	}
	w.WriteHeader(res.Status)
	w.Write(res.Body)
}

func (s *Server) HandleQuit(server *http.Server) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		log.Warn("got signal on __quit__, stopping...")
		w.WriteHeader(http.StatusOK)

		go func() {
			time.Sleep(500 * time.Millisecond)
			server.Shutdown(context.Background())
		}()
	}
}

func (s *Server) HandleDir() http.HandlerFunc {
	var root http.FileSystem
	if packed, ok := pack.Dir(s.Config.Dir); ok {
		// only the packed server's: the working directory is wherever it was started, a
		// folder there w/ the same name isn't the site's
		root = http.FS(packed)
	} else {
		d, err := filepath.Abs(s.Config.Dir)
		if err != nil {
			log.Fatal(err)
		}
		root = http.Dir(d)
	}
	root = siteFiles{root, s.Config.Listing}
	files := http.FileServer(root)
	return func(w http.ResponseWriter, r *http.Request) {
		// file downloads can take arbitrarily long, drop the server-wide write deadline
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		if s.Config.Response != nil {
			for k, v := range s.Config.Response.Headers {
				w.Header().Add(k, v)
			}
		}
		// browsers check (w/ the Last-Modified) before using a cached file, so a
		// changed css / js file is never stale. Without it they guess how long to
		// keep it, and can keep using an old one.
		if w.Header().Get("Cache-Control") == "" {
			w.Header().Set("Cache-Control", "no-cache")
		}
		// x.br / x.gz, compressed ahead of time, in place of x (see precompressed.go)
		if servePrecompressed(w, r, root) {
			return
		}
		if s.Config.SPA {
			f, err := root.Open(path.Clean("/" + r.URL.Path))
			if errors.Is(err, fs.ErrNotExist) {
				serveIndex(w, r, root)
				return
			}
			if err == nil {
				f.Close()
			}
		}
		files.ServeHTTP(w, r)
	}
}

// serveIndex sends dir's index.html, whatever r asks for
func serveIndex(w http.ResponseWriter, r *http.Request, dir http.FileSystem) {
	f, err := dir.Open("/index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, "index.html", info.ModTime(), f)
}

func (s *Server) HandleEcho() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			if res, ok := tooLarge(err); ok {
				writeHandlerResponse(w, res)
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		// echo x- headers back
		for k, v := range r.Header {
			if strings.HasPrefix(k, "x-") || strings.HasPrefix(k, "X-") {
				w.Header().Add(k, strings.Join(v, ","))
			}
		}

		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, string(body))
	}
}

func (s *Server) HandleRoot() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.Config.Quiet {
			dump, err := httputil.DumpRequest(r, true)
			if err != nil {
				if res, ok := tooLarge(err); ok {
					writeHandlerResponse(w, res)
					return
				}
				http.Error(w, fmt.Sprint(err), http.StatusInternalServerError)
				return
			}
			fmt.Printf("%s%s%s\n", log.Yellow, string(dump), log.Rtd)
		}
		s.WriteConfigResponse(w)
	}
}

func (s *Server) HandleWSEcho(method string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if method == r.Method || method == "*" {

			log.Infof("%s %s\n",
				r.Method,
				r.URL.Path,
			)
			conn, err := s.upgrader().Upgrade(w, r, nil)
			if err != nil {
				log.Error(err)
				return
			}
			defer conn.Close()
			for {
				messageType, p, err := conn.ReadMessage()
				if err != nil {
					if !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
						log.Error(err)
					}
					return
				}
				log.Infof("[ws] echo %s\n", p)
				if err := conn.WriteMessage(messageType, p); err != nil {
					log.Error(err)
					return
				}
			}
		}
	}
}
