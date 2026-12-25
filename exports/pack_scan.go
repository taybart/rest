package exports

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	lua "github.com/taybart/midnight"
	"github.com/taybart/midnight/parse"
	"github.com/taybart/rest/file"
	"github.com/zclconf/go-cty/cty"
)

// Finding what files reference, w/o evaluating them (see pack.go)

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
