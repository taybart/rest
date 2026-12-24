package pack

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
)

// memFS is a read only fs.FS of files in memory. Files can seek (zip's can't),
// which serving them over http needs.
type memFS struct {
	files map[string]*memFile
	dirs  map[string][]fs.DirEntry // sorted by name
}

type memFile struct {
	name    string // base name
	data    []byte
	modTime time.Time
	dir     bool
}

func (f *memFile) Name() string               { return f.name }
func (f *memFile) Size() int64                { return int64(len(f.data)) }
func (f *memFile) ModTime() time.Time         { return f.modTime }
func (f *memFile) IsDir() bool                { return f.dir }
func (f *memFile) Sys() any                   { return nil }
func (f *memFile) Type() fs.FileMode          { return f.Mode().Type() }
func (f *memFile) Info() (fs.FileInfo, error) { return f, nil }
func (f *memFile) Mode() fs.FileMode {
	if f.dir {
		return fs.ModeDir | 0o555
	}
	return 0o444
}

func newMemFS() *memFS {
	return &memFS{files: map[string]*memFile{}, dirs: map[string][]fs.DirEntry{".": nil}}
}

func (m *memFS) add(name string, data []byte, modTime time.Time) error {
	if !fs.ValidPath(name) || name == "." {
		return fmt.Errorf("bad path %q", name)
	}
	if _, ok := m.dirs[name]; ok || m.files[name] != nil {
		return fmt.Errorf("%s is in it twice", name)
	}
	f := &memFile{name: path.Base(name), data: data, modTime: modTime}
	m.files[name] = f
	var entry fs.DirEntry = f
	for dir := path.Dir(name); ; dir = path.Dir(dir) {
		if m.files[dir] != nil {
			return fmt.Errorf("%s is a file and a folder", dir)
		}
		siblings, seen := m.dirs[dir]
		i, _ := slices.BinarySearchFunc(siblings, entry.Name(), func(e fs.DirEntry, name string) int {
			return strings.Compare(e.Name(), name)
		})
		m.dirs[dir] = slices.Insert(siblings, i, entry)
		if seen {
			return nil
		}
		entry = &memFile{name: path.Base(dir), dir: true}
	}
}

func (m *memFS) find(op, name string) (*memFile, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: op, Path: name, Err: fs.ErrInvalid}
	}
	if f := m.files[name]; f != nil {
		return f, nil
	}
	if _, ok := m.dirs[name]; ok {
		return &memFile{name: path.Base(name), dir: true}, nil
	}
	return nil, &fs.PathError{Op: op, Path: name, Err: fs.ErrNotExist}
}

func (m *memFS) Stat(name string) (fs.FileInfo, error) {
	f, err := m.find("stat", name)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (m *memFS) ReadFile(name string) ([]byte, error) {
	f, err := m.find("read", name)
	if err != nil {
		return nil, err
	}
	if f.dir {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrInvalid}
	}
	return slices.Clone(f.data), nil
}

func (m *memFS) Open(name string) (fs.File, error) {
	f, err := m.find("open", name)
	if err != nil {
		return nil, err
	}
	if f.dir {
		return &openDir{memFile: f, entries: m.dirs[name]}, nil
	}
	return &openFile{Reader: bytes.NewReader(f.data), file: f}, nil
}

type openFile struct {
	*bytes.Reader
	file *memFile
}

func (f *openFile) Stat() (fs.FileInfo, error) { return f.file, nil }
func (f *openFile) Close() error               { return nil }

type openDir struct {
	*memFile
	entries []fs.DirEntry // the ones ReadDir hasn't returned
}

func (d *openDir) Stat() (fs.FileInfo, error) { return d.memFile, nil }
func (d *openDir) Close() error               { return nil }
func (d *openDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: d.name, Err: fs.ErrInvalid}
}

func (d *openDir) ReadDir(n int) ([]fs.DirEntry, error) {
	if n <= 0 {
		n = len(d.entries)
	} else if len(d.entries) == 0 {
		return nil, io.EOF
	}
	n = min(n, len(d.entries))
	out := slices.Clone(d.entries[:n])
	d.entries = d.entries[n:]
	return out, nil
}
