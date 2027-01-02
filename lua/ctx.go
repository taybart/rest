package restlua

import (
	"errors"
	"fmt"
	"reflect"

	lua "github.com/taybart/midnight"
	"github.com/taybart/midnight/luaconv"
)

// rest.ctx is where scripts and request blocks (as `ctx` in hcl) share
// values. It lives as long as what's being run: a client's whole run (a file,
// a test, or a cli), or one request of a server.
//
// rest.exports is its old name, an alias (see SetCtx).

const (
	ctxField    = "ctx"
	ctxOldField = "exports"
)

// SetCtx sets rest.ctx (and so rest.exports) on restTbl. The alias is in
// restTbl's metatable, so they're the same table even after a script replaces
// one of them (`rest.exports = { ... }`).
func SetCtx(l *lua.LState, restTbl, ctx *lua.LTable) {
	restTbl.RawSetString(ctxField, ctx)
	if l.GetMetatable(restTbl) != lua.LNil {
		return
	}
	mt := l.NewTable()
	l.SetField(mt, "__index", l.NewFunction(func(l *lua.LState) int {
		if l.Get(2) == lua.LString(ctxOldField) {
			l.Push(l.CheckTable(1).RawGetString(ctxField))
		} else {
			l.Push(lua.LNil)
		}
		return 1
	}))
	l.SetField(mt, "__newindex", l.NewFunction(func(l *lua.LState) int {
		key := l.Get(2)
		if key == lua.LString(ctxOldField) {
			key = lua.LString(ctxField)
		}
		l.CheckTable(1).RawSet(key, l.Get(3))
		return 0
	}))
	l.SetMetatable(restTbl, mt)
}

// Ctx returns rest.ctx, an error if a script replaced it w/ something else.
func Ctx(l *lua.LState) (*lua.LTable, error) {
	if restTbl, ok := l.GetGlobal("rest").(*lua.LTable); ok {
		if ctx, ok := restTbl.RawGetString(ctxField).(*lua.LTable); ok {
			return ctx, nil
		}
	}
	return nil, errors.New("rest.ctx is not a table")
}

// CtxValues returns rest.ctx's values as data, for request blocks. What isn't
// data (ex. a function) is left out, it's only for scripts.
func CtxValues(l *lua.LState) (map[string]any, error) {
	ctx, err := Ctx(l)
	if err != nil {
		return nil, err
	}
	values := map[string]any{}
	ctx.ForEach(func(k, v lua.LValue) {
		switch v.Type() {
		case lua.LTString, lua.LTNumber, lua.LTBool:
		case lua.LTTable:
		default:
			return
		}
		if err != nil {
			return
		}
		value, convErr := ToGo(v)
		if convErr != nil {
			err = fmt.Errorf("rest.ctx.%s %w, request blocks can't use it", k.String(), convErr)
			return
		}
		values[lua.LVAsString(k)] = value
	})
	return values, err
}

var errCycle = errors.New("contains itself")

// ToGo is luaconv.ToGo, with an error for a table that contains itself. Copying
// one never ends, and go can't recover from a stack overflow: it would take
// the whole process (ex. a server) down.
func ToGo(v lua.LValue) (any, error) {
	if t, ok := v.(*lua.LTable); ok && hasCycle(t, map[*lua.LTable]bool{}) {
		return nil, errCycle
	}
	return luaconv.ToGo(v), nil
}

// TableToMap is luaconv.TableToMap, with an error for a table that contains
// itself (see ToGo).
func TableToMap(t *lua.LTable) (map[string]any, error) {
	if hasCycle(t, map[*lua.LTable]bool{}) {
		return nil, errCycle
	}
	return luaconv.TableToMap(t), nil
}

// hasCycle is true if t contains itself, or one of the tables it's in
func hasCycle(t *lua.LTable, parents map[*lua.LTable]bool) bool {
	if parents[t] {
		return true
	}
	parents[t] = true
	defer delete(parents, t)
	cycle := false
	t.ForEach(func(_, v lua.LValue) {
		if child, ok := v.(*lua.LTable); ok && !cycle {
			cycle = hasCycle(child, parents)
		}
	})
	return cycle
}

// MergeCtx sets what a request block changed in rest.ctx: after is its ctx
// once it ran, before what it got (see CtxValues). Anything it didn't change
// is left as is, not replaced with a copy.
func MergeCtx(l *lua.LState, before, after map[string]any) error {
	ctx, err := Ctx(l)
	if err != nil {
		return err
	}
	for k, v := range after {
		if old, ok := before[k]; !ok || !reflect.DeepEqual(old, v) {
			ctx.RawSetString(k, luaconv.FromGo(l, v))
		}
	}
	return nil
}
