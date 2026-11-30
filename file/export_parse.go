package file

import (
	"fmt"
	"strings"

	"github.com/taybart/rest/server"
	"github.com/zclconf/go-cty/cty"
)

// parseHandlerExport reads a handler's `export`: false leaves it out of the
// static export, a list of paths are the pages to export for a handler w/
// path params (true, or no export, exports a handler w/o params).
func (p *Parser) parseHandlerExport(h *server.Handler) error {
	if h.ExportHCL == nil {
		return nil
	}
	val, diags := h.ExportHCL.Value(p.Ctx)
	if diags.HasErrors() {
		p.writeDiags(diags)
		return fmt.Errorf("handler %s %s: export: could not decode", h.Method, h.Path)
	}
	val, _ = val.Unmark()
	if val.IsNull() {
		return nil
	}
	fail := func(msg string) error {
		return fmt.Errorf("handler %s %s: export %s", h.Method, h.Path, msg)
	}
	if !strings.EqualFold(h.Method, "GET") {
		return fail("only works for GET handlers")
	}
	switch {
	case val.Type() == cty.Bool:
		h.NoExport = val.False()
		return nil
	case val.Type().IsTupleType() || val.Type().IsListType():
		for it := val.ElementIterator(); it.Next(); {
			_, v := it.Element()
			v, _ = v.Unmark()
			if v.IsNull() || v.Type() != cty.String {
				return fail("must be a list of paths (strings)")
			}
			path := v.AsString()
			if !strings.HasPrefix(path, "/") {
				return fail(fmt.Sprintf("paths must start with /, got %q", path))
			}
			h.ExportPaths = append(h.ExportPaths, path)
		}
		if len(h.ExportPaths) == 0 {
			return fail("is an empty list (use export = false to leave it out)")
		}
		return nil
	}
	return fail("must be false or a list of paths")
}
