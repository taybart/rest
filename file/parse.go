// Package file provides a parser for the hcl configuration file format.
package file

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"os"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/taybart/rest/pack"
	"github.com/taybart/rest/request"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

type Root struct {
	filename string

	// Imports are paths or { alias = path }, see parseImports
	Imports hcl.Expression `hcl:"imports,optional"`

	// TODO: allow for read() in this context
	CLI *CLI `hcl:"cli,block"`

	Locals []*struct {
		Body hcl.Body `hcl:",remain"`
	} `hcl:"locals,block"`

	// Schemas are named matchers for expect blocks, schemas.<name>
	Schemas []*struct {
		Body hcl.Body `hcl:",remain"`
	} `hcl:"schemas,block"`

	Config *struct {
		Body hcl.Body `hcl:",remain"`
	} `hcl:"config,block"`

	Requests []*HCLRequest `hcl:"request,block"`

	// Tests aren't merged from imports (see Root.Add)
	Tests []*HCLTest `hcl:"test,block"`

	Server *struct {
		Body hcl.Body `hcl:",remain"`
	} `hcl:"server,block"`

	Socket *struct {
		Body hcl.Body `hcl:",remain"`
	} `hcl:"socket,block"`
}

// Add merges an imported file, namespace prefixes its request labels
// (namespace::label) unless it's empty
func (r *Root) Add(root *Root, config request.Config, namespace string) {
	r.Locals = append(r.Locals, root.Locals...)
	r.Schemas = append(r.Schemas, root.Schemas...)
	for _, req := range root.Requests {
		if config.SkipImported {
			req.shouldSkip = true
		}
		if namespace != "" {
			req.Label = fmt.Sprintf("%s::%s", namespace, req.Label)
		}
		r.Requests = append(r.Requests, req)
	}
}

type Parser struct {
	Ctx     *hcl.EvalContext
	Files   map[string]*hcl.File
	Root    *Root
	Locals  map[string]cty.Value
	Schemas map[string]cty.Value
	// ImportLocals are each import's own locals, imports.<namespace>.<name>,
	// only the ones referenced are evaluated
	ImportLocals map[string]map[string]cty.Value
	// importNames is the namespace of each imported file, for imports.*
	importNames map[string]string
	// localExprs are the definitions of locals.x and imports.<ns>.x, so a
	// script made of them gets its lang from where they're defined
	localExprs map[string]hcl.Expression
	// fileRank orders definitions of the same local across files, the higher
	// rank wins: the main file, then later imports over earlier ones
	fileRank map[string]int
	// Exports are the values of `ctx` in hcl, RawExports the same as go values
	Exports    map[string]cty.Value
	RawExports map[string]any
	Config     request.Config
	// DiagOut receives hcl diagnostics, defaults to stdout
	DiagOut io.Writer
	// the files read (see Sources), shared with copies (WithExports)
	sources *sources
}

func NewParser(filename string) (*Parser, error) {
	return newParser(filename, nil, os.Stdout)
}

// NewParserFromSource parses src directly instead of reading filename from disk,
// hcl diagnostics are written to diagOut
func NewParserFromSource(filename string, src []byte, diagOut io.Writer) (*Parser, error) {
	return newParser(filename, src, diagOut)
}

func newParser(filename string, src []byte, diagOut io.Writer) (*Parser, error) {
	p := &Parser{
		DiagOut: diagOut,
		Root: &Root{
			filename: filename,
		},
		Config:      request.DefaultConfig(),
		sources:     &sources{},
		Files:       map[string]*hcl.File{},
		Locals:      map[string]cty.Value{},
		Schemas:     map[string]cty.Value{},
		importNames: map[string]string{},
		fileRank:    map[string]int{},
		Exports:     map[string]cty.Value{},
		RawExports:  map[string]any{},
	}

	if src != nil {
		if err := p.parse(filename, src, p.Root); err != nil {
			return p, err
		}
	} else if err := p.read(filename, p.Root); err != nil {
		return p, err
	}

	if p.Root.Config != nil {
		if err := p.decode(p.Root.Config.Body, &p.Config); err != nil {
			return p, errors.New("error decoding config block")
		}
		if _, err := request.ParseTimeout(p.Config.Timeout); err != nil {
			return p, fmt.Errorf("config: %w", err)
		}
	}

	imports, err := parseImports(filename, p.Root.Imports)
	if err != nil {
		return p, err
	}
	// namespace -> the import that took it, two imports can't share one
	namespaces := map[string]string{}
	p.setImportNames(imports)
	for n, spec := range imports {
		fp := spec.path
		importedRest := &Root{filename: fp}
		// later imports override earlier ones, the file itself overrides all
		p.fileRank[fp] = n + 1
		p.fileRank[filename] = n + 2
		if err := p.read(fp, importedRest); err != nil {
			return p, err
		}
		// get settings from imported file
		config := p.Config
		if importedRest.Config != nil {
			if err := p.decode(importedRest.Config.Body, &config); err != nil {
				return p, errors.New("error decoding config block")
			}
		}
		namespace := ""
		if config.NamespaceImports || spec.aliased {
			namespace = spec.namespace
			if prev, ok := namespaces[namespace]; ok {
				return p, fmt.Errorf(`imports %s and %s are both namespaced %q, alias one: { name = "path" }`,
					prev, spec.raw, namespace)
			}
			namespaces[namespace] = spec.raw
		}
		p.Root.Add(importedRest, config, namespace)
	}
	if err := p.decodeLocals(); err != nil {
		return p, err
	}

	return p, nil
}

// ParseHCL parses a rest file's source without evaluating anything
func ParseHCL(filename string, src []byte) (*hcl.File, hcl.Diagnostics) {
	return hclsyntax.ParseConfig(stripShebang(src), filename, hcl.Pos{Line: 1, Column: 1})
}

func stripShebang(src []byte) []byte {
	if len(src) >= 2 && src[0] == '#' && src[1] == '!' {
		if idx := bytes.IndexByte(src, '\n'); idx != -1 {
			return src[idx+1:]
		}
		return []byte{}
	}
	return src
}

func (p *Parser) read(filename string, root *Root) error {
	var src []byte
	var err error
	if filename == "-" {
		src, err = io.ReadAll(os.Stdin)
		if err != nil {
			return fmt.Errorf("failed to read stdin: %w", err)
		}
	} else {
		src, err = pack.ReadFile(filename)
		if err != nil {
			if os.IsNotExist(err) {
				return fmt.Errorf("file %s does not exist", filename)
			}
			return fmt.Errorf("failed to read %s: %w", filename, err)
		}
	}
	return p.parse(filename, src, root)
}

func (p *Parser) parse(filename string, src []byte, root *Root) error {
	src = stripShebang(src)
	var diags hcl.Diagnostics
	p.Files[filename], diags = hclsyntax.ParseConfig(
		src, filename,
		hcl.Pos{Line: 1, Column: 1},
	)
	if diags.HasErrors() {
		p.writeDiags(diags)
		return errors.New("failed to read rest file")
	}
	if body, ok := p.Files[filename].Body.(*hclsyntax.Body); ok {
		lazyConditionals(body)
	}

	if diags := gohcl.DecodeBody(p.Files[filename].Body, nil, root); diags.HasErrors() {
		p.writeDiags(diags)
		return errors.New("failed to decode rest file")
	}
	p.warn(deprecations(p.Files[filename].Body))
	return nil
}

func (p *Parser) Socket() (request.Socket, error) {
	var sock request.Socket
	if p.Root.Socket == nil {
		return sock, errors.New("socket block not found")
	}
	if err := p.decode(p.Root.Socket.Body, &sock); err != nil {
		return sock, errors.New("error decoding socket block")
	}
	if err := sock.ParseExtras(p.Ctx); err != nil {
		return sock, err
	}
	return sock, nil
}

func (p *Parser) updateLocalsContext() {
	p.Ctx.Variables["locals"] = cty.ObjectVal(p.Locals)
	p.Ctx.Variables["schemas"] = cty.ObjectVal(p.Schemas)
	p.Ctx.Variables["imports"] = p.importsValue()
}

func valueToCty(v any) cty.Value {
	switch v := v.(type) {
	case string:
		return cty.StringVal(v)
	case float64:
		return cty.NumberVal(big.NewFloat(v))
	case int:
		return cty.NumberVal(big.NewFloat(float64(v)))
	case bool:
		return cty.BoolVal(v)
	case []any:
		if len(v) == 0 {
			return cty.EmptyTupleVal
		}
		ctyList := make([]cty.Value, len(v))
		for i, item := range v {
			ctyList[i] = valueToCty(item)
		}
		return cty.TupleVal(ctyList)
	case map[string]any:
		return cty.ObjectVal(exportsToCty(v))
	default:
		return cty.NullVal(cty.DynamicPseudoType)
	}
}
func exportsToCty(exports map[string]any) map[string]cty.Value {
	ret := map[string]cty.Value{}
	for k, v := range exports {
		ret[k] = valueToCty(v)
	}
	return ret
}
func (p *Parser) AddExportsCtx(exports map[string]any) {
	for k, v := range exports {
		p.RawExports[k] = v
		p.Exports[k] = valueToCty(v)
	}
	p.Ctx.Variables["ctx"] = cty.ObjectVal(p.Exports)
	p.Ctx.Variables["exports"] = p.Ctx.Variables["ctx"]
	p.Ctx.Functions["ctx::try"] = makeTryCtxFunc(p.Exports)
	p.Ctx.Functions["exports::try"] = p.Ctx.Functions["ctx::try"]
	p.Ctx.Functions["try_exports"] = p.Ctx.Functions["ctx::try"]
}

// WithExports returns a copy of the parser whose ctx has the parser's
// values and `exports` (which win). The copy has its own ctx, so
// requests decoded with it (ex. by concurrent server handlers) don't affect
// the parser or each other.
func (p *Parser) WithExports(exports map[string]any) *Parser {
	c := *p
	c.RawExports = make(map[string]any, len(p.RawExports)+len(exports))
	c.Exports = make(map[string]cty.Value, len(p.Exports)+len(exports))
	maps.Copy(c.RawExports, p.RawExports)
	maps.Copy(c.Exports, p.Exports)
	ctx := &hcl.EvalContext{
		Variables: maps.Clone(p.Ctx.Variables),
		Functions: maps.Clone(p.Ctx.Functions),
	}
	c.Ctx = ctx
	c.AddExportsCtx(exports)
	return &c
}

func (p *Parser) makeContext() {
	p.Ctx = &hcl.EvalContext{
		Variables: map[string]cty.Value{
			"locals":  cty.ObjectVal(p.Locals),
			"schemas": cty.ObjectVal(p.Schemas),
			"imports": p.importsValue(),
			"ctx":     cty.ObjectVal(p.Exports),
			"exports": cty.ObjectVal(p.Exports), // the old name of ctx
			"lib":     makeLibObject(),
			"is":      makeIsObject(),
		},
		Functions: map[string]function.Function{
			"b64::dec":         makeBase64DecodeFunc(),
			"b64::enc":         makeBase64EncodeFunc(),
			"b64_dec":          makeBase64DecodeFunc(), // deprecated: b64::dec
			"b64_enc":          makeBase64EncodeFunc(), // deprecated: b64::enc
			"btmpl":            makeTemplateFunc(),
			"env":              makeEnvFunc(),
			"form":             makeFormFunc(),
			"is":               makeIsFunc(),
			"is::array_of":     makeIsWrapFunc("array_of", request.ArrayOfToken),
			"is::optional":     makeIsWrapFunc("optional", request.OptionalToken),
			"json::dec":        makeJSONDecodeFunc(),
			"json::enc":        makeJSONEncodeFunc(),
			"json_dec":         makeJSONDecodeFunc(), // deprecated: json::dec
			"json_enc":         makeJSONEncodeFunc(), // deprecated: json::enc
			"jwt::dec":         makeJWTDecodeFunc(),
			"jwt::sign":        makeJWTSignFunc(),
			"jwt_dec":          makeJWTDecodeFunc(), // deprecated: jwt::dec
			"jwt_enc":          makeJWTSignFunc(),   // deprecated: jwt::sign
			"jwt_sign":         makeJWTSignFunc(),   // deprecated: jwt::sign
			"lua::enc":         makeLuaEncodeFunc(),
			"lib::copy_res":    makeLuaHookFunc("tools.copy_res"),
			"lib::export_res":  makeLuaHookFunc("tools.export_res"),
			"lib::inspect_jwt": makeLuaHookFunc("tools.inspect_jwt"),
			"lib::inspect_req": makeLuaHookFunc("tools.inspect_req"),
			"lib::inspect_res": makeLuaHookFunc("tools.inspect_res"),
			"nanoid":           makeNanoIDFunc(),
			"op::read":         makeOpReadFunc(),
			"raw":              makeRawFunc(),
			"read":             makeFileReadFunc(p.sources.add),
			"tmpl":             makeGoTemplateFunc(),
			"ctx::try":         makeTryCtxFunc(p.Exports),
			"exports::try":     makeTryCtxFunc(p.Exports), // deprecated: ctx::try
			"try_exports":      makeTryCtxFunc(p.Exports), // deprecated: ctx::try
			"trim":             makeTrimFunc(),
			"ulid":             makeULIDFunc(),
			"uuid":             makeUUIDFunc(),
		},
	}
}

func (p Parser) writeDiags(diags hcl.Diagnostics) {
	out := p.DiagOut
	if out == nil {
		out = os.Stdout
	}
	wr := hcl.NewDiagnosticTextWriter(
		out,
		p.Files, // the parser's file cache, for source snippets
		80,      // wrapping width
		false,   // generate colored/highlighted output
	)
	wr.WriteDiagnostics(diags)
}

func (p *Parser) decode(body hcl.Body, to any) error {
	if diags := gohcl.DecodeBody(body, p.Ctx, to); diags.HasErrors() {
		p.writeDiags(diags)
		return errors.New("error decoding hcl body")
	}
	return nil
}

// marshalBody turns hcl expressions into a formatted json blob or go string
func (p *Parser) marshalBody(bodyHCL hcl.Expression) (string, error) {
	bodyVal, diags := bodyHCL.Value(p.Ctx)
	if diags.HasErrors() {
		p.writeDiags(diags)
		return "", errors.New("could not decode body")
	}

	// Handle different value types
	switch bodyVal.Type() {
	case cty.String:
		body := bodyVal.AsString()
		if json.Valid([]byte(body)) {
			return body, nil
		}
		// Not valid JSON, treat as plain string and marshal it
		return body, nil

	case cty.DynamicPseudoType:
		if bodyVal.IsNull() {
			return "", nil
		}

	default:
		// For objects, lists, maps, etc.
		// Check if it's already been converted to a JSON string somehow
		if bodyVal.Type().IsPrimitiveType() && bodyVal.Type().FriendlyName() == "string" {
			strVal := bodyVal.AsString()
			if json.Valid([]byte(strVal)) {
				return strVal, nil
			}
		}
	}

	simple := ctyjson.SimpleJSONValue{Value: bodyVal}
	jsonBytes, err := simple.MarshalJSON()
	if err != nil {
		return "", err
	}

	if string(jsonBytes) != "null" {
		return string(jsonBytes), nil
	}

	return "", nil
}
