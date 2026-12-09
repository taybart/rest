package file_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/taybart/rest"
)

func writeLib(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, src := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLibImport(t *testing.T) {
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("REST_LIB", "")
	writeLib(t, filepath.Join(config, "rest", "lib"), map[string]string{
		"work/auth.rest": `request "login" { url = "http://x/login" }`,
	})
	dir := writeFiles(t, map[string]string{"main.rest": `imports = ["lib:work/auth"]`})
	r, err := rest.NewFile(filepath.Join(dir, "main.rest"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Requests["auth::login"]; !ok {
		t.Errorf("missing auth::login in %v", r.Requests)
	}
}

func TestRestLibSearchedFirst(t *testing.T) {
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	writeLib(t, filepath.Join(config, "rest", "lib"), map[string]string{
		"auth.rest": `request "login" { url = "http://default/login" }`,
	})
	empty, work := t.TempDir(), t.TempDir()
	writeLib(t, work, map[string]string{
		"auth.rest": `request "login" { url = "http://work/login" }`,
	})
	t.Setenv("REST_LIB", empty+string(os.PathListSeparator)+work)
	dir := writeFiles(t, map[string]string{"main.rest": `imports = ["lib:auth.rest"]`})
	r, err := rest.NewFile(filepath.Join(dir, "main.rest"))
	if err != nil {
		t.Fatal(err)
	}
	req, err := r.Request("auth::login")
	if err != nil {
		t.Fatal(err)
	}
	if req.URL != "http://work/login" {
		t.Errorf("REST_LIB should win over the default dir, got %s", req.URL)
	}
}

func TestLibImportNotFound(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("REST_LIB", "")
	dir := writeFiles(t, map[string]string{"main.rest": `imports = ["lib:nope"]`})
	_, err := rest.NewFile(filepath.Join(dir, "main.rest"))
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestImportNamespaceCollision(t *testing.T) {
	files := map[string]string{
		"work/auth.rest":     `request "login" { url = "http://work/login" }`,
		"personal/auth.rest": `request "login" { url = "http://personal/login" }`,
	}
	t.Run("errors", func(t *testing.T) {
		dir := t.TempDir()
		writeLib(t, dir, files)
		writeLib(t, dir, map[string]string{"main.rest": `imports = ["./work/auth.rest", "./personal/auth.rest"]`})
		_, err := rest.NewFile(filepath.Join(dir, "main.rest"))
		if err == nil || !strings.Contains(err.Error(), "alias") {
			t.Fatalf("expected a collision error, got %v", err)
		}
	})
	t.Run("alias", func(t *testing.T) {
		dir := t.TempDir()
		writeLib(t, dir, files)
		writeLib(t, dir, map[string]string{"main.rest": `imports = ["./work/auth.rest", { pauth = "./personal/auth.rest" }]`})
		r, err := rest.NewFile(filepath.Join(dir, "main.rest"))
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range []string{"auth::login", "pauth::login"} {
			if _, ok := r.Requests[l]; !ok {
				t.Errorf("missing %s in %v", l, r.Requests)
			}
		}
	})
	t.Run("no namespacing", func(t *testing.T) {
		dir := t.TempDir()
		writeLib(t, dir, files)
		writeLib(t, dir, map[string]string{"main.rest": `
imports = ["./work/auth.rest", "./personal/auth.rest"]
config { namespace_imports = false }`})
		if _, err := rest.NewFile(filepath.Join(dir, "main.rest")); err != nil {
			t.Fatalf("no namespaces means no collision: %v", err)
		}
	})
}

func TestImportEntryErrors(t *testing.T) {
	cases := map[string]string{
		"two keys":   `imports = [{ a = "./lib.rest", b = "./lib.rest" }]`,
		"not a path": `imports = [{ a = 1 }]`,
		"number":     `imports = [1]`,
		"not a list": `imports = "./lib.rest"`,
		"bad alias":  `imports = [{ "a b" = "./lib.rest" }]`,
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			dir := writeFiles(t, map[string]string{
				"lib.rest":  `request "one" { url = "http://x/1" }`,
				"main.rest": src,
			})
			if _, err := rest.NewFile(filepath.Join(dir, "main.rest")); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestAliasNamespacesWithoutNamespaceImports(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"lib.rest": `request "one" { url = "http://x/1" }`,
		"main.rest": `
imports = ["./lib.rest", { l = "./lib.rest" }]
config { namespace_imports = false }`,
	})
	r, err := rest.NewFile(filepath.Join(dir, "main.rest"))
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range []string{"one", "l::one"} {
		if _, ok := r.Requests[l]; !ok {
			t.Errorf("missing %s in %v", l, r.Requests)
		}
	}
}
