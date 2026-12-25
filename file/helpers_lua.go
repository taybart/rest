package file

import (
	"fmt"
	"strings"

	"github.com/taybart/midnight/luagen"
	restlua "github.com/taybart/rest/lua"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// Functions that share code w/ scripts (jwt), or make scripts

func makeLibObject() cty.Value {
	return cty.ObjectVal(map[string]cty.Value{
		"print_label": cty.StringVal(`print(('\n===%s==='):format(rest.label))`),
		"dump":        cty.StringVal("print(rest.req.dump..'\\n')\nprint(rest.res.dump)"),
		"print_req":   cty.StringVal("print(rest.req.dump)"),
		"print_res":   cty.StringVal("print(rest.res.dump)"),
		"print_body":  cty.StringVal("print(rest.res.body)"),
		"inspect_res": cty.StringVal("tools.inspect_res()"),
		"inspect_req": cty.StringVal("tools.inspect_req()"),
		"inspect_jwt": cty.StringVal("tools.inspect_jwt()"),
		"expected":    cty.StringVal("tools.expected()"),
	})
}

// makeLuaEncodeFunc makes lua::enc(value): value as a lua (and midnight)
// literal, ex. to hand HCL data to a script as code:
//
//	lua::enc({ title = "x", tags = ["a", "b"] }) // { tags = { 'a', 'b' }, title = 'x' }
func makeLuaEncodeFunc() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{
				Name:             "value",
				Type:             cty.DynamicPseudoType,
				AllowDynamicType: true,
				AllowMarked:      true,
				AllowNull:        true,
			},
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			v, err := ctyToGo(args[0])
			if err != nil {
				return cty.StringVal(""), fmt.Errorf("lua::enc: %w", err)
			}
			lit, err := luagen.Literal(v)
			if err != nil {
				return cty.StringVal(""), fmt.Errorf("lua::enc: %w", err)
			}
			return cty.StringVal(lit), nil
		},
	})
}

func makeJWTSignFunc() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{
				Name:             "claims",
				Type:             cty.DynamicPseudoType,
				AllowDynamicType: true,
				AllowMarked:      true,
			},
			{
				Name:        "secret",
				Type:        cty.String,
				AllowMarked: true,
			},
		},
		VarParam: &function.Parameter{
			Name:             "opts",
			Type:             cty.DynamicPseudoType,
			AllowDynamicType: true,
			AllowMarked:      true,
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			claims, err := ctyToMap(args[0])
			if err != nil {
				return cty.StringVal(""), fmt.Errorf("jwt::sign claims: %w", err)
			}
			secretVal, _ := args[1].Unmark()
			secret := secretVal.AsString()

			var opts restlua.JWTOptions
			if len(args) > 2 {
				optArg, _ := args[2].Unmark()
				if !optArg.IsNull() {
					if optArg.Type() == cty.String {
						opts.Algorithm = optArg.AsString()
					} else if optArg.Type().IsMapType() || optArg.Type().IsObjectType() {
						optMap, err := ctyToMap(optArg)
						if err != nil {
							return cty.StringVal(""), fmt.Errorf("jwt::sign opts: %w", err)
						}
						if alg, ok := optMap["alg"].(string); ok {
							opts.Algorithm = alg
						}
						if expIn, ok := optMap["expires_in"].(float64); ok {
							opts.ExpiresIn = expIn
						} else if ttl, ok := optMap["ttl"].(float64); ok {
							opts.ExpiresIn = ttl
						}
						if hdr, ok := optMap["header"].(map[string]any); ok {
							opts.Header = hdr
						} else if hdr, ok := optMap["headers"].(map[string]any); ok {
							opts.Header = hdr
						}
					} else {
						return cty.StringVal(""), fmt.Errorf("jwt::sign opts must be a string algorithm or map/object, got %s", optArg.Type().FriendlyName())
					}
				}
			}

			token, err := restlua.SignJWT(claims, secret, opts)
			if err != nil {
				return cty.StringVal(""), err
			}
			return cty.StringVal(token), nil
		},
	})
}

func makeJWTDecodeFunc() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{
				Name:             "token",
				Type:             cty.String,
				AllowDynamicType: true,
				AllowMarked:      true,
			},
		},
		Type: func(args []cty.Value) (cty.Type, error) {
			if !args[0].IsKnown() {
				return cty.DynamicPseudoType, nil
			}
			tokArg, _ := args[0].Unmark()
			claims, _, _, err := restlua.DecodeJWT(tokArg.AsString())
			if err != nil {
				return cty.DynamicPseudoType, nil
			}
			return valueToCty(claims).Type(), nil
		},
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			tokArg, _ := args[0].Unmark()
			claims, _, _, err := restlua.DecodeJWT(tokArg.AsString())
			if err != nil {
				return cty.DynamicVal, err
			}
			return valueToCty(claims), nil
		},
	})
}

func makeLuaHookFunc(luaFn string) function.Function {
	return function.New(&function.Spec{
		VarParam: &function.Parameter{
			Name:             "args",
			Type:             cty.DynamicPseudoType,
			AllowDynamicType: true,
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			var luaArgs []string
			for _, arg := range args {
				arg, _ = arg.Unmark()
				b, err := ctyjson.SimpleJSONValue{Value: arg}.MarshalJSON()
				if err != nil {
					return cty.StringVal(""), err
				}
				luaArgs = append(luaArgs, fmt.Sprintf("json.decode(%s)", restlua.Quote(string(b))))
			}
			return cty.StringVal(fmt.Sprintf("%s(%s)", luaFn, strings.Join(luaArgs, ", "))), nil
		},
	})
}
