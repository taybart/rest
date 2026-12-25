package imports

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
)

/*** token helpers ***/

const (
	hclsyntaxIdent   = hclsyntax.TokenIdent
	hclsyntaxDot     = hclsyntax.TokenDot
	hclsyntaxComment = hclsyntax.TokenComment
)

// is.<rule>
func is(rule string) hclwrite.Tokens {
	return hclwrite.Tokens{
		{Type: hclsyntaxIdent, Bytes: []byte("is")},
		{Type: hclsyntaxDot, Bytes: []byte(".")},
		{Type: hclsyntaxIdent, Bytes: []byte(rule)},
	}
}

// is("<rule>")
func isCall(rule string) hclwrite.Tokens {
	return hclwrite.TokensForFunctionCall("is", hclwrite.TokensForValue(cty.StringVal(rule)))
}

func fn(name string, args ...hclwrite.Tokens) hclwrite.Tokens {
	return hclwrite.TokensForFunctionCall(name, args...)
}

func traversal(parts ...string) hclwrite.Tokens {
	var toks hclwrite.Tokens
	for i, p := range parts {
		if i > 0 {
			toks = append(toks, &hclwrite.Token{Type: hclsyntaxDot, Bytes: []byte(".")})
		}
		toks = append(toks, &hclwrite.Token{Type: hclsyntaxIdent, Bytes: []byte(p)})
	}
	return toks
}

// baseURL writes "${locals.base}<path>" with path escaped for hcl
func baseURL(path string) hclwrite.Tokens {
	lit := hclwrite.TokensForValue(cty.StringVal(path)).Bytes() // "..." with ${ escaped
	src := `"${locals.base}` + string(lit[1:])
	return hclwrite.Tokens{{Type: hclsyntaxIdent, Bytes: []byte(src)}}
}

var hclIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// key writes an object key bare when hcl allows it, quoted otherwise
func key(k string) hclwrite.Tokens {
	if hclIdent.MatchString(k) && k != "null" && k != "true" && k != "false" {
		return hclwrite.TokensForIdentifier(k)
	}
	return hclwrite.TokensForValue(cty.StringVal(k))
}

// literal writes a decoded json value as an hcl literal
func literal(v any) hclwrite.Tokens {
	switch v := v.(type) {
	case map[string]any:
		attrs := make([]hclwrite.ObjectAttrTokens, 0, len(v))
		for _, k := range sortedKeys(v) {
			attrs = append(attrs, hclwrite.ObjectAttrTokens{Name: key(k), Value: literal(v[k])})
		}
		return hclwrite.TokensForObject(attrs)
	case []any:
		elems := make([]hclwrite.Tokens, 0, len(v))
		for _, e := range v {
			elems = append(elems, literal(e))
		}
		return hclwrite.TokensForTuple(elems)
	case string:
		return hclwrite.TokensForValue(cty.StringVal(v))
	case json.Number:
		if n, err := cty.ParseNumberVal(v.String()); err == nil {
			return hclwrite.TokensForValue(n)
		}
	case bool:
		return hclwrite.TokensForValue(cty.BoolVal(v))
	case float64:
		return hclwrite.TokensForValue(cty.NumberFloatVal(v))
	}
	return hclwrite.TokensForValue(cty.NullVal(cty.DynamicPseudoType))
}

func comment(text string) hclwrite.Tokens {
	text = strings.ReplaceAll(text, "\n", " ")
	return hclwrite.Tokens{{Type: hclsyntaxComment, Bytes: []byte("# " + text + "\n")}}
}
