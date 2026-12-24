package file

import (
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/taybart/rest/server"
	"github.com/zclconf/go-cty/cty"
)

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
