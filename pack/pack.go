// Package pack is a server in one file: a .rest file and the files it uses,
// which run from memory (nothing is unpacked).
//
// It's a zip with a #! line in front, so it can be run (./server.zzz), and a
// manifest (pack.json). Paths in it are relative to the folder it was packed
// from, which is what read(), directory, require and io.open are relative to.
//
// Reads look in the packed server, then on disk. Writes go to disk, relative to the
// working directory, which stays where rest was started.
package pack

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	lua "github.com/taybart/midnight"
)

const (
	// Name is what packed servers are called for now: rest -e <Name>, and their
	// extension. (Everything else is named "pack", so this can change.)
	Name = "zzz"
	Ext  = "." + Name
	// LibDir has the imports from outside of the packed folder
	LibDir = "_lib"

	manifestName = "pack.json"
	version      = 1
	shebang      = "#!/usr/bin/env -S rest -s -f\n"
	zipMagic     = "PK\x03\x04"
)

// Manifest is pack.json
type Manifest struct {
	Version int `json:"version"`
	// Entry is the packed .rest file to run
	Entry string `json:"entry"`
	// Imports are where the entry's imports from outside of the packed folder
	// are, by what's in its imports = [...] (ex. "lib:work/auth")
	Imports map[string]string `json:"imports,omitempty"`
	// Notes are what packing said about files that aren't in it
	Notes []string `json:"notes,omitempty"`
	// Env are encrypted env vars, by name, and EnvKey is a key that opens them,
	// encrypted w/ a password (see env.go)
	Env    map[string]string `json:"env,omitempty"`
	EnvKey string            `json:"env_key,omitempty"`
}

// Pack is a loaded packed server
type Pack struct {
	Manifest
	fs *memFS
}

// Files are the packed server's files
func (n *Pack) Files() fs.FS { return n.fs }

// Is checks if the file at path is a packed server (by its content)
func Is(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, len(shebang)+len(zipMagic))
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	if bytes.HasPrefix(head, []byte("#!")) {
		// (another #! line is fine if it isn't longer, ex. an absolute path)
		_, head, _ = bytes.Cut(head, []byte("\n"))
	}
	return bytes.HasPrefix(head, []byte(zipMagic))
}

// Open loads the packed server at path into memory
func Open(path string) (*Pack, error) {
	n, err := open(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return n, nil
}

func open(path string) (*Pack, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	z, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
	if err != nil {
		return nil, err
	}
	n := &Pack{fs: newMemFS()}
	for _, f := range z.File {
		if f.FileInfo().IsDir() {
			continue
		}
		data, err := readZipFile(f)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		if f.Name == manifestName {
			if err := json.Unmarshal(data, &n.Manifest); err != nil {
				return nil, fmt.Errorf("%s: %w", manifestName, err)
			}
			continue
		}
		if err := n.fs.add(f.Name, data, f.Modified); err != nil {
			return nil, err
		}
	}
	switch {
	case n.Version == 0:
		return nil, errors.New("not a packed server, it has no " + manifestName)
	case n.Version > version:
		return nil, errors.New("made by a newer version of rest")
	case n.fs.files[n.Entry] == nil:
		return nil, fmt.Errorf("its entry %q is missing", n.Entry)
	}
	return n, nil
}

func readZipFile(f *zip.File) ([]byte, error) {
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}

// File is a file to pack
type File struct {
	Data    []byte
	ModTime time.Time
}

// Write packs files, by their path in the packed server (m's version is set)
func Write(w io.Writer, m Manifest, files map[string]File) error {
	m.Version = version
	manifest, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if _, ok := files[manifestName]; ok {
		return errors.New(manifestName + " is the packed server's own file, it can't be packed")
	}
	if _, err := io.WriteString(w, shebang); err != nil {
		return err
	}
	z := zip.NewWriter(w)
	z.SetOffset(int64(len(shebang)))
	add := func(name string, f File) error {
		zf, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: f.ModTime})
		if err != nil {
			return err
		}
		_, err = zf.Write(f.Data)
		return err
	}
	if err := add(manifestName, File{Data: append(manifest, '\n')}); err != nil {
		return err
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if err := add(name, files[name]); err != nil {
			return err
		}
	}
	return z.Close()
}

var current atomic.Pointer[Pack]

// Use makes files come from n before the disk: read(), imports, directory, and
// what scripts read. It's for the whole process, nil goes back to only the
// disk.
func Use(n *Pack) {
	current.Store(n)
	if n == nil {
		lua.SetFS(nil)
	} else {
		lua.SetFS(n.fs)
	}
}

// ReadFile is os.ReadFile, w/ the files of the packed server in use
func ReadFile(path string) ([]byte, error) {
	if n := current.Load(); n != nil {
		if f := n.fs.files[clean(path)]; f != nil {
			return slices.Clone(f.data), nil
		}
	}
	return os.ReadFile(path)
}

// Import is where the packed server in use has an import from outside of the packed
// folder (ok is false if it doesn't)
func Import(ref string) (path string, ok bool) {
	if n := current.Load(); n != nil {
		path, ok = n.Imports[ref]
	}
	return path, ok
}

// Dir is a folder of the packed server in use (ok is false if it doesn't have it)
func Dir(dir string) (sub fs.FS, ok bool) {
	n := current.Load()
	if n == nil {
		return nil, false
	}
	name := clean(dir)
	if _, ok := n.fs.dirs[name]; !ok {
		return nil, false
	}
	sub, err := fs.Sub(n.fs, name)
	return sub, err == nil
}

func clean(path string) string {
	return filepath.ToSlash(filepath.Clean(path))
}
