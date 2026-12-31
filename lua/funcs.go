package restlua

import (
	"context"
	"fmt"
	"maps"
	"sync"

	lua "github.com/taybart/midnight"
)

// goModules are the modules added with LuaFuncs, by name
var goModules struct {
	sync.RWMutex
	fns map[string]map[string]lua.LGFunction
}

// LuaFuncs makes fns a module, `require(module)`, a table of the functions by
// name, for Go programs that run .rest files (see rest.NewFile). Every script
// can use it: handlers, pages, middleware, jobs, websockets, setup, after
// hooks, and cli blocks. It's midnight's pages.LuaFuncs for rest: they get
// their args from the stack, push their results (luaconv.FromGo converts Go
// values), and raise errors with l.RaiseError / l.ArgError (pcall-able).
// Context(l) is what they should stop for.
//
// Scripts of different requests run at the same time, so the functions have to
// be safe to call concurrently.
//
// Modules are for the whole process, so add them before running anything (ex.
// in main or init). Like sql.Register, it panics if the name is empty or
// taken, or a function is nil.
func LuaFuncs(module string, fns map[string]lua.LGFunction) {
	if module == "" {
		panic("restlua: LuaFuncs without a module name")
	}
	for name, fn := range fns {
		if fn == nil {
			panic(fmt.Sprintf("restlua: %s.%s is nil", module, name))
		}
	}
	goModules.Lock()
	defer goModules.Unlock()
	if _, ok := goModules.fns[module]; ok {
		panic(fmt.Sprintf("restlua: LuaFuncs called twice for %q", module))
	}
	if goModules.fns == nil {
		goModules.fns = map[string]map[string]lua.LGFunction{}
	}
	// (a copy, it's read by every state)
	goModules.fns[module] = maps.Clone(fns)
}

// registerGoModules makes the LuaFuncs modules requirable. Each state gets its
// own table, made when it's first required.
func registerGoModules(l *lua.LState) {
	goModules.RLock()
	defer goModules.RUnlock()
	for name, fns := range goModules.fns {
		l.PreloadModule(name, func(l *lua.LState) int {
			mod := l.CreateTable(0, len(fns))
			for name, fn := range fns {
				l.SetField(mod, name, l.NewFunction(fn))
			}
			l.Push(mod)
			return 1
		})
	}
}

// Context is what a script's work should stop for (its request going away, a
// job's timeout), for Go functions called by it (see LuaFuncs). It's never nil.
func Context(l *lua.LState) context.Context {
	if ctx := stateCtx(l); ctx != nil {
		return ctx
	}
	return context.Background()
}
