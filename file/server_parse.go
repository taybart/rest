package file

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/dynblock"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/taybart/rest/server"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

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
			var err error
			if serv.SetupLang, err = p.scriptLang(attr.Expr); err != nil {
				return serv, err
			}
		}
		// blocks decode in order, so the nth block is the nth middleware/handler/job
		// (a dynamic block is as many blocks as its for_each makes, each w/ its
		// content's script)
		var mws, handlers, jobs int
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
				if attr == nil {
					attr = script.Attributes["ws"]
				}
				if attr != nil {
					expr = attr.Expr
				}
			}
			lang, err := p.scriptLang(expr)
			if err != nil {
				return serv, err
			}
			for range count {
				switch {
				case typ == "middleware" && mws < len(serv.Middlewares):
					serv.Middlewares[mws].Lang = lang
					mws++
				case typ == "handler" && handlers < len(serv.Handlers):
					serv.Handlers[handlers].Lang = lang
					handlers++
				case typ == "job" && jobs < len(serv.Jobs):
					serv.Jobs[jobs].Lang = lang
					jobs++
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
	if serv.MaxRenders < 0 {
		return serv, fmt.Errorf("server max_renders: must be 0 (no limit) or more, got %d", serv.MaxRenders)
	}
	if serv.MaxBody != "" {
		if _, err := server.ParseSize(serv.MaxBody); err != nil {
			return serv, fmt.Errorf("server max_body: %w", err)
		}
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
	if err := parseJobs(serv.Jobs); err != nil {
		return serv, err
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
			if err := p.parseHandlerWS(handler); err != nil {
				return serv, err
			}
			if handler.Cache != "" {
				if err := parseHandlerCache(handler); err != nil {
					return serv, err
				}
			} else if len(handler.Vary) > 0 {
				return serv, fmt.Errorf("handler %s %s: vary needs cache", handler.Method, handler.Path)
			} else if handler.CacheQuery != nil {
				return serv, fmt.Errorf("handler %s %s: cache_query needs cache", handler.Method, handler.Path)
			} else if handler.BrowserCache != "" {
				return serv, fmt.Errorf("handler %s %s: browser_cache needs cache", handler.Method, handler.Path)
			} else if handler.Stale != "" {
				return serv, fmt.Errorf("handler %s %s: stale needs cache", handler.Method, handler.Path)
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
// `browser_cache` (the Cache-Control sent with them) and `stale`.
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
	if h.CacheQuery != nil && h.Expect != nil {
		for name := range h.Expect.Query {
			if !slices.Contains(h.CacheQuery, name) {
				return fmt.Errorf("handler %s %s: expect.query.%s has to be in cache_query too", h.Method, h.Path, name)
			}
		}
	}
	if h.Stale != "" {
		if h.StaleTTL, err = time.ParseDuration(h.Stale); err != nil || h.StaleTTL <= 0 {
			return fmt.Errorf("handler %s %s: stale must be a duration (ex. \"24h\"), got %q", h.Method, h.Path, h.Stale)
		}
	}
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
