package file

import (
	"fmt"

	"github.com/taybart/rest/request"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// is:: matchers for expect

func makeIsObject() cty.Value {
	rules := []string{
		"uuid", "uuidv4", "ulid", "nanoid", "jwt",
		"string", "number", "int", "integer",
		"bool", "boolean", "array", "list",
		"object", "map", "null", "nil",
		"any", "not_empty", "nonempty",
		"email", "url", "uri",
	}
	vals := make(map[string]cty.Value, len(rules))
	for _, r := range rules {
		vals[r] = cty.StringVal(request.IsToken(r))
	}
	return cty.ObjectVal(vals)
}

func makeIsFunc() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{
				Name: "rule",
				Type: cty.String,
			},
		},
		VarParam: &function.Parameter{
			Name: "arg",
			Type: cty.String,
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			rule := args[0].AsString()
			if len(args) > 1 {
				rule = rule + ":" + args[1].AsString()
			}
			if err := request.ValidateIsRule(rule); err != nil {
				return cty.NilVal, err
			}
			return cty.StringVal(request.IsToken(rule)), nil
		},
	})
}

// makeIsWrapFunc builds is::optional / is::array_of, which wrap any matcher,
// literal or structure (e.g. is::optional({ id = is.int })).
func makeIsWrapFunc(name string, wrap func(innerJSON string) string) function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{
				Name:      "matcher",
				Type:      cty.DynamicPseudoType,
				AllowNull: true,
			},
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			val, _ := args[0].Unmark()
			b, err := ctyjson.SimpleJSONValue{Value: val}.MarshalJSON()
			if err != nil {
				return cty.NilVal, fmt.Errorf("is::%s: %w", name, err)
			}
			return cty.StringVal(wrap(string(b))), nil
		},
	})
}
