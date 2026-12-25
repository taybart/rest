package file

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"strconv"

	"github.com/taybart/rest/request"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

// Functions that encode and decode: base64, json, forms (see helpers.go)

func makeBase64EncodeFunc() function.Function {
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
			arg, _ := args[0].Unmark()
			return cty.StringVal(base64.StdEncoding.EncodeToString([]byte(arg.AsString()))), nil
		},
	})
}

func makeBase64DecodeFunc() function.Function {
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
			arg, _ := args[0].Unmark()
			decoded, err := base64.StdEncoding.DecodeString(arg.AsString())
			if err != nil {
				return cty.StringVal(""), err
			}
			return cty.StringVal(string(decoded)), nil
		},
	})
}

// makeRawFunc marks a string so socket playbooks send it as a raw text frame
// instead of JSON encoding it
func makeRawFunc() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{
				Name:        "body",
				Type:        cty.String,
				AllowMarked: true,
			},
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			body, _ := args[0].Unmark()
			return body.Mark(request.RawFrameMark), nil
		},
	})
}

func makeJSONDecodeFunc() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{
				Name:             "str",
				Type:             cty.String,
				AllowDynamicType: true,
			},
		},
		Type: func(args []cty.Value) (cty.Type, error) {
			if !args[0].IsKnown() {
				return cty.DynamicPseudoType, nil
			}

			jsonStr := args[0].AsString()
			jsonType, err := ctyjson.ImpliedType([]byte(jsonStr))
			if err != nil {
				return cty.DynamicPseudoType, err
			}

			return jsonType, nil
		},
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			jsonStr := args[0].AsString()

			// First determine the type
			jsonType, err := ctyjson.ImpliedType([]byte(jsonStr))
			if err != nil {
				return cty.DynamicVal, fmt.Errorf("invalid JSON: %s", err)
			}

			// Then unmarshal with that type
			val, err := ctyjson.Unmarshal([]byte(jsonStr), jsonType)
			if err != nil {
				return cty.DynamicVal, fmt.Errorf("failed to parse JSON: %s", err)
			}

			return val, nil
		},
	})
}

func makeJSONEncodeFunc() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{
				Name:             "value",
				Type:             cty.DynamicPseudoType,
				AllowDynamicType: true,
			},
		},
		Type: func(args []cty.Value) (cty.Type, error) {
			// Always returns a string
			return cty.String, nil
		},
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			// Marshal the input value to JSON
			jsonBytes, err := ctyjson.Marshal(args[0], args[0].Type())
			if err != nil {
				return cty.DynamicVal, fmt.Errorf("failed to marshal to JSON: %s", err)
			}
			return cty.StringVal(string(jsonBytes)), nil
		},
	})
}

func ctyScalarToString(v cty.Value) (string, error) {
	v, _ = v.Unmark()
	switch v.Type() {
	case cty.String:
		return v.AsString(), nil
	case cty.Number:
		return v.AsBigFloat().Text('f', -1), nil
	case cty.Bool:
		return strconv.FormatBool(v.True()), nil
	default:
		return "", fmt.Errorf("form value must be string, number, or bool, got %s", v.Type().FriendlyName())
	}
}

func encodeFormValue(valuesArg cty.Value) (string, error) {
	valuesArg, _ = valuesArg.Unmark()
	if !valuesArg.Type().IsMapType() && !valuesArg.Type().IsObjectType() {
		return "", fmt.Errorf("values must be a map or object, got %s", valuesArg.Type().FriendlyName())
	}
	valuesMap := valuesArg.AsValueMap()
	data := url.Values{}
	for k, v := range valuesMap {
		v, _ = v.Unmark()
		if v.IsNull() {
			continue
		}
		if v.Type().IsTupleType() || v.Type().IsListType() {
			it := v.ElementIterator()
			for it.Next() {
				_, elem := it.Element()
				s, err := ctyScalarToString(elem)
				if err != nil {
					return "", err
				}
				data.Add(k, s)
			}
			continue
		}
		s, err := ctyScalarToString(v)
		if err != nil {
			return "", err
		}
		data.Set(k, s)
	}
	return data.Encode(), nil
}

func makeFormFunc() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{
				Name:             "values",
				Type:             cty.DynamicPseudoType,
				AllowDynamicType: true,
			},
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			encoded, err := encodeFormValue(args[0])
			if err != nil {
				return cty.NilVal, err
			}
			return cty.StringVal(encoded), nil
		},
	})
}
