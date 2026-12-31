// The example of doc/GROWING.md: rest's server, with the slow part in Go.
package main

import (
	"database/sql"
	"log"

	lua "github.com/taybart/midnight"
	"github.com/taybart/rest"
	"github.com/taybart/rest/doc/examples/growing/pickups"
	restlua "github.com/taybart/rest/lua"
	_ "modernc.org/sqlite"
)

// register gives the scripts require('app.pickups')
func register(db *sql.DB) {
	restlua.LuaFuncs("app.pickups", map[string]lua.LGFunction{
		// pickups(driver, before) is the same function as grid.mn's
		"pickups": func(l *lua.LState) int {
			grid, err := pickups.Grid(restlua.Context(l), db, l.CheckInt(1), l.CheckInt(2))
			if err != nil {
				l.RaiseError("pickups: %s", err)
			}
			out := l.CreateTable(len(grid), 0)
			for _, n := range grid {
				out.Append(lua.LNumber(n))
			}
			l.Push(out)
			return 1
		},
	})
}

func main() {
	db, err := sql.Open("sqlite", "pickups.db")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	register(db)

	r, err := rest.NewFile("server.rest")
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(r.RunServer())
}
