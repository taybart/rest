package file

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"text/template"

	"github.com/google/uuid"
	gonanoid "github.com/matoous/go-nanoid/v2"
	"github.com/taybart/midnight/luagen"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	ctyjson "github.com/zclconf/go-cty/cty/json"
)

func makeGoTemplateFunc() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{
				Name: "template",
				Type: cty.String,
			},
			{
				Name:             "values",
				Type:             cty.DynamicPseudoType,
				AllowDynamicType: true,
			},
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			tmpl := args[0].AsString()
			valuesArg := args[1]

			if valuesArg.Type().IsMapType() || valuesArg.Type().IsObjectType() {
				// (any values: strings, numbers, lists, and objects, ex.
				// `{{.page.title}}`, or `{{lua .pages}}` for a lua literal)
				converted, err := ctyToGo(valuesArg)
				if err != nil {
					return cty.StringVal(""), fmt.Errorf("tmpl values: %w", err)
				}
				values, _ := converted.(map[string]any)
				if values == nil {
					values = map[string]any{}
				}

				t, err := template.New("tmpl").
					Funcs(template.FuncMap{
						"get": func(key string) string {
							if val, ok := values[key]; ok && val != nil {
								return fmt.Sprintf("%v", val)
							}
							return fmt.Sprintf("{{.%s}}", key)
						},
						"uuid": func() string {
							return uuid.NewString()
						},
						// a value as a lua (and midnight) literal, see lua::enc
						"lua": luagen.Literal,
						"nanoid": func(args ...any) string {
							length := 21
							alphabet := ""

							if len(args) >= 1 {
								switch v := args[0].(type) {
								case int:
									length = v
								case string:
									if l, err := strconv.Atoi(v); err == nil {
										length = l
									}
								}
							}
							if len(args) >= 2 {
								if str, ok := args[1].(string); ok {
									alphabet = str
								}
							}
							if alphabet != "" {
								return gonanoid.MustGenerate(alphabet, length)
							}
							return gonanoid.Must(length)
						},
					}).Parse(tmpl)
				if err != nil {
					return cty.StringVal(""), err
				}
				var ret strings.Builder
				if err := t.Execute(&ret, values); err != nil {
					return cty.StringVal(""), err
				}
				return cty.StringVal(ret.String()), nil
			}

			return cty.StringVal(""), fmt.Errorf("values must be a list or map, got %s", valuesArg.Type().FriendlyName())
		},
	})
}

func makeTemplateFunc() function.Function {
	return function.New(&function.Spec{
		Params: []function.Parameter{
			{
				Name: "template",
				Type: cty.String,
			},
			{
				Name:             "values",
				Type:             cty.DynamicPseudoType,
				AllowDynamicType: true,
			},
		},
		Type: function.StaticReturnType(cty.String),
		Impl: func(args []cty.Value, retType cty.Type) (cty.Value, error) {
			template := args[0].AsString()
			valuesArg := args[1]

			// check if named or indexed template
			switch {
			case valuesArg.Type().IsListType() || valuesArg.Type().IsTupleType():
				return replaceIndexedPlaceholders(template, valuesArg)

			case valuesArg.Type().IsMapType() || valuesArg.Type().IsObjectType():
				return replaceNamedPlaceholders(template, valuesArg)

			default:
				return cty.NilVal, fmt.Errorf("values must be a list or map, got %s", valuesArg.Type().FriendlyName())
			}
		},
	})
}

func replaceIndexedPlaceholders(template string, values cty.Value) (cty.Value, error) {
	valuesList := values.AsValueSlice()
	result := template

	// Use regex to find all indexed placeholders
	re := regexp.MustCompile(`\{\{\$(\d+)\}\}`)

	result = re.ReplaceAllStringFunc(result, func(match string) string {
		indexStr := re.FindStringSubmatch(match)[1]
		index, _ := strconv.Atoi(indexStr)

		// Check bounds
		if index >= len(valuesList) {
			// Keep placeholder if index out of bounds
			return match
		}

		val := valuesList[index]
		if val.Type() == cty.String {
			return val.AsString()
		}

		// For non-string types, convert to JSON representation
		jsonVal := ctyjson.SimpleJSONValue{Value: val}
		jsonBytes, _ := jsonVal.MarshalJSON()
		return string(jsonBytes)
	})

	return cty.StringVal(result), nil
}

func replaceNamedPlaceholders(template string, values cty.Value) (cty.Value, error) {
	valuesMap := values.AsValueMap()
	result := template

	// Use regex to find all named placeholders
	// TODO: test if whitespace in regex is too loose
	// re := regexp.MustCompile(`\{\{([a-zA-Z_]\w*)\}\}`)
	re := regexp.MustCompile(`\{\{([\.a-zA-Z_]*)\}\}`)

	result = re.ReplaceAllStringFunc(result, func(match string) string {
		name := re.FindStringSubmatch(match)[1]

		val, exists := valuesMap[name]
		// Keep placeholder if not found
		if !exists {
			return match
		}

		if val.Type() == cty.String {
			return val.AsString()
		}

		// For non-string types, convert to JSON representation
		jsonVal := ctyjson.SimpleJSONValue{Value: val}
		jsonBytes, _ := jsonVal.MarshalJSON()
		return string(jsonBytes)
	})

	// fmt.Println(result)
	return cty.StringVal(result), nil
}
