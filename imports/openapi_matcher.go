package imports

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/hashicorp/hcl/v2/hclwrite"
)

// Turning schemas into expect matchers (see openapi.go)

// maxDepth bounds how far one schema's inline nesting is expanded into a
// matcher (named schemas start over), deeper values become is.any
const maxDepth = 8

/*** schema -> matcher ***/

// matcherCtx collects what one expect block needs while walking schemas
type matcherCtx struct {
	// additional is set when any object allows unlisted properties, expect
	// only has one switch for the whole body
	additional bool
	// response schemas skip writeOnly properties, request ones readOnly
	response bool
}

func (c *matcherCtx) mode() string {
	if c.response {
		return "res"
	}
	return "req"
}

// matcher writes a schema as an expect matcher expression. Refs to
// components.schemas become schemas.<name>, defined once in the schemas block.
func (g *gen) matcher(schema any, ctx *matcherCtx, depth int, refs []string) hclwrite.Tokens {
	if depth > maxDepth {
		return is("any")
	}
	if m, ok := schema.(map[string]any); ok {
		if ref, ok := m["$ref"].(string); ok && strings.HasPrefix(ref, schemaPrefix) {
			return g.schemaRef(ref, ctx)
		}
		if ref, ok := m["$ref"].(string); ok {
			for _, r := range refs {
				if r == ref {
					return is("any") // recursive schema
				}
			}
			refs = append(refs, ref)
		}
	}
	s, ok := g.resolve(schema).(map[string]any)
	if !ok || len(s) == 0 {
		return is("any")
	}
	if c, ok := s["const"]; ok {
		return literal(c)
	}
	if enum, ok := s["enum"].([]any); ok && len(enum) > 0 {
		return enumMatcher(enum)
	}
	if all, ok := s["allOf"].([]any); ok {
		if merged, ok := g.mergeAllOf(all); ok {
			return g.matcher(merged, ctx, depth+1, refs)
		}
		return is("any")
	}
	for _, k := range []string{"oneOf", "anyOf"} {
		if alts, ok := s[k].([]any); ok {
			if len(alts) == 1 {
				return g.matcher(alts[0], ctx, depth+1, refs)
			}
			return is("any") // matchers have no unions
		}
	}

	typ, nullable := schemaType(s)
	if nullable {
		return is("any") // matchers can't say "x or null"
	}
	switch typ {
	case "string":
		switch s["format"] {
		case "uuid":
			return is("uuid")
		case "email":
			return is("email")
		case "uri", "url":
			return is("url")
		}
		if p, ok := s["pattern"].(string); ok && validRE2(p) {
			return isCall("regex:" + p)
		}
		return is("string")
	case "integer":
		return is("int")
	case "number":
		return is("number")
	case "boolean":
		return is("bool")
	case "null":
		return is("null")
	case "array":
		if items, ok := s["items"]; ok {
			inner := g.matcher(items, ctx, depth+1, refs)
			if string(inner.Bytes()) != "is.any" {
				return fn("is::array_of", inner)
			}
		}
		return is("array")
	case "object", "":
		props, _ := s["properties"].(map[string]any)
		if typ == "" && props == nil {
			return is("any")
		}
		if ap, ok := s["additionalProperties"].(bool); !ok || ap {
			ctx.additional = true
		}
		required := stringSet(s["required"])
		var attrs []hclwrite.ObjectAttrTokens
		for _, k := range sortedKeys(props) {
			p, _ := g.resolve(props[k]).(map[string]any)
			ro, _ := p["readOnly"].(bool)
			wo, _ := p["writeOnly"].(bool)
			if (ro && !ctx.response) || (wo && ctx.response) {
				continue
			}
			m := g.matcher(props[k], ctx, depth+1, refs)
			if !required[k] {
				m = fn("is::optional", m)
			}
			attrs = append(attrs, hclwrite.ObjectAttrTokens{Name: key(k), Value: m})
		}
		if len(attrs) == 0 {
			return is("object")
		}
		return hclwrite.TokensForObject(attrs)
	}
	return is("any")
}

// schemaRef points at a components.schemas entry, defining it first. A ref
// back into a schema that's still being defined would be a cycle, which the
// parser rejects, so the loop is cut with is.any.
func (g *gen) schemaRef(ref string, ctx *matcherCtx) hclwrite.Tokens {
	key := ref + "|" + ctx.mode()
	switch g.schemaState[key] {
	case visiting:
		return is("any")
	case 0:
		g.defineSchema(ref, ctx.response)
	}
	def := g.schemaDefs[key]
	if def.additional {
		ctx.additional = true
	}
	return traversal("schemas", def.name)
}

const (
	visiting = 1
	done     = 2
)

func (g *gen) defineSchema(ref string, response bool) {
	mode := map[bool]string{true: "res", false: "req"}[response]
	key := ref + "|" + mode
	g.schemaState[key] = visiting
	sub := &matcherCtx{response: response}
	toks := g.matcher(g.pointer(ref), sub, 0, nil)
	g.schemaState[key] = done
	def := &schemaDef{tokens: toks, additional: sub.additional}

	base := schemaName(ref)
	if !response {
		// most schemas read the same both ways, share the name when they do
		resKey := ref + "|res"
		if g.schemaState[resKey] == 0 {
			g.defineSchema(ref, true)
		}
		if res := g.schemaDefs[resKey]; res != nil && bytes.Equal(res.tokens.Bytes(), toks.Bytes()) {
			g.schemaDefs[key] = res
			return
		}
		base += "_input"
	}
	def.name = base
	for n := 2; g.schemaNames[def.name] != nil; n++ {
		def.name = fmt.Sprintf("%s_%d", base, n)
	}
	g.schemaDefs[key] = def
	g.schemaNames[def.name] = def
}

// schemaName: "#/components/schemas/PublicCreateEndpointBody" ->
// "public_create_endpoint_body"
func schemaName(ref string) string {
	name := strings.NewReplacer("~1", "/", "~0", "~").Replace(strings.TrimPrefix(ref, schemaPrefix))
	var b strings.Builder
	runes := []rune(name)
	for i, r := range runes {
		switch {
		case unicode.IsUpper(r):
			// a new word starts at an upper case letter after a lower case one
			// or a digit, and at the last capital of an acronym (HTTPError)
			if i > 0 && (unicode.IsLower(runes[i-1]) || unicode.IsDigit(runes[i-1]) ||
				(i+1 < len(runes) && unicode.IsLower(runes[i+1]) && unicode.IsUpper(runes[i-1]))) {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
		case r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(regexp.MustCompile(`_+`).ReplaceAllString(b.String(), "_"), "_")
	if out == "" || unicode.IsDigit(rune(out[0])) {
		out = "s_" + out
	}
	return out
}

// bare reports whether a matcher is a single is.* rule, following schemas.x
// references. The server checks a bare top level body matcher against the
// raw body text instead of the decoded json, so those are left out.
func (g *gen) bare(toks hclwrite.Tokens) bool {
	b := string(toks.Bytes())
	if strings.HasPrefix(b, "is.") {
		return true
	}
	if name, ok := strings.CutPrefix(b, "schemas."); ok {
		if def := g.schemaNames[name]; def != nil {
			return g.bare(def.tokens)
		}
	}
	return false
}

// mergeAllOf flattens allOf object schemas into one, the common way specs
// compose (base + extension)
func (g *gen) mergeAllOf(parts []any) (map[string]any, bool) {
	if len(parts) == 1 {
		m, ok := g.resolve(parts[0]).(map[string]any)
		return m, ok
	}
	props := map[string]any{}
	var required []any
	additional := false
	for _, part := range parts {
		p, ok := g.resolve(part).(map[string]any)
		if !ok {
			return nil, false
		}
		if inner, ok := p["allOf"].([]any); ok {
			if p, ok = g.mergeAllOf(inner); !ok {
				return nil, false
			}
		}
		if t, _ := schemaType(p); t != "object" && t != "" {
			return nil, false
		}
		pp, _ := p["properties"].(map[string]any)
		for k, v := range pp {
			props[k] = v
		}
		r, _ := p["required"].([]any)
		required = append(required, r...)
		if ap, ok := p["additionalProperties"].(bool); !ok || ap {
			additional = true
		}
	}
	return map[string]any{
		"type": "object", "properties": props, "required": required,
		"additionalProperties": additional,
	}, true
}

// schemaType returns the schema's type and whether null is also allowed
// (3.1 type arrays, 3.0 nullable)
func schemaType(s map[string]any) (string, bool) {
	nullable, _ := s["nullable"].(bool)
	switch t := s["type"].(type) {
	case string:
		return t, nullable
	case []any:
		var types []string
		for _, v := range t {
			if v == "null" {
				nullable = true
			} else if str, ok := v.(string); ok {
				types = append(types, str)
			}
		}
		if len(types) == 1 {
			return types[0], nullable
		}
		if len(types) == 0 && nullable {
			return "null", false
		}
		return "", true // a real union, treat like any
	}
	if _, ok := s["properties"]; ok {
		return "object", nullable
	}
	if _, ok := s["items"]; ok {
		return "array", nullable
	}
	return "", nullable
}

func enumMatcher(enum []any) hclwrite.Tokens {
	if len(enum) == 1 {
		return literal(enum[0])
	}
	alts := make([]string, 0, len(enum))
	for _, v := range enum {
		s, ok := v.(string)
		if !ok {
			return is("any") // only string enums can be a regex
		}
		alts = append(alts, regexp.QuoteMeta(s))
	}
	return isCall("regex:^(" + strings.Join(alts, "|") + ")$")
}

// validRE2 drops patterns go can't compile (lookarounds, backrefs), the
// matcher would fail at parse time otherwise
func validRE2(p string) bool {
	_, err := regexp.Compile(p)
	return err == nil
}
