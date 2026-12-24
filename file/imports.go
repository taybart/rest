package file

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/taybart/rest/nest"
	"github.com/zclconf/go-cty/cty"
)

// libPrefix marks an import found on the lib path instead of next to the
// importing file: "lib:work/auth" -> <lib dir>/work/auth.rest
const libPrefix = "lib:"

// importSpec is one entry of imports = [...]: "path" or { alias = "path" }
type importSpec struct {
	// raw is the entry as written, for errors
	raw string
	// ref is the path as written
	ref string
	// path is the resolved file to read
	path string
	// namespace prefixes the import's request labels (namespace::label): the
	// file's base name without its extension, or the alias
	namespace string
	// aliased imports are namespaced even when namespace_imports is off
	aliased bool
}

// parseImports reads imports = [...], each entry is a path or an object with
// one key, the alias: { pauth = "lib:personal/auth" }. Paths starting with
// lib: are looked for in the lib dirs, others are relative to the importing
// file unless they're absolute or start with ~/
func parseImports(importer string, expr hcl.Expression) ([]importSpec, error) {
	if expr == nil {
		return nil, nil
	}
	val, diags := expr.Value(nil)
	if diags.HasErrors() {
		return nil, fmt.Errorf("imports: %s", diags.Error())
	}
	if val.IsNull() {
		return nil, nil
	}
	at := expr.Range().String()
	if !val.IsWhollyKnown() || !(val.Type().IsTupleType() || val.Type().IsListType()) {
		return nil, fmt.Errorf("%s: imports must be a list of paths or { alias = path }", at)
	}
	specs := []importSpec{}
	for it := val.ElementIterator(); it.Next(); {
		_, v := it.Element()
		spec, err := importEntry(importer, v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", at, err)
		}
		specs = append(specs, spec)
	}
	return specs, nil
}

func importEntry(importer string, v cty.Value) (importSpec, error) {
	spec := importSpec{}
	var imp string
	switch {
	case v.IsNull():
		return spec, errors.New("imports: null entry")
	case v.Type() == cty.String:
		imp = v.AsString()
		spec.raw = fmt.Sprintf("%q", imp)
	case v.Type().IsObjectType() || v.Type().IsMapType():
		// keys of an object come out sorted, so more than one would lose the
		// import order
		if v.LengthInt() != 1 {
			return spec, errors.New(`imports: an alias is one key per entry, { alias = "path" }`)
		}
		for it := v.ElementIterator(); it.Next(); {
			k, p := it.Element()
			if p.IsNull() || p.Type() != cty.String {
				return spec, fmt.Errorf("imports: %s must be a path", k.AsString())
			}
			spec.namespace = k.AsString()
			spec.aliased = true
			imp = p.AsString()
		}
		if strings.ContainsAny(spec.namespace, " \t:/") {
			return spec, fmt.Errorf("imports: bad alias %q", spec.namespace)
		}
		spec.raw = fmt.Sprintf("{ %s = %q }", spec.namespace, imp)
	default:
		return spec, fmt.Errorf("imports: %s isn't a path or { alias = path }", v.Type().FriendlyName())
	}

	spec.ref = imp
	if path, ok := nest.Import(imp); ok {
		spec.path = path
	} else if name, ok := strings.CutPrefix(imp, libPrefix); ok {
		path, err := resolveLib(name)
		if err != nil {
			return spec, err
		}
		spec.path = path
	} else {
		spec.path = resolveImport(importer, imp)
	}

	if spec.namespace == "" {
		base := filepath.Base(spec.path)
		spec.namespace = strings.TrimSuffix(base, filepath.Ext(base))
	}
	return spec, nil
}

// Import is one entry of a file's imports
type Import struct {
	// Ref is the path as written, Path the file it is
	Ref, Path string
	// Lib is true for lib: imports
	Lib bool
}

// Imports are the files that a file's imports = [...] (expr, or nil) are
func Imports(filename string, expr hcl.Expression) ([]Import, error) {
	specs, err := parseImports(filename, expr)
	if err != nil {
		return nil, err
	}
	out := make([]Import, len(specs))
	for i, s := range specs {
		out[i] = Import{Ref: s.ref, Path: s.path, Lib: strings.HasPrefix(s.ref, libPrefix)}
	}
	return out, nil
}

// resolveImport finds an import relative to the file importing it, unless it
// is absolute or starts with ~/
func resolveImport(importer, imp string) string {
	imp = expandHome(imp)
	if filepath.IsAbs(imp) {
		return imp
	}
	return filepath.Join(filepath.Dir(importer), imp)
}

// libDirs is where lib: imports are looked for, in order: each entry of
// $REST_LIB (a list like $PATH), then $XDG_CONFIG_HOME/rest/lib (by default
// ~/.config/rest/lib, on macOS too)
func libDirs() []string {
	dirs := []string{}
	for _, d := range filepath.SplitList(os.Getenv("REST_LIB")) {
		if d != "" {
			dirs = append(dirs, expandHome(d))
		}
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		config = expandHome("~/.config")
	}
	return append(dirs, filepath.Join(config, "rest", "lib"))
}

// resolveLib finds name in the lib dirs, the first match wins. ".rest" is
// added when name has no extension
func resolveLib(name string) (string, error) {
	if name == "" || filepath.IsAbs(name) || strings.HasPrefix(name, "~") {
		return "", fmt.Errorf("import %s%s: lib imports are relative to the lib dir", libPrefix, name)
	}
	file := filepath.FromSlash(name)
	if filepath.Ext(file) == "" {
		file += ".rest"
	}
	dirs := libDirs()
	for _, dir := range dirs {
		path := filepath.Join(dir, file)
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}
	return "", fmt.Errorf("import %s%s: not found in %s (set REST_LIB to add dirs)",
		libPrefix, name, strings.Join(dirs, ", "))
}

// setImportNames gives each imported file its namespace for imports.*. Two
// files can only share a namespace when neither is namespaced (that's checked
// with the requests), then neither gets imports.<namespace>
func (p *Parser) setImportNames(imports []importSpec) {
	files := map[string]string{}
	taken := map[string]bool{}
	for _, spec := range imports {
		if prev, ok := files[spec.namespace]; ok && prev != spec.path {
			taken[spec.namespace] = true
		}
		files[spec.namespace] = spec.path
	}
	for ns, file := range files {
		if !taken[ns] {
			p.importNames[file] = ns
		}
	}
}

// importsValue is imports.<namespace>.<name>, every namespace is there even
// before its locals are evaluated
func (p *Parser) importsValue() cty.Value {
	if len(p.importNames) == 0 {
		return cty.EmptyObjectVal
	}
	out := map[string]cty.Value{}
	for _, ns := range p.importNames {
		out[ns] = cty.EmptyObjectVal
		if vals := p.ImportLocals[ns]; len(vals) > 0 {
			out[ns] = cty.ObjectVal(vals)
		}
	}
	return cty.ObjectVal(out)
}
