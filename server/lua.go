package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/taybart/log"
	lua "github.com/taybart/midnight"
	"github.com/taybart/midnight/luaconv"
	"github.com/taybart/midnight/pages"
	restlua "github.com/taybart/rest/lua"
)

/*
  TODO:
		- maybe better return type
		- maybe add some go funcs for directly writing response and such
*/

func execute(l *lua.LState, code, lang string) error {
	restlua.RegisterFail(l, "")

	return restlua.Exec(l, code, lang)
}

func (s *Server) initKV() error {
	var initErr error
	s.kvOnce.Do(func() {
		s.kvMu.Lock()
		s.kv = make(map[string]any, len(s.Config.KV))
		for k, v := range s.Config.KV {
			s.kv[k] = v
		}
		s.kvMu.Unlock()

		if s.Config.Setup != "" {
			initErr = s.RunLuaSetup()
		}
	})
	return initErr
}

func (s *Server) kvCacheLoader(l *lua.LState) int {
	get := func(l *lua.LState) int {
		key := l.ToString(1)
		s.kvMu.RLock()
		v, ok := s.kv[key]
		s.kvMu.RUnlock()
		if ok && v != nil {
			l.Push(luaconv.FromGo(l, v))
		} else {
			l.Push(lua.LNil)
		}
		return 1
	}
	set := func(l *lua.LState) int {
		key := l.ToString(1)
		goVal, err := restlua.ToGo(l.Get(2))
		if err != nil {
			l.RaiseError("kv.set: the value for %q %v", key, err)
			return 0
		}
		s.kvMu.Lock()
		if s.kv == nil {
			s.kv = make(map[string]any)
		}
		if goVal == nil {
			delete(s.kv, key)
		} else {
			s.kv[key] = goVal
		}
		s.kvMu.Unlock()
		return 0
	}
	del := func(l *lua.LState) int {
		key := l.ToString(1)
		s.kvMu.Lock()
		delete(s.kv, key)
		s.kvMu.Unlock()
		return 0
	}
	all := func(l *lua.LState) int {
		s.kvMu.RLock()
		snapshot := make(map[string]any, len(s.kv))
		for k, v := range s.kv {
			snapshot[k] = v
		}
		s.kvMu.RUnlock()
		l.Push(luaconv.MapToTable(l, snapshot))
		return 1
	}
	l.SetGlobal("kv", restlua.MakeLTable(l, map[string]lua.LValue{
		"get": l.NewFunction(get),
		"set": l.NewFunction(set),
		"del": l.NewFunction(del),
		"all": l.NewFunction(all),
	}))
	return 1
}

func (s *Server) luaHelpers(l *lua.LState) error {
	_ = s.initKV()
	s.kvCacheLoader(l)
	return nil
}

func (s *Server) RunLuaSetup() error {
	if s.Config.Setup == "" {
		return nil
	}
	l := restlua.NewState()
	defer l.Close()

	stop, err := s.setupScript(l, l.NewTable())
	if err != nil {
		return err
	}
	defer stop()
	if err := execute(l, s.Config.Setup, s.Config.SetupLang); err != nil {
		return err
	}
	// what setup left in rest.ctx is where every request's ctx starts
	s.setupCtx, err = restlua.CtxValues(l)
	return err
}

// mapLuaResult maps what a handler / middleware returned to a response: a
// response table, or a markup element (rendered as an HTML document).
func mapLuaResult(l *lua.LState, v lua.LValue) (Response, error) {
	res, err := pages.MapResult(l, v)
	return fromPages(res), err
}

func fromPages(res pages.Response) Response {
	return Response{Status: res.Status, Headers: res.Headers, Cookies: res.Cookies, Body: json.RawMessage(res.Body)}
}

func (s *Server) findMiddleware(name string) (*Middleware, bool) {
	for _, mw := range s.Config.Middlewares {
		if mw.Name == name {
			return mw, true
		}
	}
	return nil, false
}

// setupRequest sets the globals scripts get for a request (rest, kv)
// (stop it when the request is done, see restlua.SetRequester)
func (s *Server) setupRequest(l *lua.LState, req *http.Request, stateID string) (stop func(), err error) {
	if err := restlua.SetRestGlobal(l, req); err != nil {
		return nil, err
	}
	rest := l.GetGlobal("rest").(*lua.LTable)
	if stateID != "" {
		l.SetField(rest, "state", lua.LString(stateID))
	}
	if err := s.luaHelpers(l); err != nil {
		return nil, err
	}
	// (a new one per request, even in a kept state: nothing in it, ex. the user
	// auth middleware found, can be left over from the last request)
	restlua.SetCtx(l, rest, luaconv.MapToTable(l, s.setupCtx))
	stop = restlua.SetRequester(l, rest, s.Config.Requester)
	s.setWS(l, rest)
	return stop, nil
}

// runMiddleware runs the handler's middleware, true if one responded
func (s *Server) runMiddleware(l *lua.LState, handler *Handler) (Response, bool, error) {
	for _, mwName := range handler.Middleware {
		mw, ok := s.findMiddleware(mwName)
		if !ok {
			return Response{}, false, fmt.Errorf("middleware %q not found", mwName)
		}
		l.SetTop(0)
		if err := execute(l, mw.Fn, mw.Lang); err != nil {
			return Response{}, false, err
		}
		if l.GetTop() > 0 && l.Get(-1) != lua.LNil {
			if _, ok := l.Get(-1).(*lua.LTable); !ok {
				return Response{}, false, fmt.Errorf("middleware %q must return a response table, markup element, or nil%s", mwName, returnedHint(l.Get(-1)))
			}
			mapped, err := mapLuaResult(l, l.Get(-1))
			return mapped, true, err
		}
	}
	return Response{}, false, nil
}

func (s *Server) RunLuaPipeline(handler *Handler, req *http.Request, w http.ResponseWriter) (Response, bool, error) {
	res := Response{
		Status: http.StatusOK,
	}

	var l *lua.LState
	stateID := ""
	keepPage := false
	if handler.pageActions && req.Header.Get(StateHeader) == "" {
		return Response{Status: http.StatusBadRequest, Body: json.RawMessage(`{"error": "missing ` + StateHeader + ` header"}`)}, true, nil
	}
	if handler.cache != nil && handler.CacheQuery != nil {
		req = onlyQuery(req, handler.CacheQuery)
	}
	// cached responses (see cache.go): without middleware, before any lua runs
	cache, cacheKey := handler.cache, ""
	if cache != nil && (req.Method == http.MethodGet || req.Method == http.MethodHead) {
		cacheKey = responseCacheKey(handler, req)
		if len(handler.Middleware) == 0 {
			if cached, ok := s.cached(handler, cacheKey, w, req); ok {
				return cached, true, nil
			}
		}
	} else {
		cache = nil
	}
	waited, done, err := s.startRender(req.Context())
	if errors.Is(err, errBusy) {
		return busyResponse(), true, nil
	} else if err != nil {
		return res, false, err
	}
	defer done()
	if waited && cache != nil && len(handler.Middleware) == 0 && !isRefresh(req) {
		// (another request may have rendered it by now)
		if hit, ok := cache.get(cacheKey); ok && !hit.stale() {
			if cached, ok := hit.response(acceptsGzip(req)); ok {
				return cached, true, nil
			}
		}
	}
	if (handler.Stateful || handler.Page != "") && s.states != nil {
		id, state, isNew, err := s.states.Acquire(req)
		if gone := (pages.ErrStateGone{}); errors.As(err, &gone) {
			body, _ := json.Marshal(map[string]string{"error": gone.Error()})
			return Response{Status: http.StatusGone, Body: body}, true, nil
		} else if err != nil {
			return res, false, err
		}
		defer s.states.Release(state)
		l, stateID = state.L, id
		if handler.Page != "" {
			// a page's state is only kept if it has actions (see pageIsInteractive)
			defer func() {
				// (nobody has the page of a refresh)
				if !keepPage || isRefresh(req) {
					s.states.Discard(id, state)
				}
			}()
		}
		if isNew {
			if err := restlua.RegisterModules(l); err != nil {
				return res, false, err
			}
		}
	} else {
		l = restlua.NewState()
		defer l.Close()
		if err := restlua.RegisterModules(l); err != nil {
			return res, false, err
		}
	}

	scriptCtx := req.Context()
	if isRefresh(req) {
		l.SetContext(scriptCtx) // (its time limit)
	} else {
		var cancel func()
		scriptCtx, cancel = scriptContext(req, cache != nil)
		defer cancel()
		// (not SetContext: a kept state's coroutines would stay cancelled)
		restlua.SetRequestContext(l, scriptCtx)
		defer restlua.SetRequestContext(l, nil)
	}
	stop, err := s.setupRequest(l, req, stateID)
	if err != nil {
		return res, false, err
	}
	defer stop()
	if mwRes, responded, err := s.runMiddleware(l, handler); err != nil || responded {
		return s.addImportMap(mwRes), responded, err
	}

	if err := ValidateRequest(handler.Expect, req); err != nil {
		log.Warnf("%s %s: %v\n", req.Method, req.URL.Path, err)
		return validationResponse(err), true, nil
	}
	// with middleware, it's run first (ex. auth), even for cached responses
	if cache != nil && len(handler.Middleware) > 0 {
		if cached, ok := s.cached(handler, cacheKey, w, req); ok {
			return cached, true, nil
		}
	}

	if handler.Page != "" {
		l.SetTop(0)
		if err := execute(l, handler.Page, handler.Lang); err != nil {
			return res, false, err
		}
		if _, ok := l.Get(-1).(*lua.LTable); !ok {
			return res, false, fmt.Errorf("page must return a markup element or response table%s", returnedHint(l.Get(-1)))
		}
		page, err := pages.Mount(l, l.Get(-1), "", stateID) // actions POST to the page's url
		if err != nil {
			return res, false, err
		}
		mapped, interactive, failed, err := s.renderPage(l, handler, page, w, req)
		if err != nil {
			return mapped, true, err
		}
		// (a page that was sent before its actions were found reloads)
		keepPage = interactive && !mapped.sent
		// (a stopped script can still return something, ex. the error it got)
		if cache != nil && !failed && scriptCtx.Err() == nil {
			cache.store(handler, cacheKey, &mapped, interactive, acceptsGzip(req))
		}
		return mapped, true, nil
	}

	if handler.Fn != "" {
		l.SetTop(0)
		if err := execute(l, handler.Fn, handler.Lang); err != nil {
			return res, false, err
		}
		if _, ok := l.Get(-1).(*lua.LTable); !ok {
			return res, false, fmt.Errorf("handler fn must return a response table or markup element%s", returnedHint(l.Get(-1)))
		}
		mapped, err := mapLuaResult(l, l.Get(-1))
		mapped = s.addImportMap(mapped)
		failed := s.logPageErrors(l, req)
		if err == nil && cache != nil && !failed && scriptCtx.Err() == nil {
			cache.store(handler, cacheKey, &mapped, false, acceptsGzip(req))
		}
		return mapped, true, err
	}

	return res, false, nil
}

// returnedHint describes what a script returned instead of a response, ex.
// a component instead of an element.
func returnedHint(v lua.LValue) string {
	switch v.Type() {
	case lua.LTNil:
		return " (got nothing, is the return missing?)"
	case lua.LTFunction:
		return " (got a function: if it's a component, render it with `return <App/>`)"
	default:
		return fmt.Sprintf(" (got a %s)", v.Type())
	}
}

func (s *Server) RunLuaHandler(handler string, req *http.Request, w http.ResponseWriter) (Response, error) {
	res, _, err := s.RunLuaPipeline(&Handler{Fn: handler}, req, w)
	return res, err
}
