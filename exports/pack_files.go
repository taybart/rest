package exports

import (
	"fmt"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/taybart/midnight/parse"
	"github.com/taybart/rest/file"
	"github.com/taybart/rest/pack"
)

// Which files are packed, and what they're named in the packed server (see pack.go)

// packable is path's name in a packed server, if it can be in one: absolute and ~/ paths
// are the machine's, and ones above the working directory have no place in it
func packable(path string) (string, bool) {
	if strings.HasPrefix(path, "~") || !filepath.IsLocal(path) {
		return "", false
	}
	return filepath.ToSlash(filepath.Clean(path)), true
}

// secret files are only packed if include names them
func secret(name string) bool {
	base := pathpkg.Base(name)
	return base == ".env" || strings.HasPrefix(base, ".env.")
}

// add packs a file something references (from is what, for notes)
func (p *packer) add(from, path string) {
	name, ok := packable(path)
	if !ok {
		p.note("%s: %s isn't packed, it has to be where it runs (it's not in this folder)", from, path)
		return
	}
	if p.files[name] != "" {
		return
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		p.note("%s: %s isn't packed, it's not a file here", from, path)
		return
	}
	if secret(name) {
		p.note("%s: %s isn't packed (it could have secrets), it has to be where it runs", from, path)
		return
	}
	if !p.put(name, path) {
		p.note("%s: %s isn't packed, it's never packed as is", from, path)
	}
}

// put packs a file, and what it references if it's a script. It's false if
// it's one that's never packed
func (p *packer) put(name, path string) bool {
	if abs, err := filepath.Abs(path); err != nil || p.never[abs] {
		return false
	}
	if p.files[name] != "" {
		return true
	}
	p.files[name] = path
	switch ext := filepath.Ext(path); {
	case ext == ".rest":
		if src, body, err := parseRest(path); err == nil {
			p.scan(path, src, body)
		}
	case ext == ".lua" || slices.Contains(parse.Extensions, ext):
		if src, err := os.ReadFile(path); err == nil {
			p.scanScript(path, string(src))
		}
	}
	return true
}

func (p *packer) importFile(imp file.Import) error {
	if strings.HasPrefix(imp.Ref, "~") || filepath.IsAbs(imp.Ref) {
		p.note("import %s isn't packed, it has to be where it runs", imp.Ref)
		return nil
	}
	if info, err := os.Stat(imp.Path); err != nil {
		return err
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("import %s isn't a file", imp.Ref)
	}
	if name, ok := packable(imp.Path); ok && !imp.Lib {
		p.put(name, imp.Path)
		return nil
	}
	// from outside of the folder: its base name is kept, that's its namespace
	base := filepath.Base(imp.Path)
	name := pathpkg.Join(pack.LibDir, base)
	for i := 2; p.files[name] != "" && p.files[name] != imp.Path; i++ {
		name = pathpkg.Join(pack.LibDir, fmt.Sprint(i), base)
	}
	p.put(name, imp.Path)
	p.imports[imp.Ref] = name
	return nil
}

// walk calls fn w/ the files in dir, w/o .DS_Store and .git
func (p *packer) walk(dir string, fn func(name, path string)) error {
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == ".git":
			return filepath.SkipDir
		case d.IsDir() || d.Name() == ".DS_Store":
			return nil
		}
		info, err := os.Stat(path) // (follows links, like serving it does)
		if err != nil || !info.Mode().IsRegular() {
			p.note("%s isn't packed, it's not a file (or it's a link to a folder)", path)
			return nil
		}
		fn(filepath.ToSlash(filepath.Clean(path)), path)
		return nil
	})
}

// directory packs the server's directory. Its files are only sent, so they
// aren't scanned
func (p *packer) directory(dir string) error {
	if _, ok := packable(dir); !ok {
		p.note("directory %s isn't packed, it has to be where it runs (it's not in this folder)", dir)
		return nil
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return fmt.Errorf("directory %s isn't a folder here, run it from the folder it's served from", dir)
	}
	return p.walk(dir, func(name, path string) {
		abs, _ := filepath.Abs(path)
		if p.files[name] != "" || p.never[abs] {
			return
		}
		if secret(name) {
			p.note("%s isn't packed, it could have secrets", path)
			return
		}
		p.files[name] = path
	})
}

// include packs pack { include = [...] }: files, folders, and globs (** is any
// number of folders)
func (p *packer) include(expr hcl.Expression) error {
	patterns, err := literalList(expr, "include", "paths")
	if err != nil {
		return err
	}
	for _, pattern := range patterns {
		name, ok := packable(pattern)
		if !ok {
			return fmt.Errorf("%s: include %q isn't in this folder", at(expr), pattern)
		}
		found := false
		if info, err := os.Stat(name); err == nil && info.Mode().IsRegular() {
			found = p.put(name, name) // named, so even a secret one
		} else {
			// a folder is everything in it, a glob is looked for in the folders
			// before its first *
			dir, match := name, func(string) bool { return true }
			if err != nil {
				re := globRegexp(name)
				match = re.MatchString
				if dir, _, _ = strings.Cut(name, "*"); true {
					dir = pathpkg.Dir(dir + "x")
				}
			}
			if _, err := os.Stat(dir); err == nil {
				if err := p.walk(dir, func(name, path string) {
					if !match(name) {
						return
					}
					if secret(name) {
						p.note("%s isn't packed (it could have secrets), name it in include if it should be", path)
						return
					}
					if p.put(name, path) {
						found = true
					}
				}); err != nil {
					return err
				}
			}
		}
		if !found {
			return fmt.Errorf("%s: include %q doesn't match a file that can be packed", at(expr), pattern)
		}
	}
	return nil
}

func globRegexp(glob string) *regexp.Regexp {
	var re strings.Builder
	re.WriteString("^")
	for glob != "" {
		switch {
		case strings.HasPrefix(glob, "**/"):
			re.WriteString("(?:.*/)?")
			glob = glob[3:]
		case strings.HasPrefix(glob, "**"):
			re.WriteString(".*")
			glob = glob[2:]
		case glob[0] == '*':
			re.WriteString("[^/]*")
			glob = glob[1:]
		default:
			n := strings.IndexByte(glob, '*')
			if n < 0 {
				n = len(glob)
			}
			re.WriteString(regexp.QuoteMeta(glob[:n]))
			glob = glob[n:]
		}
	}
	re.WriteString("$")
	return regexp.MustCompile(re.String())
}
