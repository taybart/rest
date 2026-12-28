package restlua

import (
	"context"
	"fmt"
	"net/http"

	lua "github.com/taybart/midnight"
	"github.com/taybart/midnight/luaconv"
)

// Requester runs one of the file's request blocks (with its expect and after
// hook): target is its label (string) or block index (int), and values is what
// the block's hcl sees as `ctx`. The request stops when ctx is done.
type Requester func(ctx context.Context, target any, values map[string]any) (*RequestResult, error)

// RequestResult is a request block's response, and what its after hook
// set in ctx and returned.
type RequestResult struct {
	Res  *http.Response
	Body []byte
	// Exports is the ctx after the block ran
	Exports map[string]any
	// what the after hook returned, nil if it didn't return anything
	Returns []any
	// for cached responses: the body decoded from json (once), as read-only
	// tables shared by every state, which res:json() returns
	SharedJSON func() (lua.LValue, error)
}

// SetRequester sets `rest.request(label | index [, ctx])` on restTbl, and
// `rest.request_async`, which takes the same (see request_async.go).
//
// The values in ctx are set in rest.ctx, and the request block is evaluated with
// rest.ctx. What its after hook changed is set in rest.ctx too.
// It returns what the after hook returned, if it returned anything, or else
// the response (like rest.res in after hooks). Or nil and an error (a network
// error, a failed expect, or fail() in the after hook).
//
// Call stop when the script is done, it cancels the async requests that are
// still running.
func SetRequester(l *lua.LState, restTbl *lua.LTable, run Requester) (stop func()) {
	l.SetField(restTbl, "request", l.NewFunction(func(l *lua.LState) int {
		target, values := requestArgs(l, "rest.request", run)
		result, err := run(stateCtx(l), target, values)
		return pushResult(l, target, values, result, err)
	}))
	return setAsyncRequester(l, restTbl, run)
}

// requestArgs returns the args of rest.request (called name): the request, and
// the values of rest.ctx.
func requestArgs(l *lua.LState, name string, run Requester) (target any, values map[string]any) {
	switch v := l.Get(1).(type) {
	case lua.LString:
		target = string(v)
	case lua.LNumber:
		target = int(v)
	default:
		l.ArgError(1, "expected a request label or block index")
	}
	if run == nil {
		l.RaiseError("%s: no request blocks (it runs request blocks of the .rest file)", name)
	}

	ctx, err := Ctx(l)
	if err != nil {
		l.RaiseError("%s: %s", name, err.Error())
	}
	if set, ok := l.Get(2).(*lua.LTable); ok {
		set.ForEach(func(k, v lua.LValue) { ctx.RawSet(k, v) })
	} else if l.Get(2) != lua.LNil {
		l.ArgError(2, "expected a table of ctx values")
	}

	if values, err = CtxValues(l); err != nil {
		l.RaiseError("%s: %s", name, err.Error())
	}
	return target, values
}

// pushResult pushes what rest.request returns, and sets what the request
// changed in rest.ctx (values is what it was run with).
func pushResult(l *lua.LState, target any, values map[string]any, result *RequestResult, err error) int {
	if err != nil {
		l.Push(lua.LNil)
		l.Push(lua.LString(fmt.Sprintf("rest.request(%v): %v", target, err)))
		return 2
	}
	if err := MergeCtx(l, values, result.Exports); err != nil {
		l.RaiseError("rest.request: %s", err.Error())
	}
	if result.Returns != nil {
		for _, v := range result.Returns {
			l.Push(luaconv.FromGo(l, v))
		}
		return len(result.Returns)
	}
	res := NewResponseTable(l, result.Res, result.Body)
	if result.SharedJSON != nil {
		l.SetField(res, "json", l.NewFunction(func(l *lua.LState) int {
			v, err := result.SharedJSON()
			if err != nil {
				l.RaiseError("json: %v", err)
			}
			l.Push(v)
			return 1
		}))
	}
	l.Push(res)
	return 1
}

// NewResponseTable makes a response table, like rest.res in after hooks:
// status, headers, body, cookies, and header(), header_values(), cookie(),
// and json() methods.
func NewResponseTable(l *lua.LState, res *http.Response, body []byte) *lua.LTable {
	cookies := map[string]lua.LValue{}
	for _, c := range res.Cookies() {
		cookies[c.Name] = lua.LString(c.Value)
	}
	tbl := MakeLTable(l, map[string]lua.LValue{
		"status":  lua.LNumber(res.StatusCode),
		"headers": MakeLTableFromMapOfArr(l, res.Header),
		"body":    lua.LString(body),
		"cookies": MakeLTable(l, cookies),
	})
	SetResponseMetatable(l, tbl, res)
	return tbl
}

// resJSON decodes the response body (res:json()).
func resJSON(l *lua.LState) int {
	self := l.CheckTable(1)
	l.SetTop(0)
	l.Push(l.GetField(self, "body"))
	return jsonDecode(l)
}
