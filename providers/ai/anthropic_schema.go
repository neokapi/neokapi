package aiprovider

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// anthropicUnsupported are the constraints of JSON Schema that the Messages API
// rejects in an output format.
var anthropicUnsupported = []string{
	"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf",
	"maxItems", "uniqueItems",
}

// anthropicSchema returns a copy of a schema in the form the Messages API takes
// as an output format. Each object is closed (additionalProperties: false), and
// a constraint that the API rejects moves into the description, where the model
// still reads it. The format has no field for the description of the schema, so
// that one goes on the root.
func anthropicSchema(s JSONSchema) (map[string]any, error) {
	// The round trip gives a copy in which every level is a map[string]any or a
	// []any, whatever Go types the caller built the schema from.
	raw, err := json.Marshal(s.Schema)
	if err != nil {
		return nil, fmt.Errorf("anthropic: marshal schema: %w", err)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, fmt.Errorf("anthropic: read schema: %w", err)
	}
	if root == nil {
		return nil, errors.New("anthropic: a structured request needs a schema")
	}
	if _, ok := root["description"]; !ok && s.Description != "" {
		root["description"] = s.Description
	}
	if err := adaptSchema(root); err != nil {
		return nil, fmt.Errorf("anthropic: schema %q: %w", s.Name, err)
	}
	return root, nil
}

// adaptSchema changes one schema and the schemas within it in place.
func adaptSchema(node map[string]any) error {
	if isObjectSchema(node) {
		if free, ok := node["additionalProperties"]; ok && free != false {
			return errors.New("an object allows keys that the schema does not list")
		}
		node["additionalProperties"] = false
	}

	var moved []string
	for _, key := range anthropicUnsupported {
		if v, ok := node[key]; ok {
			moved = append(moved, fmt.Sprintf("%s: %v", key, v))
			delete(node, key)
		}
	}
	if n, ok := node["minItems"].(float64); ok && n > 1 {
		moved = append(moved, fmt.Sprintf("minItems: %v", n))
		node["minItems"] = 1
	}
	if len(moved) > 0 {
		description, _ := node["description"].(string)
		node["description"] = strings.TrimSpace(description + " (" + strings.Join(moved, ", ") + ")")
	}

	for _, child := range subschemas(node) {
		if err := adaptSchema(child); err != nil {
			return err
		}
	}
	return nil
}

// isObjectSchema reports whether a schema describes an object, also as one of
// several types ("type": ["object", "null"]).
func isObjectSchema(node map[string]any) bool {
	if types, ok := node["type"].([]any); ok {
		return slices.Contains(types, any("object"))
	}
	return node["type"] == "object" || node["properties"] != nil
}

// subschemas lists the schemas directly within a schema. The keys of properties
// and $defs are names that the caller chose, so only their values are schemas.
func subschemas(node map[string]any) []map[string]any {
	var out []map[string]any
	add := func(v any) {
		if child, ok := v.(map[string]any); ok {
			out = append(out, child)
		}
	}
	add(node["items"])
	for _, key := range []string{"anyOf", "allOf"} {
		list, _ := node[key].([]any)
		for _, v := range list {
			add(v)
		}
	}
	for _, key := range []string{"properties", "$defs", "definitions"} {
		named, _ := node[key].(map[string]any)
		for _, name := range slices.Sorted(maps.Keys(named)) {
			add(named[name])
		}
	}
	return out
}
