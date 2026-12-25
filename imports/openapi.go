// Package imports scaffolds rest files from other formats
package imports

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2/hclwrite"
)

// Side picks what an import generates
type Side string

const (
	Client Side = "client"
	Server Side = "server"
	Both   Side = "both"
)

// Options for FromOpenAPI
type Options struct {
	Side Side
	// Addr is the generated server's address, and the client's default base
	// url when both sides are generated
	Addr string
}

var methodOrder = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

// FromOpenAPI scaffolds a rest file from an OpenAPI 3.x spec (json). The
// client side gets a request per operation with example values, the server
// side gets a handler per operation whose expect block validates requests
// and whose response returns the spec's example.
func FromOpenAPI(spec []byte, opts Options) ([]byte, error) {
	if opts.Side == "" {
		opts.Side = Both
	}
	if opts.Side != Client && opts.Side != Server && opts.Side != Both {
		return nil, fmt.Errorf("import side must be client, server or both, got %q", opts.Side)
	}
	if opts.Addr == "" {
		opts.Addr = "localhost:8080"
	}

	trimmed := bytes.TrimSpace(spec)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("only json specs are supported, convert yaml first (yq -o json spec.yaml > spec.json)")
	}
	dec := json.NewDecoder(bytes.NewReader(spec))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("parsing spec: %w", err)
	}
	if v, _ := doc["openapi"].(string); !strings.HasPrefix(v, "3.") {
		return nil, fmt.Errorf("only openapi 3.x specs are supported (swagger 2.0 isn't), got %q", v)
	}

	g := &gen{
		doc: doc, opts: opts, labels: map[string]int{}, routes: http.NewServeMux(),
		schemaDefs: map[string]*schemaDef{}, schemaState: map[string]int{}, schemaNames: map[string]*schemaDef{},
	}
	ops := g.operations()
	for i := range ops {
		g.route(&ops[i])
	}
	return g.write(ops), nil
}

type gen struct {
	doc    map[string]any
	opts   Options
	labels map[string]int
	// routes detects handler patterns go's ServeMux would reject or that
	// conflict with an earlier one
	routes *http.ServeMux

	// components.schemas written once into a schemas block, keyed by
	// "<ref>|req" / "<ref>|res"
	schemaDefs  map[string]*schemaDef
	schemaState map[string]int
	schemaNames map[string]*schemaDef
}

// schemaDef is one entry in the generated schemas block
type schemaDef struct {
	name   string
	tokens hclwrite.Tokens
	// additional is set when the schema allows properties it doesn't list
	additional bool
}

const schemaPrefix = "#/components/schemas/"

type param struct {
	name, in string
	required bool
	schema   any
	example  any
	hasEx    bool
}

type operation struct {
	label, method, path string
	params              []param
	body                any // request body schema ($refs kept), json only
	hasBody             bool
	bodyExample         any
	hasBodyEx           bool
	bodyNote            string // why a request body was left out
	status              int
	resContentType      string
	resExample          any
	hasResEx            bool
	resSchema           any // json response schema ($refs kept)
	bearer              bool
	apiKeys             []string // header names
	// pattern is the go ServeMux pattern, skip why it couldn't be served
	pattern string
	names   map[string]string
	skip    string
	// fixedQuery comes from a query string written into the spec's path key
	fixedQuery url.Values
}

func (g *gen) operations() []operation {
	paths, _ := g.doc["paths"].(map[string]any)
	pathKeys := sortedKeys(paths)
	var ops []operation
	for _, path := range pathKeys {
		item, _ := g.resolve(paths[path]).(map[string]any)
		pathParams, _ := item["parameters"].([]any)
		for _, method := range methodOrder {
			raw, ok := item[method].(map[string]any)
			if !ok {
				continue
			}
			ops = append(ops, g.operation(method, path, raw, pathParams))
		}
	}
	return ops
}

func (g *gen) operation(method, path string, op map[string]any, pathParams []any) operation {
	o := operation{method: strings.ToUpper(method), path: path}
	// some specs (openai) key operations by "/x?beta=true"
	if base, query, ok := strings.Cut(path, "?"); ok {
		o.path = base
		o.fixedQuery, _ = url.ParseQuery(query)
	}

	label, _ := op["operationId"].(string)
	if label == "" {
		label = method + " " + path
	}
	if n := g.labels[label]; n > 0 {
		g.labels[label] = n + 1
		label = fmt.Sprintf("%s %d", label, n+1)
	} else {
		g.labels[label] = 1
	}
	o.label = label

	// operation parameters override path item ones with the same name+in
	seen := map[string]bool{}
	opParams, _ := op["parameters"].([]any)
	for _, raw := range append(append([]any{}, opParams...), pathParams...) {
		p, _ := g.resolve(raw).(map[string]any)
		name, _ := p["name"].(string)
		in, _ := p["in"].(string)
		if name == "" || seen[in+":"+name] || (in != "path" && in != "query" && in != "header") {
			continue
		}
		seen[in+":"+name] = true
		required, _ := p["required"].(bool)
		ex, hasEx := firstExample(p)
		o.params = append(o.params, param{
			name: name, in: in, required: required || in == "path",
			schema: p["schema"], example: ex, hasEx: hasEx,
		})
	}
	sort.SliceStable(o.params, func(i, j int) bool {
		return o.params[i].in < o.params[j].in
	})

	if rb, ok := g.resolve(op["requestBody"]).(map[string]any); ok {
		content, _ := rb["content"].(map[string]any)
		if _, media := jsonMedia(content); media != nil {
			o.body, o.hasBody = media["schema"], true
			o.bodyExample, o.hasBodyEx = firstExample(media)
		} else if len(content) > 0 {
			o.bodyNote = "request body is " + strings.Join(sortedKeys(content), ", ") + ", only json bodies are scaffolded"
		}
	}

	o.status = http.StatusOK
	responses, _ := op["responses"].(map[string]any)
	code := ""
	for _, k := range sortedKeys(responses) {
		if strings.HasPrefix(k, "2") {
			code = k
			break
		}
	}
	if code == "" {
		if _, ok := responses["default"]; ok {
			code = "default"
		}
	}
	if n, err := strconv.Atoi(strings.ReplaceAll(strings.ToUpper(code), "X", "0")); err == nil && n >= 200 {
		o.status = n
	}
	if res, ok := g.resolve(responses[code]).(map[string]any); ok {
		content, _ := res["content"].(map[string]any)
		if mt, media := jsonMedia(content); media != nil {
			o.resContentType = mt
			o.resSchema = media["schema"]
			if ex, ok := firstExample(media); ok {
				o.resExample, o.hasResEx = ex, true
			} else if schema := g.resolve(media["schema"]); schema != nil {
				o.resExample, o.hasResEx = g.stub(schema, false, 0, nil), true
			}
		} else if len(content) > 0 {
			mt := sortedKeys(content)[0]
			o.resContentType = mt
			media, _ := content[mt].(map[string]any)
			if ex, ok := firstExample(media); ok {
				if s, ok := ex.(string); ok {
					o.resExample, o.hasResEx = s, true
				}
			}
		}
	}

	g.security(op, &o)
	return o
}

// security picks up bearer auth and api keys sent in headers, the schemes a
// rest file can express
func (g *gen) security(op map[string]any, o *operation) {
	reqs, ok := op["security"].([]any)
	if !ok {
		reqs, _ = g.doc["security"].([]any)
	}
	comps, _ := g.doc["components"].(map[string]any)
	schemes, _ := comps["securitySchemes"].(map[string]any)
	// any one requirement satisfies, the first one is what the client sends
	for _, r := range reqs {
		req, _ := r.(map[string]any)
		for _, name := range sortedKeys(req) {
			s, _ := g.resolve(schemes[name]).(map[string]any)
			switch {
			case s["type"] == "http" && strings.EqualFold(fmt.Sprint(s["scheme"]), "bearer"),
				s["type"] == "oauth2", s["type"] == "openIdConnect":
				o.bearer = true
			case s["type"] == "apiKey" && s["in"] == "header":
				if n, ok := s["name"].(string); ok {
					o.apiKeys = append(o.apiKeys, n)
				}
			}
		}
		if o.bearer || len(o.apiKeys) > 0 {
			return
		}
	}
}

// resolve follows local $refs ("#/components/...")
func (g *gen) resolve(v any) any {
	for range 32 {
		m, ok := v.(map[string]any)
		if !ok {
			return v
		}
		ref, ok := m["$ref"].(string)
		if !ok {
			return v
		}
		v = g.pointer(ref)
	}
	return nil
}

func (g *gen) pointer(ref string) any {
	if !strings.HasPrefix(ref, "#/") {
		return nil // external refs aren't followed
	}
	var cur any = g.doc
	for _, part := range strings.Split(ref[2:], "/") {
		part = strings.NewReplacer("~1", "/", "~0", "~").Replace(part)
		if u, err := url.PathUnescape(part); err == nil {
			part = u
		}
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[part]
	}
	return cur
}

func jsonMedia(content map[string]any) (string, map[string]any) {
	for _, mt := range sortedKeys(content) {
		base, _, _ := strings.Cut(mt, ";")
		if base == "application/json" || strings.HasSuffix(base, "+json") {
			m, _ := content[mt].(map[string]any)
			if m == nil {
				m = map[string]any{}
			}
			return mt, m
		}
	}
	return "", nil
}

/*** misc ***/

func reservedHeader(name string) bool {
	switch strings.ToLower(name) {
	case "accept", "content-type", "authorization":
		return true
	}
	return false
}

func anyOp(ops []operation, f func(operation) bool) bool {
	for _, o := range ops {
		if f(o) {
			return true
		}
	}
	return false
}

func stringSet(v any) map[string]bool {
	out := map[string]bool{}
	list, _ := v.([]any)
	for _, s := range list {
		if str, ok := s.(string); ok {
			out[str] = true
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
