package file

import (
	"fmt"
	"strings"

	"github.com/taybart/rest/server"
	"github.com/zclconf/go-cty/cty"
)

// parseHandlerWS reads a handler's `ws`: true echoes messages, a string is
// the script that handles its connections (see server/ws.go).
func (p *Parser) parseHandlerWS(h *server.Handler) error {
	if h.WSHCL == nil {
		return nil
	}
	fail := func(msg string) error {
		return fmt.Errorf("handler %s %s: ws %s", h.Method, h.Path, msg)
	}
	val, diags := h.WSHCL.Value(p.Ctx)
	if diags.HasErrors() {
		p.writeDiags(diags)
		return fail("could not be decoded")
	}
	val, _ = val.Unmark()
	switch {
	case val.IsNull():
		return nil
	case !val.IsKnown():
		return fail("must be known")
	case val.Type() == cty.Bool:
		h.WS = val.True()
		return nil
	case val.Type() != cty.String:
		return fail("must be true (echo) or a script")
	case strings.TrimSpace(val.AsString()) == "":
		return fail("is an empty script")
	case !strings.EqualFold(h.Method, "GET") && h.Method != "*":
		return fail("only works for GET handlers (websockets start as a GET)")
	case h.Fn != "" || h.Page != "" || h.Proxy != nil || h.Response != nil || p.hasProxyAttr(h):
		return fail("can't be used with fn, page, proxy, or response")
	case h.Stateful:
		return fail("doesn't need stateful (each connection has its own state)")
	}
	h.WS, h.WSFn = true, val.AsString()
	return nil
}

// hasProxyAttr is true for a handler w/ `proxy = "target"` (not a block)
func (p *Parser) hasProxyAttr(h *server.Handler) bool {
	if h.ProxyHCL == nil {
		return false
	}
	val, diags := h.ProxyHCL.Value(p.Ctx)
	return diags.HasErrors() || !val.IsNull()
}
