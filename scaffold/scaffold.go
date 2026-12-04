// Package scaffold makes new projects from the templates in this directory
// (rest --new <dir>).
package scaffold

import (
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// static is a static site: a dev server (server.rest, ./dev.sh) whose pages
// are exported to dist/ w/ rest -e static. (all: for .gitignore)
//
//go:embed all:static
var static embed.FS

// SitePlaceholder is replaced w/ the site's name in the template's files
const SitePlaceholder = "__SITE__"

// executable template files
var executable = map[string]bool{"dev.sh": true}

// Static writes a new static site to dir (which must not exist or be empty),
// named after dir, listing what it wrote to w.
func Static(dir string, w io.Writer) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if entries, err := os.ReadDir(abs); err == nil && len(entries) > 0 {
		return fmt.Errorf("new: %s isn't empty", dir)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	name := filepath.Base(abs)

	root, _ := fs.Sub(static, "static")
	var files []string
	err = fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, p)
		}
		return err
	})
	if err != nil {
		return err
	}
	for _, p := range files {
		b, err := fs.ReadFile(root, p)
		if err != nil {
			return err
		}
		b = []byte(strings.ReplaceAll(string(b), SitePlaceholder, name))
		mode := fs.FileMode(0o644)
		if executable[path.Base(p)] {
			mode = 0o755
		}
		to := filepath.Join(abs, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		// O_EXCL: never overwrite (ex. a file made since the check above)
		f, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return err
		}
		if _, err := f.Write(b); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		fmt.Fprintf(w, "  %s\n", filepath.Join(dir, filepath.FromSlash(p)))
	}
	fmt.Fprintf(w, "\nmade %s, next:\n  cd %s\n  make dev     # http://localhost:7777, reloads on changes\n  make build   # the static site, in dist/\n", name, dir)
	return nil
}
