//go:build js

package restlua

import lua "github.com/taybart/midnight"

// the sqlite driver doesn't build for js/wasm
func registerSQLiteModule(l *lua.LState) {
	l.SetGlobal("sqlite", l.SetFuncs(l.NewTable(), map[string]lua.LGFunction{
		"open": func(l *lua.LState) int {
			l.RaiseError("sqlite isn't available in the wasm build")
			return 0
		},
	}))
}
