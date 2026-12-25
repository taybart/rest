package pack

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func write(t *testing.T, entry string, files map[string]File) string {
	t.Helper()
	var buf bytes.Buffer
	if err := Write(&buf, Manifest{Entry: entry}, files); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "x.roost")
	if err := os.WriteFile(path, buf.Bytes(), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRoundTrip(t *testing.T) {
	mod := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	path := write(t, "server.rest", map[string]File{
		"server.rest":     {Data: []byte("server {}"), ModTime: mod},
		"a.txt":           {Data: []byte("a")},
		"public/z.css":    {Data: []byte("z")},
		"public/js/b.js":  {Data: []byte("b")},
		"public/empty":    {},
		"public-2/c.html": {Data: []byte("c")},
	})
	if !Is(path) {
		t.Fatal("not recognized")
	}
	n, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if n.Entry != "server.rest" {
		t.Errorf("entry %q", n.Entry)
	}
	if err := fstest.TestFS(n.fs, "server.rest", "a.txt", "public/z.css", "public/js/b.js", "public/empty", "public-2/c.html"); err != nil {
		t.Error(err)
	}
	if info, _ := n.fs.Stat("server.rest"); !info.ModTime().Equal(mod) {
		t.Errorf("mod time %s, want %s", info.ModTime(), mod)
	}
}

func TestUse(t *testing.T) {
	t.Chdir(t.TempDir())
	os.WriteFile("both.txt", []byte("disk"), 0o644)
	os.WriteFile("disk.txt", []byte("disk"), 0o644)
	n, err := Open(write(t, "x.rest", map[string]File{
		"x.rest": {}, "both.txt": {Data: []byte("packed")}, "dir/a": {},
	}))
	if err != nil {
		t.Fatal(err)
	}
	Use(n)
	defer Use(nil)
	for path, want := range map[string]string{"./both.txt": "packed", "disk.txt": "disk"} {
		if got, err := ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%s: %q %v, want %q", path, got, err, want)
		}
	}
	if _, ok := Dir("./dir/"); !ok {
		t.Error("no dir")
	}
	if _, ok := Dir("both.txt"); ok {
		t.Error("a file is a dir")
	}
	Use(nil)
	if got, _ := ReadFile("both.txt"); string(got) != "disk" {
		t.Errorf("after Use(nil): %q", got)
	}
}

func TestOpenErrors(t *testing.T) {
	bad := write(t, "missing.rest", map[string]File{"x.rest": {}})
	if _, err := Open(bad); err == nil || !strings.Contains(err.Error(), "missing.rest") {
		t.Errorf("missing entry: %v", err)
	}
	// cut short
	src, _ := os.ReadFile(bad)
	os.WriteFile(bad, src[:len(src)/2], 0o644)
	if _, err := Open(bad); err == nil {
		t.Error("opened half a packed server")
	}
	script := filepath.Join(t.TempDir(), "x.rest")
	os.WriteFile(script, []byte("#!/usr/bin/env rest\nserver {}"), 0o644)
	if Is(script) || Is("nope") || Is(t.TempDir()) {
		t.Error("recognized something else as a packed server")
	}
}
