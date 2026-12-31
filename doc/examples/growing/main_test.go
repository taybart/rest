package main

import (
	"database/sql"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/taybart/rest"
	"github.com/taybart/rest/server"
)

var site *server.Server

func TestMain(m *testing.M) {
	os.Exit(func() int {
		dir, err := os.MkdirTemp("", "growing")
		if err != nil {
			panic(err)
		}
		defer os.RemoveAll(dir)
		for _, f := range []string{"server.rest", "grid.mn", "map.mn"} {
			b, err := os.ReadFile(f)
			if err != nil {
				panic(err)
			}
			if err := os.WriteFile(dir+"/"+f, b, 0o600); err != nil {
				panic(err)
			}
		}
		if err := os.Chdir(dir); err != nil {
			panic(err)
		}
		db, err := sql.Open("sqlite", "pickups.db")
		if err != nil {
			panic(err)
		}
		defer db.Close()
		register(db)
		r, err := rest.NewFile("server.rest")
		if err != nil {
			panic(err)
		}
		if site, err = r.Server(); err != nil {
			panic(err)
		}
		if err := site.SetupErr(); err != nil {
			panic(err)
		}
		return m.Run()
	}())
}

func get(t testing.TB, path string) string {
	w := httptest.NewRecorder()
	site.Router.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	if w.Code != 200 {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body)
	}
	return w.Body.String()
}

// The prototype is the test: both have to make the same page.
func TestSameAsPrototype(t *testing.T) {
	for _, q := range []string{"?driver=7", "?driver=3", "?driver=nobody"} {
		if want, got := get(t, "/prototype"+q), get(t, "/"+q); got != want {
			t.Errorf("%s: go and the prototype differ", q)
		}
	}
}

func BenchmarkPrototype(b *testing.B) {
	for b.Loop() {
		get(b, "/prototype?driver=7")
	}
}

func BenchmarkGo(b *testing.B) {
	for b.Loop() {
		get(b, "/?driver=7")
	}
}
