package restlua

import (
	"context"
	"fmt"
	"slices"

	"github.com/taybart/log"
	lua "github.com/taybart/midnight"
)

// rest.request_async(label | index [, ctx]) is rest.request, but it doesn't
// wait: it returns a handle right away, so a script can have several running at
// once.
//
//	local a, b = rest.request_async('a'), rest.request_async('b')
//	local res, err = a:await() -- what rest.request returns
//
// The request runs in a goroutine, without the script's lua state (its after hook
// has its own): it gets a copy of rest.ctx when it starts, and what it changed
// is set in rest.ctx by the first await.
//
// Identical GETs that run at the same time (also of other scripts, ex. a page's
// other visitors) are sent once, see JoinRequests.

type joinCtxKey struct{}

// JoinRequests returns a ctx for a Requester, with which a GET (or HEAD) can
// share the response of an identical one that's running already.
func JoinRequests(ctx context.Context) context.Context {
	return context.WithValue(ctx, joinCtxKey{}, true)
}

// JoinsRequests is whether ctx is from JoinRequests.
func JoinsRequests(ctx context.Context) bool { return ctx.Value(joinCtxKey{}) != nil }

type asyncRequest struct {
	target any
	values map[string]any // rest.ctx when it started
	cancel context.CancelFunc
	done   chan struct{} // closed once result and err are set
	result *RequestResult
	err    error
	// only for the script:
	awaited bool
	returns []lua.LValue // what await returned
}

func (a *asyncRequest) run(ctx context.Context, run Requester) {
	defer close(a.done)
	defer func() {
		if r := recover(); r != nil {
			a.err = fmt.Errorf("panic: %v", r)
		}
	}()
	a.result, a.err = run(ctx, a.target, a.values)
}

func (a *asyncRequest) ready() bool {
	select {
	case <-a.done:
		return true
	default:
		return false
	}
}

const asyncTypeName = "rest.async_request"

// setAsyncRequester sets rest.request_async, see SetRequester for stop.
func setAsyncRequester(l *lua.LState, restTbl *lua.LTable, run Requester) (stop func()) {
	mt := l.NewTypeMetatable(asyncTypeName)
	l.SetField(mt, "__index", MakeLTable(l, map[string]lua.LValue{
		"await": l.NewFunction(asyncAwait),
		"ready": l.NewFunction(func(l *lua.LState) int {
			l.Push(lua.LBool(checkAsync(l).ready()))
			return 1
		}),
	}))

	var started []*asyncRequest
	l.SetField(restTbl, "request_async", l.NewFunction(func(l *lua.LState) int {
		target, values := requestArgs(l, "rest.request_async", run)
		ctx, cancel := context.WithCancel(JoinRequests(stateCtx(l)))
		a := &asyncRequest{target: target, values: values, cancel: cancel, done: make(chan struct{})}
		// (a websocket's script can run for days: forget the finished ones)
		started = append(slices.DeleteFunc(started, func(a *asyncRequest) bool {
			return a.awaited || (a.ready() && a.err == nil)
		}), a)
		go a.run(ctx, run)

		ud := l.NewUserData()
		ud.Value = a
		l.SetMetatable(ud, mt)
		l.Push(ud)
		return 1
	}))
	return func() {
		for _, a := range started {
			if a.ready() && a.err != nil && !a.awaited {
				log.Warnf("rest.request_async(%v) failed, and wasn't awaited: %v\n", a.target, a.err)
			}
			a.cancel()
		}
		started = nil
	}
}

func checkAsync(l *lua.LState) *asyncRequest {
	if ud, ok := l.Get(1).(*lua.LUserData); ok {
		if a, ok := ud.Value.(*asyncRequest); ok {
			return a
		}
	}
	l.ArgError(1, "expected a request from rest.request_async (call it like request:await())")
	return nil
}

// asyncAwait is request:await(), which returns the same every time.
func asyncAwait(l *lua.LState) int {
	a := checkAsync(l)
	if !a.awaited {
		ctx := stateCtx(l)
		select {
		case <-a.done:
		case <-ctx.Done():
			l.RaiseError("rest.request_async(%v): %s", a.target, ctx.Err().Error())
		}
		a.awaited = true
		a.cancel()
		n := pushResult(l, a.target, a.values, a.result, a.err)
		for i := l.GetTop() - n + 1; i <= l.GetTop(); i++ {
			a.returns = append(a.returns, l.Get(i))
		}
		return n
	}
	for _, v := range a.returns {
		l.Push(v)
	}
	return len(a.returns)
}
