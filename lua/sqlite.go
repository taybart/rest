//go:build !js

package restlua

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"path/filepath"
	"sync"
	"time"

	lua "github.com/taybart/midnight"
	_ "modernc.org/sqlite" // pure go, so builds stay CGO_ENABLED=0
)

// sqlite module:
//
//	local db = sqlite.open("data/app.db")  -- relative to the working directory
//	db:exec("insert into t (a, b) values (?, ?)", 1, "x")  -- { changes, last_id }
//	db:exec("insert into t (a) values (:a)", { a = 1 })    -- named params
//	db:query("select * from t where a > ?", 0)              -- { { a = 1, b = "x" }, ... }
//	db:row("select count(*) as n from t")                   -- { n = 1 } or nil
//	db:tx(tx -> { tx:exec(...) })  -- commits when fn returns, rolls back if it errors
//
// Databases are opened once per path and shared by every state (ex. every
// request of a server), database/sql pools the connections. Files are opened
// in WAL mode with a busy timeout, so readers don't block the writer.

const (
	sqliteDBType = "sqlite.db"
	sqliteTxType = "sqlite.tx"
)

var sqliteDBs struct {
	sync.Mutex
	open map[string]*sql.DB
}

func openSQLite(path string) (*sql.DB, error) {
	key := path
	if path != ":memory:" {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		key = abs
	}
	sqliteDBs.Lock()
	defer sqliteDBs.Unlock()
	if db, ok := sqliteDBs.open[key]; ok {
		return db, nil
	}
	pragmas := "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_txlock=immediate"
	dsn := key + "?" + pragmas + "&_pragma=journal_mode(WAL)"
	if key == ":memory:" {
		dsn = key + "?" + pragmas
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	if key == ":memory:" {
		// every connection to :memory: is its own database
		db.SetMaxOpenConns(1)
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	if sqliteDBs.open == nil {
		sqliteDBs.open = map[string]*sql.DB{}
	}
	sqliteDBs.open[key] = db
	return db, nil
}

// querier is what *sql.DB and *sql.Tx have in common
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func registerSQLiteModule(l *lua.LState) {
	methods := map[string]lua.LGFunction{
		"exec":  sqliteExec,
		"query": sqliteQuery,
		"row":   sqliteRow,
	}
	dbMT := l.NewTypeMetatable(sqliteDBType)
	dbMethods := l.SetFuncs(l.NewTable(), methods)
	l.SetField(dbMethods, "tx", l.NewFunction(sqliteTx))
	l.SetField(dbMT, "__index", dbMethods)
	l.SetField(dbMT, "__tostring", l.NewFunction(func(l *lua.LState) int {
		l.Push(lua.LString("sqlite.db"))
		return 1
	}))

	txMT := l.NewTypeMetatable(sqliteTxType)
	l.SetField(txMT, "__index", l.SetFuncs(l.NewTable(), methods))

	l.SetGlobal("sqlite", l.SetFuncs(l.NewTable(), map[string]lua.LGFunction{
		"open": sqliteOpen,
	}))
}

func sqliteOpen(l *lua.LState) int {
	path := l.CheckString(1)
	db, err := openSQLite(path)
	if err != nil {
		l.RaiseError("sqlite.open(%s): %v", path, err)
		return 0
	}
	ud := l.NewUserData()
	ud.Value = db
	l.SetMetatable(ud, l.GetTypeMetatable(sqliteDBType))
	l.Push(ud)
	return 1
}

// checkQuerier gets the db or tx a method was called on (arg 1)
func checkQuerier(l *lua.LState, method string) querier {
	ud, ok := l.Get(1).(*lua.LUserData)
	if ok {
		switch v := ud.Value.(type) {
		case *sql.DB:
			return v
		case *sql.Tx:
			return v
		}
	}
	l.RaiseError("sqlite: call %s with a colon, db:%s(sql, ...)", method, method)
	return nil
}

func sqliteCtx(l *lua.LState) context.Context {
	if ctx := l.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// sqliteArgs turns the args after the sql into query args: one table is a
// list of positional args or a map of named ones (:name), otherwise each arg
// is a positional arg
func sqliteArgs(l *lua.LState, from int) []any {
	top := l.GetTop()
	if top < from {
		return nil
	}
	if tbl, ok := l.Get(from).(*lua.LTable); ok && top == from {
		if tbl.RawGetInt(1) != lua.LNil || isEmptyTable(tbl) {
			args := []any{}
			for i := 1; i <= tbl.Len(); i++ {
				args = append(args, sqliteValue(l, tbl.RawGetInt(i)))
			}
			return args
		}
		args := []any{}
		tbl.ForEach(func(k, v lua.LValue) {
			name, ok := k.(lua.LString)
			if !ok {
				l.RaiseError("sqlite: named params need string keys, got %s", k.Type())
			}
			args = append(args, sql.Named(string(name), sqliteValue(l, v)))
		})
		return args
	}
	args := make([]any, 0, top-from+1)
	for i := from; i <= top; i++ {
		args = append(args, sqliteValue(l, l.Get(i)))
	}
	return args
}

func isEmptyTable(tbl *lua.LTable) bool {
	k, _ := tbl.Next(lua.LNil)
	return k == lua.LNil
}

func sqliteValue(l *lua.LState, v lua.LValue) any {
	switch v := v.(type) {
	case *lua.LNilType:
		return nil
	case lua.LBool:
		return bool(v)
	case lua.LNumber:
		f := float64(v)
		if f == math.Trunc(f) && math.Abs(f) < 1<<53 {
			return int64(f)
		}
		return f
	case lua.LString:
		return string(v)
	}
	l.RaiseError("sqlite: can't use a %s as a param (json.encode tables)", v.Type())
	return nil
}

func sqliteExec(l *lua.LState) int {
	q := checkQuerier(l, "exec")
	query := l.CheckString(2)
	res, err := q.ExecContext(sqliteCtx(l), query, sqliteArgs(l, 3)...)
	if err != nil {
		l.RaiseError("sqlite: %v", err)
		return 0
	}
	out := l.NewTable()
	if n, err := res.RowsAffected(); err == nil {
		l.SetField(out, "changes", lua.LNumber(n))
	}
	if id, err := res.LastInsertId(); err == nil {
		l.SetField(out, "last_id", lua.LNumber(id))
	}
	l.Push(out)
	return 1
}

// queryRows runs a query, and returns up to limit rows (0 = all) as tables
func queryRows(l *lua.LState, method string, limit int) []*lua.LTable {
	q := checkQuerier(l, method)
	query := l.CheckString(2)
	rows, err := q.QueryContext(sqliteCtx(l), query, sqliteArgs(l, 3)...)
	if err != nil {
		l.RaiseError("sqlite: %v", err)
		return nil
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		l.RaiseError("sqlite: %v", err)
		return nil
	}
	out := []*lua.LTable{}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			l.RaiseError("sqlite: %v", err)
			return nil
		}
		row := l.CreateTable(0, len(cols))
		for i, col := range cols {
			if v := sqliteLuaValue(vals[i]); v != lua.LNil {
				row.RawSetString(col, v)
			}
		}
		out = append(out, row)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		l.RaiseError("sqlite: %v", err)
		return nil
	}
	return out
}

func sqliteLuaValue(v any) lua.LValue {
	switch v := v.(type) {
	case nil:
		return lua.LNil
	case int64:
		return lua.LNumber(v)
	case float64:
		return lua.LNumber(v)
	case bool:
		return lua.LBool(v)
	case string:
		return lua.LString(v)
	case []byte:
		return lua.LString(v)
	case time.Time:
		return lua.LString(v.Format(time.RFC3339Nano))
	}
	return lua.LString(fmt.Sprint(v))
}

func sqliteQuery(l *lua.LState) int {
	rows := queryRows(l, "query", 0)
	out := l.CreateTable(len(rows), 0)
	for _, row := range rows {
		out.Append(row)
	}
	l.Push(out)
	return 1
}

func sqliteRow(l *lua.LState) int {
	rows := queryRows(l, "row", 1)
	if len(rows) == 0 {
		l.Push(lua.LNil)
		return 1
	}
	l.Push(rows[0])
	return 1
}

// db:tx(fn) calls fn(tx), and commits when it returns (returning what it
// returned), or rolls back and re-raises if it errors
func sqliteTx(l *lua.LState) int {
	ud, ok := l.Get(1).(*lua.LUserData)
	db, isDB := (*sql.DB)(nil), false
	if ok {
		db, isDB = ud.Value.(*sql.DB)
	}
	if !isDB {
		l.RaiseError("sqlite: call tx with a colon, db:tx(fn)")
		return 0
	}
	fn := l.CheckFunction(2)
	tx, err := db.BeginTx(sqliteCtx(l), nil)
	if err != nil {
		l.RaiseError("sqlite: %v", err)
		return 0
	}
	txud := l.NewUserData()
	txud.Value = tx
	l.SetMetatable(txud, l.GetTypeMetatable(sqliteTxType))

	base := l.GetTop()
	l.Push(fn)
	l.Push(txud)
	if err := l.PCall(1, lua.MultRet, nil); err != nil {
		tx.Rollback()
		l.RaiseError("%s", err.Error())
		return 0
	}
	if err := tx.Commit(); err != nil {
		l.RaiseError("sqlite: commit: %v", err)
		return 0
	}
	return l.GetTop() - base
}
