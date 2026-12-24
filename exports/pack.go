package exports

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	lua "github.com/taybart/midnight"
	"github.com/taybart/midnight/parse"
	"github.com/taybart/rest/corvid"
	"github.com/taybart/rest/file"
	"github.com/taybart/rest/pack"
	"github.com/zclconf/go-cty/cty"
)

// Pack export (rest -e zzz): a server file and the files it uses, in one file
// (see the pack package). The files are found by what the server file and its
// scripts reference w/ a literal path, nothing is evaluated or run (so it
// doesn't need the server's env). What can't be told from that is noted, and
// packed w/ pack { include = [...] } in the server block.

// PackOptions configure ToPack.
type PackOptions struct {
	// Out is the file to write (default the rest file's name, w/ .zzz)
	Out string
	// Log gets a line per packed file, and notes on what isn't packed
	Log io.Writer
	// AskPassword asks for a password to encrypt env vars w/ (nil if there's
	// nobody to ask), it's only used w/ pack { password = true }
	AskPassword func() (string, error)
}

type packer struct {
	// packed path -> path on disk
	files map[string]string
	// corvid is true to pack rest's corvid (corvid = true)
	corvid  bool
	env     *packEnv
	imports map[string]string
	// abs paths that are never packed: tls keys, and the output
	never map[string]bool
	notes []string
	// files scripts open: they could be written to, so they're only noted
	opened []openedFile
}

type openedFile struct{ at, path string }

// ToPack packs the server in filename
func ToPack(filename string, opts PackOptions) error {
	if err := toPack(filename, opts); err != nil {
		return fmt.Errorf("%s: %w", pack.Name, err)
	}
	return nil
}

func toPack(filename string, opts PackOptions) error {
	if filename == "" || filename == "-" {
		return errors.New("needs a file, not stdin")
	}
	if pack.Is(filename) {
		return fmt.Errorf("%s is already packed", filename)
	}
	entry, err := entryPath(filename)
	if err != nil {
		return err
	}
	out := opts.Out
	if out == "" {
		base := filepath.Base(entry)
		out = strings.TrimSuffix(base, filepath.Ext(base)) + pack.Ext
	}
	if _, err := os.Lstat(out); err == nil && !pack.Is(out) {
		return fmt.Errorf("%s exists and isn't a packed server, not replacing it", out)
	}

	p := &packer{files: map[string]string{}, imports: map[string]string{}, never: map[string]bool{}}
	p.skip(out)
	if err := p.server(entry); err != nil {
		return err
	}
	files := make(map[string]pack.File, len(p.files))
	for name, path := range p.files {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[name] = pack.File{Data: data, ModTime: info.ModTime()}
	}
	if p.corvid {
		// (so it keeps the version it was made with, whatever rest runs it)
		files[pathpkg.Join(pack.LibDir, corvid.File)] = pack.File{Data: corvid.Gzipped, ModTime: time.Now()}
	}
	manifest := pack.Manifest{Entry: filepath.ToSlash(entry), Imports: p.imports, Notes: slices.Clone(p.notes)}
	if p.env != nil {
		if err := p.env.encrypt(&manifest, opts); err != nil {
			return err
		}
	}
	if err := writePack(out, manifest, files); err != nil {
		return err
	}

	if opts.Log != nil {
		for _, name := range slices.Sorted(maps.Keys(files)) {
			fmt.Fprintf(opts.Log, "packed %s\n", name)
		}
		for _, note := range p.notes {
			fmt.Fprintf(opts.Log, "note: %s\n", note)
		}
		info, err := os.Stat(out)
		if err != nil {
			return err
		}
		fmt.Fprintf(opts.Log, "%s: %d files, %s\n", out, len(files), size(info.Size()))
	}
	return nil
}

// entryPath is filename relative to the working directory, which has to have
// it (paths in it are relative to that)
func entryPath(filename string) (string, error) {
	abs, err := filepath.Abs(filename)
	if err != nil {
		return "", err
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(wd, abs)
	if err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%s isn't in this folder, run it from the folder it's served from (its paths are relative to that)", filename)
	}
	return rel, nil
}

// writePack replaces out once it's all written
func writePack(out string, m pack.Manifest, files map[string]pack.File) error {
	tmp, err := os.CreateTemp(filepath.Dir(out), "."+pack.Name+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // (it's gone if it was renamed)
	err = pack.Write(tmp, m, files)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), 0o755); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), out)
}

func (p *packer) note(format string, args ...any) {
	if note := fmt.Sprintf(format, args...); !slices.Contains(p.notes, note) {
		p.notes = append(p.notes, note)
	}
}

func (p *packer) skip(path string) {
	if abs, err := filepath.Abs(path); err == nil {
		p.never[abs] = true
	}
}

// server packs the entry, and everything it references
func (p *packer) server(entry string) error {
	root, body, err := parseRest(entry)
	if err != nil {
		return err
	}
	var server *hclsyntax.Body
	for _, b := range body.Blocks {
		if b.Type == "server" {
			server = b.Body
		}
	}
	if server == nil {
		return fmt.Errorf("%s has no server block", entry)
	}

	if attr := server.Attributes["tls"]; attr != nil {
		if path, ok := literal(attr.Expr); ok && path != "" {
			p.skip(path + ".key")
			p.skip(path + ".crt")
			p.note("tls keys aren't packed, %s.key and %s.crt have to be where it runs", path, path)
		} else if !ok {
			p.note("%s: tls keys aren't packed, they have to be where it runs", at(attr.Expr))
		}
	}

	if attr := server.Attributes["corvid"]; attr != nil {
		// (a computed one could be true)
		v, diags := attr.Expr.Value(nil)
		p.corvid = diags.HasErrors() || !v.RawEquals(cty.False)
	}

	// (include first: a file it names is packed even if it looks secret)
	for _, b := range server.Blocks {
		if b.Type != "pack" {
			continue
		}
		// (before anything's packed: the plaintext env never is)
		if p.env, err = parsePackEnv(b.Body); err != nil {
			return err
		}
		if p.env != nil {
			p.skip(p.env.path)
		}
		if attr := b.Body.Attributes["include"]; attr != nil {
			if err := p.include(attr.Expr); err != nil {
				return err
			}
		}
	}

	p.files[filepath.ToSlash(entry)] = entry
	p.scan(entry, root, body)

	imports, err := file.Imports(entry, attrExpr(body, "imports"))
	if err != nil {
		return err
	}
	for _, imp := range imports {
		if err := p.importFile(imp); err != nil {
			return err
		}
	}

	if attr := server.Attributes["directory"]; attr != nil {
		if dir, ok := literal(attr.Expr); !ok {
			p.note("%s: directory isn't a literal path, %s", at(attr.Expr), useInclude)
		} else if dir != "" {
			if err := p.directory(dir); err != nil {
				return err
			}
		}
	}

	for _, o := range p.opened {
		name, ok := packable(o.path)
		if info, err := os.Stat(o.path); ok && err == nil && info.Mode().IsRegular() && p.files[name] == "" {
			p.note("%s: %s isn't packed (it could be written to), %s", o.at, o.path, useInclude)
		}
	}
	return nil
}

const useInclude = "pack files it reads w/ pack { include = [...] } in the server block"

func parseRest(path string) ([]byte, *hclsyntax.Body, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	f, diags := file.ParseHCL(path, src)
	if diags.HasErrors() {
		return nil, nil, diags
	}
	body, ok := f.Body.(*hclsyntax.Body)
	if !ok {
		return nil, nil, fmt.Errorf("could not parse %s", path)
	}
	return src, body, nil
}

func attrExpr(body *hclsyntax.Body, name string) hcl.Expression {
	if attr := body.Attributes[name]; attr != nil {
		return attr.Expr
	}
	return nil
}

func at(expr hcl.Expression) string {
	r := expr.Range()
	return fmt.Sprintf("%s:%d", r.Filename, r.Start.Line)
}

// literal is the value of a string that doesn't need evaluating
func literal(expr hcl.Expression) (string, bool) {
	v, diags := expr.Value(nil)
	if diags.HasErrors() || v.IsNull() || !v.IsKnown() || v.Type() != cty.String {
		return "", false
	}
	return v.AsString(), true
}

// literalList is a list of strings that don't need evaluating (name and what
// are for the error)
func literalList(expr hcl.Expression, name, what string) ([]string, error) {
	val, diags := expr.Value(nil)
	if diags.HasErrors() || val.IsNull() || !(val.Type().IsTupleType() || val.Type().IsListType()) {
		return nil, fmt.Errorf("%s: %s must be a list of %s (it isn't evaluated)", at(expr), name, what)
	}
	var out []string
	for it := val.ElementIterator(); it.Next(); {
		_, v := it.Element()
		if v.IsNull() || v.Type() != cty.String {
			return nil, fmt.Errorf("%s: %s must be a list of %s", at(expr), name, what)
		}
		out = append(out, v.AsString())
	}
	return out, nil
}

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

// scan packs what a rest file reads: read()s, and what its scripts load
func (p *packer) scan(path string, src []byte, body *hclsyntax.Body) {
	hclsyntax.VisitAll(body, func(node hclsyntax.Node) hcl.Diagnostics {
		call, ok := node.(*hclsyntax.FunctionCallExpr)
		if !ok || call.Name != "read" || len(call.Args) != 1 {
			return nil
		}
		if target, ok := literal(call.Args[0]); ok {
			p.add(at(call), target)
		} else {
			p.note("%s: read() path isn't a literal, %s", at(call), useInclude)
		}
		return nil
	})
	p.scanScript(path, string(src))
}

var loadCall = regexp.MustCompile(`\b(require|dofile|loadfile|io\.open|io\.lines|io\.input)\b\s*(\(|,)?\s*`)

// scanScript packs the modules a script loads. src can also be a whole rest
// file: this looks for calls in the text, so it finds the ones in any string
func (p *packer) scanScript(path, src string) {
	for _, m := range loadCall.FindAllStringSubmatchIndex(src, -1) {
		fn := src[m[2]:m[3]]
		called := m[4] >= 0 && src[m[4]] == '('
		line := fmt.Sprintf("%s:%d", path, 1+strings.Count(src[:m[0]], "\n"))
		arg, ok := scriptString(src[m[1]:])
		if !ok {
			if called && !strings.HasPrefix(src[m[1]:], ")") {
				p.note("%s: %s() path isn't a literal, %s", line, fn, useInclude)
			}
			continue
		}
		switch fn {
		case "require":
			if file := findModule(arg); file != "" {
				p.add(line, file)
			} // (else it's built in, or missing without packing too)
		case "dofile", "loadfile":
			p.add(line, arg)
		default:
			p.opened = append(p.opened, openedFile{line, arg})
		}
	}
}

// scriptString is the string src starts with (its quotes can be escaped, in an
// hcl string). It's false if it's not all of a literal: "a" .. b, or "{a}"
func scriptString(src string) (string, bool) {
	src = strings.TrimPrefix(src, `\`)
	if src == "" || (src[0] != '"' && src[0] != '\'') {
		return "", false
	}
	quote := src[:1]
	str, after, ok := strings.Cut(src[1:], quote)
	str = strings.TrimSuffix(str, `\`)
	if !ok || strings.ContainsAny(str, "\n{\\") || strings.HasPrefix(strings.TrimSpace(after), "..") {
		return "", false
	}
	return str, true
}

// findModule is the file require(module) loads, "" if there's none
func findModule(module string) string {
	patterns := os.Getenv(lua.LuaPath)
	if patterns == "" {
		patterns = lua.LuaPathDefault
	}
	patterns = strings.ReplaceAll(patterns, ";;", ";"+lua.LuaPathDefault+";")
	module = strings.ReplaceAll(module, ".", string(filepath.Separator))
	for pattern := range strings.SplitSeq(patterns, ";") {
		candidates := []string{pattern}
		if stem, ok := strings.CutSuffix(pattern, ".lua"); ok {
			for _, ext := range parse.Extensions {
				candidates = append(candidates, stem+ext)
			}
		}
		for _, c := range candidates {
			path := strings.ReplaceAll(c, "?", module)
			if info, err := os.Stat(path); path != "" && err == nil && !info.IsDir() {
				return path
			}
		}
	}
	return ""
}
