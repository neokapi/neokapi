package aiprovider

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnthropicSchema(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   map[string]any
		want map[string]any
	}{
		{
			name: "each object is closed",
			in: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"axes": map[string]any{"type": "array", "items": map[string]any{
						"type":       "object",
						"properties": map[string]any{"axis": map[string]any{"type": "string"}},
						"required":   []string{"axis"},
					}},
				},
				"required": []string{"axes"},
			},
			want: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"axes": map[string]any{"type": "array", "items": map[string]any{
						"type":                 "object",
						"properties":           map[string]any{"axis": map[string]any{"type": "string"}},
						"required":             []any{"axis"},
						"additionalProperties": false,
					}},
				},
				"required":             []any{"axes"},
				"additionalProperties": false,
			},
		},
		{
			name: "a rejected constraint moves into the description",
			in: map[string]any{"type": "array", "minItems": 2, "items": map[string]any{
				"type": "number", "description": "how sure", "minimum": 0, "maximum": 1,
			}},
			want: map[string]any{"type": "array", "minItems": 1, "description": "(minItems: 2)", "items": map[string]any{
				"type": "number", "description": "how sure (minimum: 0, maximum: 1)",
			}},
		},
		{
			name: "a property with the name of a constraint stays",
			in: map[string]any{
				"type":       "object",
				"properties": map[string]any{"minimum": map[string]any{"type": "number"}},
			},
			want: map[string]any{
				"type":                 "object",
				"properties":           map[string]any{"minimum": map[string]any{"type": "number"}},
				"additionalProperties": false,
			},
		},
		{
			name: "an object that can be null, and the branches of anyOf",
			in: map[string]any{"anyOf": []map[string]any{
				{"type": []string{"object", "null"}},
				{"type": "integer", "multipleOf": 5},
			}},
			want: map[string]any{"anyOf": []any{
				map[string]any{"type": []any{"object", "null"}, "additionalProperties": false},
				map[string]any{"type": "integer", "description": "(multipleOf: 5)"},
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := anthropicSchema(JSONSchema{Name: "s", Schema: tt.in})
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestAnthropicSchemaLeavesTheCallersSchema(t *testing.T) {
	t.Parallel()
	in := map[string]any{"type": "object", "properties": map[string]any{"n": map[string]any{"type": "number", "minimum": 0}}}
	_, err := anthropicSchema(JSONSchema{Name: "s", Description: "d", Schema: in})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"type": "object", "properties": map[string]any{"n": map[string]any{"type": "number", "minimum": 0}}}, in)
}

func TestAnthropicSchemaErrors(t *testing.T) {
	t.Parallel()
	_, err := anthropicSchema(JSONSchema{Name: "map", Schema: map[string]any{
		"type": "object", "additionalProperties": map[string]any{"type": "string"},
	}})
	require.ErrorContains(t, err, "keys that the schema does not list")

	_, err = anthropicSchema(JSONSchema{Name: "none"})
	require.ErrorContains(t, err, "needs a schema")
}
