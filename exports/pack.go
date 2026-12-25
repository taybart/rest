package exports

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/taybart/rest/corvid"
	"github.com/taybart/rest/file"
	"github.com/taybart/rest/pack"
	"github.com/zclconf/go-cty/cty"
)

// Pack export (rest -e roost): a server file and the files it uses, in one file
// (see the pack package). The files are found by what the server file and its
// scripts reference w/ a literal path, nothing is evaluated or run (so it
// doesn't need the server's env). What can't be told from that is noted, and
// packed w/ pack { include = [...] } in the server block.

// PackOptions configure ToPack.
type PackOptions struct {
	// Out is the file to write (default the rest file's name, w/ .roost)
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
		now := time.Now()
		for name, gz := range corvid.Files {
			files[pathpkg.Join(pack.LibDir, corvid.Dir, name+".gz")] = pack.File{Data: gz, ModTime: now}
		}
	}
	manifest := pack.Manifest{Entry: filepath.ToSlash(entry), Imports: p.imports, Notes: slices.Clone(p.notes)}
	key := ""
	if p.env != nil {
		if key, err = p.env.encrypt(&manifest, opts); err != nil {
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
		if key != "" {
			p.env.logKey(opts.Log, key)
		}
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
