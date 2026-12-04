//go:build !js

package restlua_test

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	lua "github.com/taybart/midnight"
	restlua "github.com/taybart/rest/lua"
)

func sqliteState(t *testing.T) *lua.LState {
	t.Helper()
	l := lua.NewState()
	t.Cleanup(l.Close)
	if err := restlua.RegisterModules(l); err != nil {
		t.Fatalf("RegisterModules failed: %v", err)
	}
	return l
}

func TestSQLiteModule(t *testing.T) {
	l := sqliteState(t)
	l.SetGlobal("path", lua.LString(filepath.Join(t.TempDir(), "test.db")))

	script := `
		local db = sqlite.open(path)

		-- several statements in one exec
		db:exec([[
			create table champs (id integer primary key, name text not null, wr real, pick integer, note text);
			create index champs_name on champs (name);
		]])

		-- positional args
		local res = db:exec("insert into champs (id, name, wr, pick) values (?, ?, ?, ?)", 41, "Gangplank", 0.5125, true)
		assert(res.changes == 1, "expected 1 change")
		assert(res.last_id == 41, "expected last_id 41, got " .. tostring(res.last_id))

		-- a list of positional args, && named args
		db:exec("insert into champs (id, name, wr, pick) values (?, ?, ?, ?)", { 98, "Shen", 0.49, false })
		db:exec("insert into champs (id, name, note) values (:id, :name, :note)", { id = 122, name = "Darius", note = "dunk" })

		local rows = db:query("select * from champs order by id")
		assert(#rows == 3, "expected 3 rows")
		assert(rows[1].name == "Gangplank" && rows[1].wr == 0.5125, "expected Gangplank row")
		assert(rows[1].pick == 1 && rows[2].pick == 0, "bools are stored as 1 / 0")
		assert(rows[1].note == nil, "null columns are nil")
		assert(rows[3].note == "dunk", "expected named param value")

		-- row: the first row, or nil
		assert(db:row("select count(*) as n from champs").n == 3, "expected count 3")
		assert(db:row("select * from champs where id = ?", 999) == nil, "expected nil for no rows")
		assert(#db:query("select * from champs where id = ?", 999) == 0, "expected empty list")

		-- tx commits && returns what fn returns
		local a, b = db:tx(tx -> {
			tx:exec("insert into champs (id, name) values (?, ?)", 1, "Annie")
			return tx:row("select count(*) as n from champs").n, "ok"
		})
		assert(a == 4 && b == "ok", "expected tx returns")

		-- tx rolls back && re-raises
		local ok, err = pcall(() -> {
			db:tx(tx -> {
				tx:exec("insert into champs (id, name) values (?, ?)", 2, "Olaf")
				error("nope")
			})
		})
		assert(!ok && string.find(err, "nope"), "expected the tx error, got " .. tostring(err))
		assert(db:row("select * from champs where id = 2") == nil, "expected rollback")

		-- errors
		local ok, err = pcall(() -> { db:exec("insert into nope values (1)") })
		assert(!ok && string.find(err, "no such table"), "expected sql error, got " .. tostring(err))
		local ok, err = pcall(() -> { db:exec("insert into champs (id, name) values (?, ?)", 3, { "x" }) })
		assert(!ok && string.find(err, "json.encode"), "expected table param error, got " .. tostring(err))
		local ok, err = pcall(() -> { db.exec("select 1") })
		assert(!ok && string.find(err, "colon"), "expected colon hint, got " .. tostring(err))
	`
	if err := restlua.Exec(l, script, restlua.LangMidnight); err != nil {
		t.Fatal(err)
	}
}

// databases are shared by path, so another state (ex. another server request)
// sees what was written
func TestSQLiteSharedAcrossStates(t *testing.T) {
	path := lua.LString(filepath.Join(t.TempDir(), "shared.db"))

	a := sqliteState(t)
	a.SetGlobal("path", path)
	if err := restlua.Exec(a, `
		local db = sqlite.open(path)
		db:exec("create table kv (k text primary key, v text)")
		db:exec("insert into kv values (?, ?)", "hello", "world")
	`, restlua.LangLua); err != nil {
		t.Fatal(err)
	}

	b := sqliteState(t)
	b.SetGlobal("path", path)
	if err := restlua.Exec(b, `
		local row = sqlite.open(path):row("select v from kv where k = ?", "hello")
		assert(row and row.v == "world", "expected the other state's write")
	`, restlua.LangLua); err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteConcurrentWrites(t *testing.T) {
	path := lua.LString(filepath.Join(t.TempDir(), "concurrent.db"))
	setup := sqliteState(t)
	setup.SetGlobal("path", path)
	if err := restlua.Exec(setup, `sqlite.open(path):exec("create table hits (n integer)")`, restlua.LangLua); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l := lua.NewState()
			defer l.Close()
			if err := restlua.RegisterModules(l); err != nil {
				errs <- err
				return
			}
			l.SetGlobal("path", path)
			l.SetGlobal("i", lua.LNumber(i))
			errs <- restlua.Exec(l, `
				local db = sqlite.open(path)
				for j = 1, 25 do
					db:tx(function(tx) tx:exec("insert into hits values (?)", i * 100 + j) end)
				end
			`, restlua.LangLua)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := restlua.Exec(setup, `
		local n = sqlite.open(path):row("select count(*) as n from hits").n
		assert(n == 200, "expected 200 rows, got " .. n)
	`, restlua.LangLua); err != nil {
		t.Fatal(fmt.Errorf("count: %w", err))
	}
}

func TestSQLiteMemory(t *testing.T) {
	l := sqliteState(t)
	if err := restlua.Exec(l, `
		local db = sqlite.open(":memory:")
		db:exec("create table if not exists t (a integer)")
		db:exec("insert into t values (1)")
		assert(sqlite.open(":memory:"):row("select count(*) as n from t").n >= 1, "expected the same memory db")
	`, restlua.LangLua); err != nil {
		t.Fatal(err)
	}
}
