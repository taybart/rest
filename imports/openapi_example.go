package imports

import (
	"encoding/json"
	"fmt"
	"regexp"
	"regexp/syntax"
	"strings"
)

// Example values: the spec's, or made from its schemas (see openapi.go)

// maxStubDepth bounds example values, which nest through every schema.
// Recursion is caught by tracking refs, this only stops absurd inline nesting.
const maxStubDepth = 64

// firstExample reads `example`, or the first of `examples` (a map of
// example objects on parameters/media, a list on schemas)
func firstExample(m map[string]any) (any, bool) {
	if m == nil {
		return nil, false
	}
	if ex, ok := m["example"]; ok {
		return ex, true
	}
	switch exs := m["examples"].(type) {
	case map[string]any:
		for _, k := range sortedKeys(exs) {
			if e, ok := exs[k].(map[string]any); ok {
				if v, ok := e["value"]; ok {
					return v, true
				}
			}
		}
	case []any:
		if len(exs) > 0 {
			return exs[0], true
		}
	}
	return nil, false
}

/*** example values ***/

// stub builds an example value from a schema. requests only fill required
// properties (and never readOnly ones), responses fill every property.
func (g *gen) stub(schema any, request bool, depth int, refs []string) any {
	if depth > maxStubDepth {
		return nil
	}
	if m, ok := schema.(map[string]any); ok {
		if ref, ok := m["$ref"].(string); ok {
			for _, r := range refs {
				if r == ref {
					return nil
				}
			}
			refs = append(refs, ref)
		}
	}
	s, ok := g.resolve(schema).(map[string]any)
	if !ok {
		return nil
	}
	if ex, ok := firstExample(s); ok {
		return ex
	}
	for _, k := range []string{"const", "default"} {
		if v, ok := s[k]; ok {
			return v
		}
	}
	if enum, ok := s["enum"].([]any); ok && len(enum) > 0 {
		return enum[0]
	}
	if all, ok := s["allOf"].([]any); ok {
		if merged, ok := g.mergeAllOf(all); ok {
			return g.stub(merged, request, depth+1, refs)
		}
	}
	for _, k := range []string{"oneOf", "anyOf"} {
		if alts, ok := s[k].([]any); ok && len(alts) > 0 {
			return g.stub(alts[0], request, depth+1, refs)
		}
	}

	typ, _ := schemaType(s)
	switch typ {
	case "string":
		switch s["format"] {
		case "uuid":
			return "00000000-0000-4000-8000-000000000000"
		case "email":
			return "user@example.com"
		case "uri", "url":
			return "https://example.com"
		case "date-time":
			return "1970-01-01T00:00:00Z"
		case "date":
			return "1970-01-01"
		}
		if p, ok := s["pattern"].(string); ok {
			if ex, ok := patternExample(p); ok {
				return ex
			}
		}
		return "string"
	case "integer", "number":
		if min, ok := s["minimum"].(json.Number); ok {
			return min
		}
		return json.Number("0")
	case "boolean":
		return false
	case "null":
		return nil
	case "array":
		if items, ok := s["items"]; ok {
			if v := g.stub(items, request, depth+1, refs); v != nil {
				return []any{v}
			}
		}
		return []any{}
	case "object", "":
		props, _ := s["properties"].(map[string]any)
		if typ == "" && props == nil {
			return nil
		}
		required := stringSet(s["required"])
		out := map[string]any{}
		for _, k := range sortedKeys(props) {
			p, _ := g.resolve(props[k]).(map[string]any)
			ro, _ := p["readOnly"].(bool)
			wo, _ := p["writeOnly"].(bool)
			if (ro && request) || (wo && !request) {
				continue
			}
			// optional fields only when the spec author gave them an example,
			// filling in every optional field everywhere is mostly noise
			if _, hasEx := firstExample(p); !required[k] && !hasEx {
				continue
			}
			if v := g.stub(props[k], request, depth+1, refs); v != nil || required[k] {
				out[k] = v
			}
		}
		return out
	}
	return nil
}

// patternExample builds a string the pattern matches: the first branch of
// every alternation, the fewest repeats (at least one for +), a letter or
// digit for character classes. It's checked against the pattern before use.
func patternExample(pattern string) (string, bool) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", false
	}
	parsed, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return "", false
	}
	var b strings.Builder
	if !writeExample(&b, parsed.Simplify()) {
		return "", false
	}
	if !re.MatchString(b.String()) {
		return "", false
	}
	return b.String(), true
}

func writeExample(b *strings.Builder, re *syntax.Regexp) bool {
	switch re.Op {
	case syntax.OpLiteral:
		b.WriteString(string(re.Rune))
	case syntax.OpCharClass:
		b.WriteRune(classRune(re.Rune))
	case syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		b.WriteRune('a')
	case syntax.OpCapture:
		return writeExample(b, re.Sub[0])
	case syntax.OpPlus:
		return writeExample(b, re.Sub[0])
	case syntax.OpRepeat:
		for range re.Min {
			if !writeExample(b, re.Sub[0]) {
				return false
			}
		}
	case syntax.OpConcat:
		for _, sub := range re.Sub {
			if !writeExample(b, sub) {
				return false
			}
		}
	case syntax.OpAlternate:
		return writeExample(b, re.Sub[0])
	case syntax.OpNoMatch:
		return false
	}
	// star, quest, anchors, word boundaries and empty matches add nothing
	return true
}

// classRune prefers a readable character from a class's ranges
func classRune(ranges []rune) rune {
	for _, want := range []rune{'a', 'A', '0', '_', '-'} {
		for i := 0; i+1 < len(ranges); i += 2 {
			if ranges[i] <= want && want <= ranges[i+1] {
				return want
			}
		}
	}
	if len(ranges) > 0 {
		return ranges[0]
	}
	return 'a'
}

func (g *gen) paramValue(p param) string {
	v := p.example
	if !p.hasEx {
		v = g.stub(p.schema, true, 0, nil)
	}
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case []any:
		// arrays are sent as the first value, rest's query/headers are maps
		if len(v) > 0 {
			return fmt.Sprint(v[0])
		}
		return ""
	}
	return fmt.Sprint(v)
}
