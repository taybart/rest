package file_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/taybart/rest"
	restlua "github.com/taybart/rest/lua"
)

func TestScriptLangFollowsLocals(t *testing.T) {
	hooks := `
locals {
  mn  = <<MN
print(rest.res.status || 0)
MN
  lua = <<LUA
print(rest.res.status)
LUA
  both = [locals.mn]
}`
	cases := map[string]struct{ after, lang string }{
		"imported": {`[lib.expected, imports.hooks.mn]`, restlua.LangMidnight},
		"local":    {`locals.mine`, restlua.LangMidnight},
		"nested":   {`imports.hooks.both`, restlua.LangMidnight},
		"lua":      {`[imports.hooks.lua]`, restlua.LangLua},
		"inline":   {"[imports.hooks.mn, <<MN\nprint(1)\nMN\n]", restlua.LangMidnight},
		"no lang":  {`[lib.expected]`, restlua.LangLua},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dir := writeFiles(t, map[string]string{
				"hooks.rest": hooks,
				"main.rest": `
imports = ["./hooks.rest"]
locals { mine = imports.hooks.mn }
request "r" {
  url   = "http://x"
  after = ` + c.after + `
}`,
			})
			r, err := rest.NewFile(filepath.Join(dir, "main.rest"))
			if err != nil {
				t.Fatal(err)
			}
			req, err := r.Request("r")
			if err != nil {
				t.Fatal(err)
			}
			if req.Lang != c.lang {
				t.Errorf("expected %s, got %s", c.lang, req.Lang)
			}
		})
	}
}

func TestScriptLangMixedIsAnError(t *testing.T) {
	dir := writeFiles(t, map[string]string{"main.rest": `
locals {
  lua = <<LUA
print(1)
LUA
}
request "r" {
  url   = "http://x"
  after = [locals.lua, <<MN
print(2)
MN
  ]
}`})
	r, err := rest.NewFile(filepath.Join(dir, "main.rest"))
	if err == nil {
		_, err = r.Request("r")
	}
	if err == nil || !strings.Contains(err.Error(), "can't mix") {
		t.Fatalf("expected a mixed langs error, got %v", err)
	}
}
