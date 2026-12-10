package file

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/taybart/rest/request"
	"github.com/zclconf/go-cty/cty"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

type Local struct {
	Name string
	Expr hcl.Expression

	DeclRange hcl.Range
}

// namespaces evaluated together, so locals and schemas can reference each
// other
var namespaces = []string{"locals", "schemas"}

type varDef struct {
	ns, name string
	attr     *hcl.Attribute
}

func (d *varDef) key() string { return d.ns + "." + d.name }

// decodeLocals evaluates every locals and schemas block.
//
//   - Definitions can reference each other in any order, across blocks and
//     imported files, they're evaluated dependencies first.
//   - A name can only be defined once per file.
//   - The importing file overrides its imports, and a later import overrides
//     an earlier one. A library can also use a local it never defines and
//     leave it to the file importing it.
func (p *Parser) decodeLocals() error {
	// reset locals and remake context
	p.Locals = map[string]cty.Value{}
	p.Schemas = map[string]cty.Value{}
	p.ImportLocals = map[string]map[string]cty.Value{}
	p.makeContext()

	var diags hcl.Diagnostics
	defs := map[string]*varDef{}
	collect := func(ns string, bodies []hcl.Body) {
		for _, body := range bodies {
			attrs, d := body.JustAttributes()
			diags = append(diags, d...)
			for name, attr := range attrs {
				if !hclsyntax.ValidIdentifier(name) {
					diags = append(diags, &hcl.Diagnostic{
						Severity: hcl.DiagError,
						Summary:  "Invalid " + ns + " name",
						Detail:   "invalid id",
						Subject:  &attr.NameRange,
					})
					continue
				}
				def := &varDef{ns: ns, name: name, attr: attr}
				// an import's own locals are also imports.<namespace>.<name>,
				// whatever overrides them in locals
				if importNS, ok := p.importNames[attr.NameRange.Filename]; ok && ns == "locals" {
					own := &varDef{ns: "imports." + importNS, name: name, attr: attr}
					defs[own.key()] = own
				}
				prev, ok := defs[def.key()]
				if !ok {
					defs[def.key()] = def
					continue
				}
				prevFile, file := prev.attr.NameRange.Filename, attr.NameRange.Filename
				if prevFile == file {
					diags = append(diags, &hcl.Diagnostic{
						Severity: hcl.DiagError,
						Summary:  "Duplicate " + ns + " definition",
						Detail: fmt.Sprintf("%s is already defined at %s, a name can only be defined once per file",
							def.key(), prev.attr.NameRange),
						Subject: &attr.NameRange,
					})
					continue
				}
				if p.fileRank[file] > p.fileRank[prevFile] {
					defs[def.key()] = def
				}
			}
		}
	}
	collect("locals", bodies(p.Root.Locals))
	collect("schemas", bodies(p.Root.Schemas))
	p.localExprs = map[string]hcl.Expression{}
	for k, def := range defs {
		p.localExprs[k] = def.attr.Expr
	}

	if !diags.HasErrors() {
		diags = append(diags, p.evalDefs(defs)...)
	}
	if diags.HasErrors() {
		p.writeDiags(diags)
		return errors.New("failed to decode locals")
	}
	return nil
}

func bodies(blocks []*struct {
	Body hcl.Body `hcl:",remain"`
}) []hcl.Body {
	out := make([]hcl.Body, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, b.Body)
	}
	return out
}

func (p *Parser) evalDefs(defs map[string]*varDef) hcl.Diagnostics {
	const (
		visiting = 1
		done     = 2
	)
	state := map[string]int{}
	// a definition is evaluated once, as locals.x and imports.<ns>.x
	vals := map[*hcl.Attribute]cty.Value{}
	var visit func(key string, path []string) hcl.Diagnostics
	visit = func(key string, path []string) hcl.Diagnostics {
		def := defs[key]
		switch state[key] {
		case done:
			return nil
		case visiting:
			return hcl.Diagnostics{{
				Severity: hcl.DiagError,
				Summary:  "Definitions reference each other",
				Detail:   "can't depend on itself: " + strings.Join(append(path, key), " -> "),
				Subject:  &def.attr.NameRange,
			}}
		}
		state[key] = visiting
		for _, dep := range refs(def.attr.Expr) {
			if _, ok := defs[dep]; ok {
				if diags := visit(dep, append(path, key)); diags.HasErrors() {
					return diags
				}
			}
		}
		val, ok := vals[def.attr]
		if !ok {
			var diags hcl.Diagnostics
			val, diags = def.attr.Expr.Value(p.Ctx)
			if diags.HasErrors() {
				return diags
			}
			vals[def.attr] = val
		}
		if importNS, ok := strings.CutPrefix(def.ns, "imports."); ok {
			if p.ImportLocals[importNS] == nil {
				p.ImportLocals[importNS] = map[string]cty.Value{}
			}
			p.ImportLocals[importNS][def.name] = val
		} else if def.ns == "schemas" {
			// a schema carries its name so exports can keep it
			b, err := ctyjson.SimpleJSONValue{Value: val}.MarshalJSON()
			if err != nil {
				return hcl.Diagnostics{{
					Severity: hcl.DiagError,
					Summary:  "Invalid schema",
					Detail:   err.Error(),
					Subject:  &def.attr.NameRange,
				}}
			}
			p.Schemas[def.name] = cty.StringVal(request.NamedToken(def.name, string(b)))
		} else {
			p.Locals[def.name] = val
		}
		p.updateLocalsContext()
		state[key] = done
		return nil
	}

	keys := make([]string, 0, len(defs))
	for k := range defs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	used := p.importRefs()
	for _, k := range keys {
		// an import's own locals are only evaluated when they're referenced,
		// one that's overridden may need a local only the importer would set
		if strings.HasPrefix(k, "imports.") && !used[k] {
			continue
		}
		if diags := visit(k, nil); diags.HasErrors() {
			return diags
		}
	}
	return nil
}

// refs lists the definitions an expression reads: locals.x, schemas.x,
// imports.ns.x, or any of them with ["x"]
func refs(expr hcl.Expression) []string {
	var out []string
	for _, t := range expr.Variables() {
		root := t.RootName()
		if root == "imports" {
			if len(t) >= 3 {
				ns, ok1 := traverseName(t[1])
				name, ok2 := traverseName(t[2])
				if ok1 && ok2 {
					out = append(out, "imports."+ns+"."+name)
				}
			}
			continue
		}
		known := false
		for _, ns := range namespaces {
			known = known || root == ns
		}
		if !known || len(t) < 2 {
			continue
		}
		switch step := t[1].(type) {
		case hcl.TraverseAttr:
			out = append(out, root+"."+step.Name)
		case hcl.TraverseIndex:
			if step.Key.Type() == cty.String && step.Key.IsKnown() && !step.Key.IsNull() {
				out = append(out, root+"."+step.Key.AsString())
			}
		}
	}
	return out
}

// SchemaValues returns what each schemas block entry holds (the matcher
// without its name), for exports that define schemas by name
func (p *Parser) SchemaValues() map[string]any {
	out := map[string]any{}
	for name, val := range p.Schemas {
		if val.IsNull() || !val.IsWhollyKnown() || val.Type() != cty.String {
			continue
		}
		if _, inner, ok := request.CutNamed(val.AsString()); ok {
			out[name] = inner
		}
	}
	return out
}

// traverseName is the name in .x or ["x"]
func traverseName(step hcl.Traverser) (string, bool) {
	switch step := step.(type) {
	case hcl.TraverseAttr:
		return step.Name, true
	case hcl.TraverseIndex:
		if step.Key.Type() == cty.String && step.Key.IsKnown() && !step.Key.IsNull() {
			return step.Key.AsString(), true
		}
	}
	return "", false
}

// importRefs is every imports.<ns>.<name> read anywhere in the parsed files
// (requests, servers, ...), locals referencing them are found by refs
func (p *Parser) importRefs() map[string]bool {
	used := map[string]bool{}
	for _, f := range p.Files {
		body, ok := f.Body.(*hclsyntax.Body)
		if !ok {
			continue
		}
		hclsyntax.VisitAll(body, func(n hclsyntax.Node) hcl.Diagnostics {
			if expr, ok := n.(*hclsyntax.ScopeTraversalExpr); ok {
				for _, ref := range refs(expr) {
					if strings.HasPrefix(ref, "imports.") {
						used[ref] = true
					}
				}
			}
			return nil
		})
	}
	return used
}
