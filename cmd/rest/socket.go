package main

import (
	"fmt"
	"os"
	"sort"
	"time"

	lua "github.com/taybart/midnight"
	"github.com/taybart/midnight/luaconv"
	"github.com/taybart/rest"
	"github.com/taybart/rest/client"
	"github.com/taybart/rest/request"
)

const socketTypeName = "rest.socket"

// openSockets are closed when the cli ends
var openSockets []*client.SocketConn

func closeSockets() {
	for _, sc := range openSockets {
		sc.Close()
	}
	openSockets = nil
}

// setSocket sets `rest.socket([url | opts])` on restTbl: it connects to the
// file's socket block (no url), or to url, and returns the connection.
//
//	opts: { url, origin, headers = { name = value }, print = bool }
func setSocket(l *lua.LState, f *rest.Rest, restTbl *lua.LTable) {
	mt := l.NewTypeMetatable(socketTypeName)
	l.SetField(mt, "__index", l.SetFuncs(l.NewTable(), map[string]lua.LGFunction{
		"send":  socketSend,
		"run":   socketRun,
		"recv":  socketRecv,
		"close": socketClose,
	}))
	l.SetField(mt, "__tostring", l.NewFunction(func(l *lua.LState) int {
		l.Push(lua.LString("rest.socket"))
		return 1
	}))

	l.SetField(restTbl, "socket", l.NewFunction(func(l *lua.LState) int {
		var url string
		var opts *lua.LTable
		switch v := l.Get(1).(type) {
		case lua.LString:
			url = string(v)
		case *lua.LTable:
			opts = v
			if u, ok := l.GetField(v, "url").(lua.LString); ok {
				url = string(u)
			}
		case *lua.LNilType:
		default:
			l.ArgError(1, "expected a url or a table of options")
		}

		var s request.Socket
		if url == "" {
			// the socket block can use ctx (ex. a token from a login)
			if _, err := syncCtx(l, f); err != nil {
				l.RaiseError("rest.socket: %s", err.Error())
			}
			var err error
			if s, err = f.Parser.Socket(); err != nil {
				l.RaiseError("rest.socket: %s (pass a url to connect somewhere else)", err.Error())
			}
		} else {
			s = request.Socket{URL: url}
		}

		print := false
		if opts != nil {
			if o, ok := l.GetField(opts, "origin").(lua.LString); ok {
				s.Origin = string(o)
			}
			if h, ok := l.GetField(opts, "headers").(*lua.LTable); ok {
				var headers []string
				h.ForEach(func(k, v lua.LValue) {
					headers = append(headers, fmt.Sprintf("%s: %s", k.String(), v.String()))
				})
				sort.Strings(headers)
				s.Headers = append(s.Headers, headers...)
			}
			print = lua.LVAsBool(l.GetField(opts, "print"))
		}

		sc, err := rclient.DialSocketConn(s, print, os.Stdout)
		if err != nil {
			l.Push(lua.LNil)
			l.Push(lua.LString(err.Error()))
			return 2
		}
		openSockets = append(openSockets, sc)
		ud := l.NewUserData()
		ud.Value = sc
		l.SetMetatable(ud, l.GetTypeMetatable(socketTypeName))
		l.Push(ud)
		return 1
	}))
}

func checkSocket(l *lua.LState) *client.SocketConn {
	ud := l.CheckUserData(1)
	sc, ok := ud.Value.(*client.SocketConn)
	if !ok {
		l.ArgError(1, "expected a socket from rest.socket (use ':' syntax, ex. ws:send(...))")
	}
	return sc
}

// ws:send(payload): strings are sent as is, tables as json. Returns true, or
// nil and an error.
func socketSend(l *lua.LState) int {
	sc := checkSocket(l)
	var data []byte
	switch v := l.CheckAny(2).(type) {
	case lua.LString:
		data = []byte(v)
	case lua.LNumber, lua.LBool:
		data = []byte(v.String())
	case *lua.LTable:
		var err error
		if data, err = luaconv.EncodeJSON(v); err != nil {
			l.ArgError(2, err.Error())
		}
	default:
		l.ArgError(2, "expected a string or table, got "+v.Type().String())
	}
	return pushResult(l, sc.Send(data))
}

// ws:run(entry) sends a playbook entry of the socket block, ws:run() its run
// order. Returns true, or nil and an error.
func socketRun(l *lua.LState) int {
	sc := checkSocket(l)
	if l.Get(2) == lua.LNil {
		return pushResult(l, sc.RunOrder())
	}
	data, err := sc.Entry(l.CheckString(2))
	if err != nil {
		return pushResult(l, err)
	}
	return pushResult(l, sc.Send(data))
}

// ws:recv([timeout]) returns the next message (a string), waiting up to
// timeout seconds (forever without one). Or nil and "timeout" / why the
// connection closed.
func socketRecv(l *lua.LState) int {
	sc := checkSocket(l)
	var timeout time.Duration
	if l.Get(2) != lua.LNil {
		secs := float64(l.CheckNumber(2))
		if secs <= 0 {
			l.ArgError(2, "timeout must be more than 0 seconds")
		}
		timeout = time.Duration(secs * float64(time.Second))
	}
	msg, err := sc.Recv(timeout)
	if err != nil {
		l.Push(lua.LNil)
		l.Push(lua.LString(err.Error()))
		return 2
	}
	l.Push(lua.LString(msg))
	return 1
}

func socketClose(l *lua.LState) int {
	checkSocket(l).Close()
	return 0
}

func pushResult(l *lua.LState, err error) int {
	if err != nil {
		l.Push(lua.LNil)
		l.Push(lua.LString(err.Error()))
		return 2
	}
	l.Push(lua.LTrue)
	return 1
}

