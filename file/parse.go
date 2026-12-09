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
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/dynblock"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	restlua "github.com/taybart/rest/lua"
	"github.com/taybart/rest/request"
	"github.com/taybart/rest/server"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

type HCLRequest struct {
	shouldSkip bool
	Label      string   `hcl:"label,label"`
	Body       hcl.Body `hcl:",remain"`
	BlockIndex int
}

type CLIFlag struct {
	Desc     string `hcl:"desc"`
	Short    string `hcl:"short"`
	Default  string `hcl:"default"`
	Bool     bool   `hcl:"bool"`
	Required bool   `hcl:"required"`
}

type CLI struct {
	// Usage is printed by -h/--help (with the flags) and fail.usage()
	Usage     *string `hcl:"usage,optional"`
	Fn        *string `hcl:"fn,optional"`
	Loop      *string `hcl:"loop,optional"`
	FnLang    string
	LoopLang  string
	Flags     map[string]CLIFlag
	FlagsBody hcl.Body `hcl:",remain"`
}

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
	// fileRank orders definitions of the same local across files, the higher
	// rank wins: the main file, then later imports over earlier ones
	fileRank   map[string]int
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
		Config:     request.DefaultConfig(),
		sources:    &sources{},
		Files:      map[string]*hcl.File{},
		Locals:     map[string]cty.Value{},
		Schemas:    map[string]cty.Value{},
		fileRank:   map[string]int{},
		Exports:    map[string]cty.Value{},
		RawExports: map[string]any{},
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
	}

	imports, err := parseImports(filename, p.Root.Imports)
	if err != nil {
		return p, err
	}
	// namespace -> the import that took it, two imports can't share one
	namespaces := map[string]string{}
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
		src, err = os.ReadFile(filename)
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

func (p *Parser) CLI() (CLI, error) {
	if p.Root.CLI == nil {
		return CLI{}, errors.New("cli block not found")
	}

	cli := p.Root.CLI
	// the remain body still has every attribute, fn/loop are only hidden from Content
	if body, ok := cli.FlagsBody.(*hclsyntax.Body); ok {
		var fnExpr, loopExpr hcl.Expression
		if attr, ok := body.Attributes["fn"]; ok {
			fnExpr = attr.Expr
		}
		if attr, ok := body.Attributes["loop"]; ok {
			loopExpr = attr.Expr
		}
		cli.FnLang = p.scriptLang(fnExpr)
		cli.LoopLang = p.scriptLang(loopExpr)
	}
	if cli.FlagsBody != nil {
		cli.Flags = make(map[string]CLIFlag)
		attrs, diags := cli.FlagsBody.JustAttributes()
		if diags.HasErrors() {
			p.writeDiags(diags)
			return *cli, errors.New("error parsing cli flags")
		}
		flagsAttr, ok := attrs["flags"]
		if !ok {
			return *cli, nil // no flags defined
		}

		val, diags := flagsAttr.Expr.Value(p.Ctx)
		if diags.HasErrors() {
			p.writeDiags(diags)
			return *cli, errors.New("error evaluating flags")
		}

		if val.Type().IsObjectType() || val.Type().IsMapType() {
			for name, flagVal := range val.AsValueMap() {
				var flag CLIFlag
				if flagVal.Type().HasAttribute("desc") {
					flag.Desc = flagVal.GetAttr("desc").AsString()
				}
				if flagVal.Type().HasAttribute("short") {
					flag.Short = flagVal.GetAttr("short").AsString()
				}
				if flagVal.Type().HasAttribute("bool") {
					flag.Bool = flagVal.GetAttr("bool").True()
				}
				if flagVal.Type().HasAttribute("default") {
					flag.Default = flagVal.GetAttr("default").AsString()
				}
				if flagVal.Type().HasAttribute("required") {
					flag.Required = flagVal.GetAttr("required").True()
				}
				cli.Flags[name] = flag
			}
		}
	}
	return *cli, nil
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

func (p *Parser) Server() (server.Config, error) {
	var serv server.Config
	if p.Root.Server == nil {
		return serv, errors.New("server block not found")
	}
	// (dynamic blocks, like terraform's, make blocks from a collection, ex. a
	// handler per page: see "Dynamic blocks" in doc/SERVER.md)
	if err := p.decode(dynblock.Expand(p.Root.Server.Body, p.Ctx), &serv); err != nil {
		return serv, errors.New("error decoding server block")
	}
	if body, ok := p.Root.Server.Body.(*hclsyntax.Body); ok {
		if attr, ok := body.Attributes["setup"]; ok {
			serv.SetupLang = p.scriptLang(attr.Expr)
		}
		// blocks decode in order, so the nth block is the nth middleware/handler
		// (a dynamic block is as many blocks as its for_each makes, each w/ its
		// content's script)
		var mws, handlers int
		for _, block := range body.Blocks {
			typ, script, count := block.Type, block.Body, 1
			if block.Type == "dynamic" && len(block.Labels) == 1 {
				typ, script, count = block.Labels[0], dynamicContent(block), p.dynamicCount(block)
			}
			var expr hcl.Expression
			if script != nil {
				attr := script.Attributes["fn"]
				if attr == nil {
					attr = script.Attributes["page"]
				}
				if attr != nil {
					expr = attr.Expr
				}
			}
			for range count {
				switch {
				case typ == "middleware" && mws < len(serv.Middlewares):
					serv.Middlewares[mws].Lang = p.scriptLang(expr)
					mws++
				case typ == "handler" && handlers < len(serv.Handlers):
					serv.Handlers[handlers].Lang = p.scriptLang(expr)
					handlers++
				}
			}
		}
	}
	if serv.Response != nil {
		b, err := p.marshalBody(serv.Response.BodyHCL)
		if err != nil {
			return serv, err
		}
		serv.Response.Body = json.RawMessage(b)
	}
	var err error
	if serv.Proxy, err = p.parseProxy(serv.ProxyHCL, serv.Proxy); err != nil {
		return serv, fmt.Errorf("server proxy: %w", err)
	}
	if serv.KVHCL != nil {
		kv, err := p.marshalKV(serv.KVHCL)
		if err != nil {
			return serv, err
		}
		serv.KV = kv
	}
	mwNames := make(map[string]bool, len(serv.Middlewares))
	for _, mw := range serv.Middlewares {
		if mwNames[mw.Name] {
			return serv, fmt.Errorf("duplicate middleware %q", mw.Name)
		}
		mwNames[mw.Name] = true
	}
	if len(serv.Handlers) != 0 {
		seen := make(map[string]bool, len(serv.Handlers))
		for _, handler := range serv.Handlers {
			key := strings.ToUpper(handler.Method) + " " + handler.Path
			if seen[key] {
				return serv, fmt.Errorf("duplicate handler %s %s", handler.Method, handler.Path)
			}
			seen[key] = true
		}
		for k, handler := range serv.Handlers {
			if handler.Cache != "" {
				if err := parseHandlerCache(handler); err != nil {
					return serv, err
				}
			} else if len(handler.Vary) > 0 {
				return serv, fmt.Errorf("handler %s %s: vary needs cache", handler.Method, handler.Path)
			} else if handler.BrowserCache != "" {
				return serv, fmt.Errorf("handler %s %s: browser_cache needs cache", handler.Method, handler.Path)
			}
			if err := p.parseHandlerExport(handler); err != nil {
				return serv, err
			}
			if serv.Handlers[k].Proxy, err = p.parseProxy(handler.ProxyHCL, handler.Proxy); err != nil {
				return serv, fmt.Errorf("handler %s %s: proxy: %w", handler.Method, handler.Path, err)
			}
			for _, mwName := range handler.Middleware {
				if !mwNames[mwName] {
					return serv, fmt.Errorf("handler %s %s: middleware %q not found", handler.Method, handler.Path, mwName)
				}
			}
			if handler.Expect != nil {
				if err := validateHandlerExpect(handler); err != nil {
					return serv, err
				}
				b, err := p.marshalBody(handler.Expect.BodyHCL)
				if err != nil {
					return serv, err
				}
				serv.Handlers[k].Expect.Body = b
			}
			if handler.Response != nil {
				b, err := p.marshalBody(handler.Response.BodyHCL)
				if err != nil {
					return serv, err
				}
				serv.Handlers[k].Response.Body = json.RawMessage(b)
			}
		}
	}
	return serv, nil
}

// parseHandlerCache checks a handler's `cache`, which only works for GET
// handlers that run lua (fn or page), and not stateful ones, and its
// `browser_cache` (the Cache-Control sent with them).
func parseHandlerCache(h *server.Handler) error {
	ttl, err := time.ParseDuration(h.Cache)
	switch {
	case err != nil || ttl <= 0:
		return fmt.Errorf("handler %s %s: cache must be a duration (ex. \"1m\"), got %q", h.Method, h.Path, h.Cache)
	case !strings.EqualFold(h.Method, "GET"):
		return fmt.Errorf("handler %s %s: cache only works for GET handlers", h.Method, h.Path)
	case h.Fn == "" && h.Page == "":
		return fmt.Errorf("handler %s %s: cache needs fn or page", h.Method, h.Path)
	case h.Stateful:
		return fmt.Errorf("handler %s %s: cache doesn't work with stateful (each visitor has their own state)", h.Method, h.Path)
	}
	h.CacheTTL = ttl
	if h.BrowserCache != "" {
		bttl, err := time.ParseDuration(h.BrowserCache)
		if err != nil || bttl < 0 {
			return fmt.Errorf("handler %s %s: browser_cache must be a duration (ex. \"1m\", \"0s\" for no-cache), got %q", h.Method, h.Path, h.BrowserCache)
		}
		if bttl == 0 {
			h.CacheControl = "no-cache"
		} else {
			h.CacheControl = fmt.Sprintf("public, max-age=%d", int(bttl.Seconds()))
		}
	}
	return nil
}

// validateHandlerExpect catches expect blocks that can never pass, like a
// path matcher for a wildcard the route doesn't have.
func validateHandlerExpect(h *server.Handler) error {
	for name := range h.Expect.Path {
		if !strings.Contains(h.Path, "{"+name+"}") && !strings.Contains(h.Path, "{"+name+"...}") {
			return fmt.Errorf("handler %s %s: expect.path.%s: no {%s} wildcard in path", h.Method, h.Path, name, name)
		}
	}
	return nil
}

func (p *Parser) Request(hreq *HCLRequest) (request.Request, error) {
	req, err := p.request(hreq)
	if err != nil {
		return req, err
	}
	if p.Config.DefaultContentType && json.Valid([]byte(req.Body)) && !hasContentTypeHeader(req.Headers) {
		if req.Headers == nil {
			req.Headers = make(map[string]string)
		}
		req.Headers["Content-Type"] = "application/json"
	}
	return req, nil
}

func (p *Parser) request(hreq *HCLRequest) (request.Request, error) {
	if hreq == nil {
		return request.Request{}, fmt.Errorf("request not found")
	}

	req := request.Request{Label: hreq.Label, Block: &hreq.Body}
	if err := p.decode(hreq.Body, &req); err != nil {
		return req, fmt.Errorf("error decoding request hreq(%s)", hreq.Label)
	}
	if hreq.shouldSkip {
		req.Skip = true
	}
	req.Lang = p.scriptLang(req.AfterHCL)

	after, err := p.marshalAfter(req.AfterHCL)
	if err != nil {
		return req, err
	}
	req.After = after

	if req.CopyFrom != "" {
		var copyFromBody *HCLRequest
		for _, h := range p.Root.Requests {
			if h.Label == req.CopyFrom {
				copyFromBody = h
			}
		}
		if copyFromBody == nil {
			return req, fmt.Errorf("request (%s) copy_from not found: %s", hreq.Label, req.CopyFrom)
		}
		copyFrom, err := p.request(copyFromBody)
		if err != nil {
			return req, err
		}
		req.CombineFrom(copyFrom)
	}

	body, err := p.marshalRequestBody(req.BodyHCL, req.Headers)
	if err != nil {
		return req, err
	}
	if body != "" {
		req.Body = body
	}
	if req.Expect != nil {
		req.Expect.Body, err = p.marshalBody(req.Expect.BodyHCL)
		if err != nil {
			return req, err
		}
	}
	if err := req.SetDefaults(p.Ctx); err != nil {
		return req, err
	}
	req.Exports = p.RawExports
	// make body look nice if its json
	if json.Valid([]byte(req.Body)) {
		var buf bytes.Buffer
		err := json.Compact(&buf, []byte(req.Body))
		if err != nil {
			return req, err
		}
		req.Body = buf.String()
		// requests[label] = req
	}
	return req, nil
}

func (p *Parser) Requests() (map[string]request.Request, error) {
	requests := map[string]request.Request{}
	labels := []string{}

	for i, block := range p.Root.Requests {
		if slices.Contains(labels, block.Label) {
			return requests, fmt.Errorf(`labels must be unique: "%s" already exists`, block.Label)
		}

		// TODO: this needs a lot of information, maybe its best to break
		// up parsing and pass back the parser to the rest object
		req, err := p.Request(block)
		if err != nil {
			return requests, err
		}
		// req.BlockIndex = i
		p.Root.Requests[i].BlockIndex = i

		requests[req.Label] = req
		labels = append(labels, req.Label)
	}
	// process copy_froms
	for label, req := range requests {
		if requests[label].CopyFrom != "" {
			if _, ok := requests[req.CopyFrom]; !ok {
				return requests, fmt.Errorf("request (%s) copy_from not found: %s", label, req.CopyFrom)
			}
			req.CombineFrom(requests[req.CopyFrom])
			requests[label] = req
		}
		// check that required fields are set
		if requests[label].URL == "" {
			return requests, fmt.Errorf("url is required for request: %s", req.Label)
		}
	}
	return requests, nil
}

func (p *Parser) updateLocalsContext() {
	p.Ctx.Variables["locals"] = cty.ObjectVal(p.Locals)
	p.Ctx.Variables["schemas"] = cty.ObjectVal(p.Schemas)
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
	p.Ctx.Variables["exports"] = cty.ObjectVal(p.Exports)
	p.Ctx.Functions["try_exports"] = makeTryExportsFunc(p.Exports)
	p.Ctx.Functions["exports::try"] = p.Ctx.Functions["try_exports"]
}

// WithExports returns a copy of the parser whose context has the parser's
// exports and `exports` (which win). The copy has its own exports, so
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
			"exports": cty.ObjectVal(p.Exports),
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
			"try_exports":      makeTryExportsFunc(p.Exports), // deprecated: exports::try
			"exports::try":     makeTryExportsFunc(p.Exports),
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

func hasContentTypeHeader(headers map[string]string) bool {
	for k := range headers {
		if strings.EqualFold(k, "Content-Type") {
			return true
		}
	}
	return false
}

func isFormContentType(headers map[string]string) bool {
	for k, v := range headers {
		if strings.EqualFold(k, "Content-Type") {
			ct := strings.ToLower(strings.TrimSpace(v))
			if strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
				return true
			}
		}
	}
	return false
}

func (p *Parser) marshalRequestBody(bodyHCL hcl.Expression, headers map[string]string) (string, error) {
	if isFormContentType(headers) {
		bodyVal, diags := bodyHCL.Value(p.Ctx)
		if diags.HasErrors() {
			p.writeDiags(diags)
			return "", errors.New("could not decode body")
		}
		if bodyVal.Type().IsMapType() || bodyVal.Type().IsObjectType() {
			return encodeFormValue(bodyVal)
		}
	}
	return p.marshalBody(bodyHCL)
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

// dynamicContent is the body of a dynamic block's content block (the block it
// makes), or nil.
func dynamicContent(block *hclsyntax.Block) *hclsyntax.Body {
	for _, b := range block.Body.Blocks {
		if b.Type == "content" {
			return b.Body
		}
	}
	return nil
}

// dynamicCount is how many blocks a dynamic block makes: the length of its
// for_each (0 if it can't tell).
func (p *Parser) dynamicCount(block *hclsyntax.Block) int {
	attr, ok := block.Body.Attributes["for_each"]
	if !ok {
		return 0
	}
	v, diags := attr.Expr.Value(p.Ctx)
	if diags.HasErrors() || !v.IsKnown() || v.IsNull() || !v.CanIterateElements() {
		return 0
	}
	return v.LengthInt()
}

// scriptLang picks the lang for a script from its heredoc marker (<<MN or
// <<MIDNIGHT) or a read("./x.mn") extension, then config.default_language,
// then lua.
func (p *Parser) scriptLang(expr hcl.Expression) string {
	if lang := p.heredocLang(expr); lang != "" {
		return lang
	}
	if p.Config.DefaultLanguage != "" {
		if lang := restlua.LangFromName(p.Config.DefaultLanguage); lang != "" {
			return lang
		}
	}
	return restlua.LangLua
}

// heredocLang gets the lang from a heredoc marker, or from the extension of a
// read("./script.mn") (or .midnight) call, or "" if there isn't one.
// For lists ([lib.dump, <<MIDNIGHT ...]) the first hinted element wins
func (p *Parser) heredocLang(expr hcl.Expression) string {
	if expr == nil {
		return ""
	}
	if tuple, ok := expr.(*hclsyntax.TupleConsExpr); ok {
		for _, e := range tuple.Exprs {
			if lang := p.heredocLang(e); lang != "" {
				return lang
			}
		}
		return ""
	}
	if call, ok := expr.(*hclsyntax.FunctionCallExpr); ok {
		if call.Name != "read" || len(call.Args) != 1 {
			return ""
		}
		path, diags := call.Args[0].Value(p.Ctx)
		if diags.HasErrors() || !path.IsKnown() || path.IsNull() || path.Type() != cty.String {
			return ""
		}
		return restlua.LangFromName(strings.TrimPrefix(filepath.Ext(path.AsString()), "."))
	}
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

func (p *Parser) marshalAfter(afterHCL hcl.Expression) (string, error) {
	if afterHCL == nil {
		return "", nil
	}
	afterVal, diags := afterHCL.Value(p.Ctx)
	if diags.HasErrors() {
		p.writeDiags(diags)
		return "", errors.New("could not decode after")
	}
	afterVal, _ = afterVal.Unmark()
	if afterVal.IsNull() {
		return "", nil
	}
	if afterVal.Type() == cty.String {
		return afterVal.AsString(), nil
	}
	if afterVal.Type().IsTupleType() || afterVal.Type().IsListType() {
		var parts []string
		it := afterVal.ElementIterator()
		for it.Next() {
			_, elem := it.Element()
			elem, _ = elem.Unmark()
			if elem.IsNull() {
				continue
			}
			if elem.Type() != cty.String {
				return "", fmt.Errorf("after list elements must be strings, got %s", elem.Type().FriendlyName())
			}
			parts = append(parts, elem.AsString())
		}
		return strings.Join(parts, "\n"), nil
	}
	return "", fmt.Errorf("after must be a string or list of strings, got %s", afterVal.Type().FriendlyName())
}

// parseProxy resolves `proxy = "target"` and `proxy { ... }` into one Proxy.
func (p *Parser) parseProxy(expr hcl.Expression, block *server.Proxy) (*server.Proxy, error) {
	var target string
	if expr != nil {
		val, diags := expr.Value(p.Ctx)
		if diags.HasErrors() {
			p.writeDiags(diags)
			return nil, errors.New("could not decode")
		}
		val, _ = val.Unmark()
		if !val.IsNull() {
			if val.Type() != cty.String {
				return nil, fmt.Errorf("proxy = expects a target string, got %s (use a proxy { } block for options)", val.Type().FriendlyName())
			}
			if target = val.AsString(); target == "" {
				return nil, errors.New("target is empty")
			}
		}
	}
	switch {
	case target != "" && block != nil:
		return nil, errors.New("use either proxy = \"...\" or a proxy { } block, not both")
	case target != "":
		return &server.Proxy{Target: target}, nil
	case block == nil:
		return nil, nil
	}
	if block.Target == "" {
		return nil, errors.New("target is empty")
	}
	if block.Strip != "" && !strings.HasPrefix(block.Strip, "/") {
		return nil, fmt.Errorf("strip must start with /, got %q", block.Strip)
	}
	return block, nil
}

func (p *Parser) marshalKV(kvHCL hcl.Expression) (map[string]any, error) {
	if kvHCL == nil {
		return nil, nil
	}
	kvVal, diags := kvHCL.Value(p.Ctx)
	if diags.HasErrors() {
		p.writeDiags(diags)
		return nil, errors.New("could not decode server kv")
	}
	kvVal, _ = kvVal.Unmark()
	if kvVal.IsNull() {
		return nil, nil
	}
	if !kvVal.Type().IsMapType() && !kvVal.Type().IsObjectType() {
		return nil, fmt.Errorf("server kv must be a map or object, got %s", kvVal.Type().FriendlyName())
	}
	simple := ctyjson.SimpleJSONValue{Value: kvVal}
	jsonBytes, err := simple.MarshalJSON()
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(jsonBytes, &out); err != nil {
		return nil, err
	}
	return out, nil
}
