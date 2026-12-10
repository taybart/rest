package file

import (
	"bytes"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	restlua "github.com/taybart/rest/lua"
	"github.com/zclconf/go-cty/cty"
)

// scriptLang picks the lang for a script from its heredoc marker (<<MN or
// <<MIDNIGHT) or a read("./x.mn") extension, then config.default_language,
// then lua. A script that's a local (locals.x, imports.ns.x) or a list with
// them gets the lang from the local's definition. A script's parts are joined
// into one, so parts in different langs are an error.
func (p *Parser) scriptLang(expr hcl.Expression) (string, error) {
	langs := map[string]bool{}
	p.heredocLangs(expr, langs, map[string]bool{})
	switch len(langs) {
	case 0:
	case 1:
		for lang := range langs {
			return lang, nil
		}
	default:
		names := make([]string, 0, len(langs))
		for lang := range langs {
			names = append(names, lang)
		}
		sort.Strings(names)
		return "", fmt.Errorf("%s: a script's parts are joined into one, they can't mix %s",
			expr.Range(), strings.Join(names, " and "))
	}
	if p.Config.DefaultLanguage != "" {
		if lang := restlua.LangFromName(p.Config.DefaultLanguage); lang != "" {
			return lang, nil
		}
	}
	return restlua.LangLua, nil
}

// heredocLangs adds the langs expr says it's in to langs: a heredoc's marker,
// read()'s extension, and those of the locals it's made of (seen stops loops)
func (p *Parser) heredocLangs(expr hcl.Expression, langs, seen map[string]bool) {
	if expr == nil {
		return
	}
	if tuple, ok := expr.(*hclsyntax.TupleConsExpr); ok {
		for _, e := range tuple.Exprs {
			p.heredocLangs(e, langs, seen)
		}
		return
	}
	if call, ok := expr.(*hclsyntax.FunctionCallExpr); ok {
		if call.Name != "read" || len(call.Args) != 1 {
			return
		}
		path, diags := call.Args[0].Value(p.Ctx)
		if diags.HasErrors() || !path.IsKnown() || path.IsNull() || path.Type() != cty.String {
			return
		}
		if lang := restlua.LangFromName(strings.TrimPrefix(filepath.Ext(path.AsString()), ".")); lang != "" {
			langs[lang] = true
		}
		return
	}
	if lang := p.heredocMarker(expr); lang != "" {
		langs[lang] = true
		return
	}
	// a local, or a template of them ("${locals.a}")
	for _, ref := range refs(expr) {
		if seen[ref] {
			continue
		}
		seen[ref] = true
		p.heredocLangs(p.localExprs[ref], langs, seen)
	}
}

// heredocMarker is the lang of a heredoc's marker, <<MN, <<-LUA
func (p *Parser) heredocMarker(expr hcl.Expression) string {
	rng := expr.Range()
	f, ok := p.Files[rng.Filename]
	if !ok || rng.Start.Byte >= len(f.Bytes) {
		return ""
	}
	src, ok := bytes.CutPrefix(f.Bytes[rng.Start.Byte:], []byte("<<"))
	if !ok {
		return ""
	}
	src = bytes.TrimPrefix(src, []byte("-"))
	end := bytes.IndexAny(src, "\r\n")
	if end < 0 {
		return ""
	}
	return restlua.LangFromName(string(src[:end]))
}
