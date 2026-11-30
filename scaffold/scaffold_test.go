package scaffold_test

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/taybart/rest/scaffold"
)

func TestStatic(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "my-site")
	if err := scaffold.Static(dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		".gitignore", "Makefile", "dev.sh", "server.rest", "src/layout.mn",
		"src/components/meta.mn", "src/pages/home.mn", "src/pages/not_found.mn",
		"public/css/styles.css", "public/favicon.svg",
	} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Error(err)
			continue
		}
		if strings.Contains(string(b), scaffold.SitePlaceholder) {
			t.Errorf("%s still has %s", name, scaffold.SitePlaceholder)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "src/components/meta.mn")); !strings.Contains(string(b), "'my-site'") {
		t.Error("the site's name isn't in meta.mn")
	}
	if fi, err := os.Stat(filepath.Join(dir, "dev.sh")); err != nil || fi.Mode()&0o111 == 0 {
		t.Errorf("dev.sh isn't executable: %v", err)
	}
}

func TestStaticRefusesNonEmpty(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "mine.txt"), []byte("keep"), 0o644)
	if err := scaffold.Static(dir, io.Discard); err == nil {
		t.Fatal("no error for a non-empty dir")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("wrote into a non-empty dir: %v", entries)
	}
}

// an empty dir that already exists is fine
func TestStaticEmptyDir(t *testing.T) {
	dir := t.TempDir()
	if err := scaffold.Static(dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "server.rest")); err != nil {
		t.Error(err)
	}
}
