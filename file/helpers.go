package file

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/hashicorp/hcl/v2/ext/customdecode"
	gonanoid "github.com/matoous/go-nanoid/v2"
	restlua "github.com/taybart/rest/lua"
	"github.com/taybart/rest/pack"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/gocty"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// expandHome turns a leading "~/" (or a bare "~") into the user's home directory
func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, p[1:])
}

/*** Functions ***/

// makeFileReadFunc is read(path), each path read is passed to seen
func makeFileReadFunc(seen func(string)) function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{
				Name:        "read",
				Type:        cty.String,
				AllowMarked: true,
			},
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			pathArg, _ := args[0].Unmark()
			path := expandHome(pathArg.AsString())
			seen(path)
			val, err := pack.ReadFile(path)
			if err != nil {
				return cty.StringVal(""), err
			}
			return cty.StringVal(string(val)), nil
		},
	})
}

func makeTrimFunc() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{
				Name: "messy",
				Type: cty.String,
			},
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			if len(args) == 0 {
				return cty.StringVal(""), nil
			}
			messy := args[0]
			return cty.StringVal(strings.TrimSpace(messy.AsString())), nil
		},
	})
}

// makeEnvFunc is env("KEY") or env("KEY", default). The default is only
// evaluated when KEY is unset or empty, so env("PASSWORD", op::read(...))
// doesn't call op when PASSWORD is set.
func makeEnvFunc() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{
				Name:        "env",
				Type:        cty.String,
				AllowMarked: true,
			},
		},
		// optional default: env("KEY", "fallback"), passed unevaluated
		VarParam: &function.Parameter{
			Name: "default",
			Type: customdecode.ExpressionClosureType,
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			if len(args) > 2 {
				return cty.NilVal, fmt.Errorf("env takes at most 2 arguments (key, default), got %d", len(args))
			}
			envArg, _ := args[0].Unmark()
			val := os.Getenv(envArg.AsString())
			if val != "" || len(args) < 2 {
				return cty.StringVal(val), nil
			}
			def, diags := customdecode.ExpressionClosureFromVal(args[1]).Value()
			if diags.HasErrors() {
				return cty.NilVal, function.NewArgError(1, diags)
			}
			def, _ = def.Unmark()
			if !def.IsKnown() {
				return cty.UnknownVal(cty.String), nil
			}
			def, err := convert.Convert(def, cty.String)
			if err != nil {
				return cty.NilVal, function.NewArgErrorf(1, "default must be a string: %s", err)
			}
			if def.IsNull() {
				return cty.StringVal(""), nil
			}
			return def, nil
		},
	})
}

func makeUUIDFunc() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{},
		Type:   function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			return cty.StringVal(uuid.NewString()), nil
		},
	})
}

func makeULIDFunc() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{},
		Type:   function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			return cty.StringVal(restlua.NewULID()), nil
		},
	})
}

func makeNanoIDFunc() function.Function {
	return function.New(&function.Spec{
		VarParam: &function.Parameter{
			Name: "args",
			Type: cty.DynamicPseudoType,
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			// Default values
			lengthInt := 21
			var alphabet string

			// Handle optional size argument
			if len(args) > 0 && !args[0].IsNull() {
				err := gocty.FromCtyValue(args[0], &lengthInt)
				if err != nil {
					return cty.NilVal, err
				}
			}

			// Handle optional alphabet argument
			if len(args) > 1 && !args[1].IsNull() {
				alphabet = args[1].AsString()
			}

			// Generate the ID
			if alphabet != "" {
				id, err := gonanoid.Generate(alphabet, lengthInt)
				if err != nil {
					return cty.NilVal, err
				}
				return cty.StringVal(id), nil
			}

			id, err := gonanoid.New(lengthInt)
			if err != nil {
				return cty.NilVal, err
			}
			return cty.StringVal(id), nil
		},
	})
}

func makeTryCtxFunc(exports map[string]cty.Value) function.Function {
	return function.New(&function.Spec{
		VarParam: &function.Parameter{
			Name:             "args",
			Type:             cty.DynamicPseudoType,
			AllowDynamicType: true,
			AllowNull:        true,
		},
		Type: func(args []cty.Value) (cty.Type, error) {
			if len(args) == 0 || args[0].IsNull() {
				return cty.DynamicPseudoType, errors.New("ctx::try: a key is required")
			}
			if !args[0].IsKnown() {
				return cty.DynamicPseudoType, nil
			}
			key := args[0].AsString()
			if val, ok := exports[key]; ok {
				return val.Type(), nil
			}
			if len(args) > 1 && !args[1].IsNull() {
				return args[1].Type(), nil
			}
			return cty.String, nil
		},
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			if len(args) == 0 || args[0].IsNull() {
				return cty.NilVal, errors.New("ctx::try: a key is required")
			}

			key := args[0].AsString()
			if val, ok := exports[key]; ok {
				return val, nil
			}
			if len(args) > 1 && !args[1].IsNull() {
				return args[1], nil
			}
			return cty.StringVal(""), nil
		},
	})
}

// ctyToGo converts an HCL value to plain Go values: nil, bool, float64,
// string, []any, and map[string]any (through JSON, like ctyToMap).
func ctyToGo(val cty.Value) (any, error) {
	val, _ = val.UnmarkDeep()
	if val.IsNull() {
		return nil, nil
	}
	jsonBytes, err := ctyjson.SimpleJSONValue{Value: val}.MarshalJSON()
	if err != nil {
		return nil, err
	}
	var out any
	if err := json.Unmarshal(jsonBytes, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func ctyToMap(val cty.Value) (map[string]any, error) {
	val, _ = val.Unmark()
	if !val.Type().IsMapType() && !val.Type().IsObjectType() {
		return nil, fmt.Errorf("expected map or object, got %s", val.Type().FriendlyName())
	}
	jsonBytes, err := ctyjson.SimpleJSONValue{Value: val}.MarshalJSON()
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(jsonBytes, &out); err != nil {
		return nil, err
	}
	return out, nil
}
