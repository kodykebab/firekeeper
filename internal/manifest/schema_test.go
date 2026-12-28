package manifest

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type schemaNode struct {
	Ref        string                `json:"$ref"`
	Properties map[string]schemaNode `json:"properties"`
	Definition map[string]schemaNode `json:"$defs"`
	Items      *schemaNode           `json:"items"`
	Additional json.RawMessage       `json:"additionalProperties"`
}

func TestSchemaHasTheKeysOfTheParser(t *testing.T) {
	var root schemaNode
	if err := json.Unmarshal(Schema, &root); err != nil {
		t.Fatal(err)
	}
	compareKeys(t, root, root, reflect.TypeFor[document](), "document")
}

func compareKeys(t *testing.T, root, node schemaNode, kind reflect.Type, path string) {
	if node.Ref != "" {
		node = root.Definition[strings.TrimPrefix(node.Ref, "#/$defs/")]
	}
	switch kind.Kind() {
	case reflect.Pointer:
		compareKeys(t, root, node, kind.Elem(), path)
	case reflect.Slice:
		if node.Items != nil {
			compareKeys(t, root, *node.Items, kind.Elem(), path)
		}
	case reflect.Map:
		var element schemaNode
		if json.Unmarshal(node.Additional, &element) == nil && element.Properties != nil || element.Ref != "" {
			compareKeys(t, root, element, kind.Elem(), path)
		}
	case reflect.Struct:
		// A type with its own parser, such as value, has no keys here.
		if node.Properties == nil {
			return
		}
		var keys, known []string
		for field := range kind.Fields() {
			key, _, _ := strings.Cut(field.Tag.Get("yaml"), ",")
			keys = append(keys, key)
			compareKeys(t, root, node.Properties[key], field.Type, path+"."+key)
		}
		for key := range node.Properties {
			known = append(known, key)
		}
		slices.Sort(keys)
		slices.Sort(known)
		if !slices.Equal(keys, known) {
			t.Errorf("%s: the parser knows %v, the schema has %v", path, keys, known)
		}
	}
}
