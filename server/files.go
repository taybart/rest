package server

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// siteFiles is a served directory without what's not meant to be public:
// dotfiles (.env, .git, ...) don't exist in it, and neither do folders without
// an index.html, which would be a list of their files (unless listing is on).
type siteFiles struct {
	http.FileSystem
	listing bool
}

// hiddenFile is whether a path has a dotfile or folder in it. /.well-known is
// the exception, it's for the public (ex. acme challenges, security.txt).
func hiddenFile(name string) bool {
	for i, part := range strings.Split(strings.Trim(name, "/"), "/") {
		if strings.HasPrefix(part, ".") && !(i == 0 && part == ".well-known") {
			return true
		}
	}
	return false
}

func (s siteFiles) Open(name string) (http.File, error) {
	name = path.Clean("/" + name)
	if hiddenFile(name) {
		return nil, fs.ErrNotExist
	}
	f, err := s.FileSystem.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !info.IsDir() {
		return f, nil
	}
	if s.listing {
		return visibleDir{f, name}, nil
	}
	index, err := s.FileSystem.Open(path.Join(name, "index.html"))
	if err != nil {
		f.Close()
		return nil, fs.ErrNotExist
	}
	index.Close()
	return f, nil
}

// visibleDir is a folder that's listed without its dotfiles.
type visibleDir struct {
	http.File
	name string
}

func (d visibleDir) Readdir(count int) ([]fs.FileInfo, error) {
	infos, err := d.File.Readdir(count)
	visible := infos[:0]
	for _, info := range infos {
		if !hiddenFile(path.Join(d.name, info.Name())) {
			visible = append(visible, info)
		}
	}
	return visible, err
}
