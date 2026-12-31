package server

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/taybart/log"
	lua "github.com/taybart/midnight"
	"github.com/taybart/midnight/pages"
)

// Pages are handlers with `page` (instead of `fn`): a script that returns a markup
// element, served as an interactive page (see the pages package). Its actions
// are POSTs to the page's own path, handled by a POST handler rest adds.
//
// Pages are stateful: each page load gets its own lua state, which its
// actions run in (found by the StateHeader the page sends back). A page's
// middleware also runs for its actions.

// StateHeader is the header pages (and stateful handlers) send their state
// id in.
const StateHeader = pages.StateHeader

// pageActionsHandler is the handler for a page's actions (POST to its path).
func pageActionsHandler(page *Handler) *Handler {
	return &Handler{
		Method:      http.MethodPost,
		Path:        page.Path,
		Middleware:  page.Middleware,
		Fn:          dispatchScript,
		Lang:        "lua",
		Stateful:    true,
		pageActions: true,
	}
}

// checkPages returns an error for page handlers that can't work: with `fn` too,
// or with a POST handler of their own on the same path (where actions go).
func checkPages(handlers []*Handler) error {
	posts := map[string]bool{}
	for _, h := range handlers {
		if h.Page == "" && (strings.EqualFold(h.Method, http.MethodPost)) {
			posts[h.Path] = true
		}
	}
	for _, h := range handlers {
		if h.Page == "" {
			continue
		}
		if h.Fn != "" {
			return fmt.Errorf("handler %s %s: use either fn or page, not both", h.Method, h.Path)
		}
		if posts[h.Path] {
			return fmt.Errorf("handler %s %s: page actions are POSTs to the same path, which already has a POST handler", h.Method, h.Path)
		}
	}
	return nil
}

// renderPage renders a mounted page. If a browser is loading it and it takes a
// while, it's sent in parts (see pages.Stream), and the response, which is
// still the whole page, is marked as sent. failed is whether part of it failed
// (which is logged), so it shouldn't be cached.
func (s *Server) renderPage(l *lua.LState, handler *Handler, page lua.LValue, w http.ResponseWriter, req *http.Request) (res Response, interactive, failed bool, err error) {
	if w == nil || !pages.CanStream(req) || handler.noStream.Load() {
		if res, err = mapLuaResult(l, page); err != nil {
			return res, false, false, err
		}
		interactive, err = pages.IsInteractive(l)
		return s.addImportMap(res), interactive, s.logPageErrors(l, req), err
	}
	streamed, err := pages.Stream(l, page, w, pages.StreamOptions{
		Edit: func(first pages.Response) pages.Response {
			res := s.addImportMap(fromPages(first))
			if s.dev != nil {
				res = s.dev.inject(res)
			}
			first.Headers, first.Body = res.Headers, res.Body
			return first
		},
		OnError: func(err error) { s.logPageError(req, err) },
	})
	if err != nil {
		return Response{}, false, false, err
	}
	if streamed.Sent && streamed.Interactive {
		handler.noStream.Store(true)
	}
	res = s.addImportMap(fromPages(streamed.Response))
	res.sent = streamed.Sent
	return res, streamed.Interactive, streamed.Failed, nil
}

func (s *Server) logPageError(req *http.Request, err error) {
	if abandoned(req, err) {
		return
	}
	log.Errorf("%s%s %s: %v\n", s.logPrefix(), req.Method, req.URL.Path, err)
}

// logPageErrors logs the errors that an <Errored> of the page that was just
// rendered handled, and returns whether there were any.
func (s *Server) logPageErrors(l *lua.LState, req *http.Request) bool {
	errs := pages.Errors(l)
	for _, err := range errs {
		s.logPageError(req, err)
	}
	return len(errs) > 0
}

// dispatchScript runs an action of a page handler, from a request body
// (rest.req.body) of { id, data }. It returns a response table.
const dispatchScript = `
local ok, body = pcall(json.decode, rest.req.body)
if not ok or type(body) ~= 'table' or type(body.id) ~= 'string' then
  return { status = 400, body = '{"error": "expected a json body with an action id"}' }
end
return require('midnight.markup').dispatch(body.id, body.data)
`

// KeptStates is how many lua states the server is keeping (for interactive
// pages' and stateful handlers' later requests). A request that adds one
// can't be served as a static file (see exports/static.go).
func (s *Server) KeptStates() int {
	if s.states == nil {
		return 0
	}
	return s.states.Len()
}
