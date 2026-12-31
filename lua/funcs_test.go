package restlua

import (
	"context"
	"strings"
	"testing"

	lua "github.com/taybart/midnight"
)

func TestLuaFuncs(t *testing.T) {
	type key struct{}
	LuaFuncs("test.funcs", map[string]lua.LGFunction{
		"double": func(l *lua.LState) int {
			l.Push(l.CheckNumber(1) * 2)
			return 1
		},
		"fails": func(l *lua.LState) int {
			l.RaiseError("no luck")
			return 0
		},
		"ctx": func(l *lua.LState) int {
			v, _ := Context(l).Value(key{}).(string)
			l.Push(lua.LString(v))
			return 1
		},
	})

	a, b := NewState(), NewState()
	defer a.Close()
	defer b.Close()
	for _, l := range []*lua.LState{a, b} {
		if err := RegisterModules(l); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.DoString(`
		local m = require('test.funcs')
		assert(m.double(21) == 42, 'result')
		assert(m.ctx() == '', 'no context')
		local ok, err = pcall(m.fails)
		assert(not ok and string.find(tostring(err), 'no luck'), 'error')
		assert(not pcall(m.double, 'x'), 'bad arg')
		m.double = nil
	`); err != nil {
		t.Fatal(err)
	}

	// each state has its own table, and the request's context
	SetRequestContext(b, context.WithValue(context.Background(), key{}, "req"))
	if err := b.DoString(`
		local m = require('test.funcs')
		assert(m.double(1) == 2, 'shared between states')
		assert(m.ctx() == 'req', 'context')
	`); err != nil {
		t.Fatal(err)
	}
}

func TestLuaFuncsPanics(t *testing.T) {
	ok := func(*lua.LState) int { return 0 }
	LuaFuncs("test.taken", map[string]lua.LGFunction{"ok": ok})
	for want, add := range map[string]func(){
		"without a module name": func() { LuaFuncs("", nil) },
		"test.nil.f is nil":     func() { LuaFuncs("test.nil", map[string]lua.LGFunction{"f": nil}) },
		"called twice":          func() { LuaFuncs("test.taken", map[string]lua.LGFunction{"ok": ok}) },
	} {
		func() {
			defer func() {
				if msg, _ := recover().(string); !strings.Contains(msg, want) {
					t.Errorf("got panic %q, want %q", msg, want)
				}
			}()
			add()
		}()
	}
}
