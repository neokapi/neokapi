package tools

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// Every schema that a tool asks a model to follow reaches the Claude API in the
// form it accepts. The API returns a 400 for a schema outside its rules:
// https://platform.claude.com/docs/en/build-with-claude/structured-outputs/schema-rules
func TestSchemasFollowTheRulesOfTheClaudeAPI(t *testing.T) {
	t.Parallel()

	schemas := []aiprovider.JSONSchema{
		aiCheckSchema(),
		aiprovider.SingleTranslationSchema(),
		axisDiscoverLLMSchema(),
		batchTranslationSchema(),
		chunkSchema(),
		extractionSchema(),
		termFormsSchema(),
		termTranslateSchema(),
		terminologySchema(),
		voiceFindingsSchema(),
		voiceInferLLMSchema(),
	}
	for _, schema := range schemas {
		t.Run(schema.Name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := claudeRejects(r.Body); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = fmt.Fprintf(w, `{"error":{"type":"invalid_request_error","message":%q}}`, err.Error())
					return
				}
				_, _ = io.WriteString(w, `{"stop_reason":"end_turn","content":[{"type":"text","text":"{}"}]}`)
			}))
			defer srv.Close()

			p := aiprovider.NewAnthropicProvider(aiprovider.Config{BaseURL: srv.URL, APIKey: "test-key"})
			_, err := p.ChatStructured(t.Context(), []aiprovider.Message{aiprovider.TextMessage(aiprovider.RoleUser, "Hi")}, schema)
			require.NoError(t, err)
		})
	}
}

// claudeRejects returns the reason the Claude API has to reject a structured
// request, by its documented rules.
func claudeRejects(body io.Reader) error {
	var req struct {
		ToolChoice   map[string]any `json:"tool_choice"`
		OutputConfig struct {
			Format struct {
				Type   string         `json:"type"`
				Schema map[string]any `json:"schema"`
			} `json:"format"`
		} `json:"output_config"`
	}
	if err := json.NewDecoder(body).Decode(&req); err != nil {
		return err
	}
	if kind := req.ToolChoice["type"]; kind == "tool" || kind == "any" {
		return fmt.Errorf("tool_choice: type %q is not supported for this model", kind)
	}
	if req.OutputConfig.Format.Type != "json_schema" {
		return fmt.Errorf("output_config.format.type: %q", req.OutputConfig.Format.Type)
	}
	return claudeRejectsSchema("schema", req.OutputConfig.Format.Schema)
}

// claudeKeywords are the keywords that the schemas here may use.
var claudeKeywords = []string{
	"type", "description", "properties", "required", "additionalProperties",
	"items", "enum", "const", "anyOf", "minItems",
}

func claudeRejectsSchema(at string, node map[string]any) error {
	for key := range node {
		if !slices.Contains(claudeKeywords, key) {
			return fmt.Errorf("%s: %q is not supported", at, key)
		}
	}
	if node["type"] == "object" && node["additionalProperties"] != false {
		return fmt.Errorf("%s: additionalProperties must be false", at)
	}
	if n, ok := node["minItems"].(float64); ok && n > 1 {
		return fmt.Errorf("%s: minItems %v is not supported", at, n)
	}
	children := map[string]any{"items": node["items"]}
	if named, ok := node["properties"].(map[string]any); ok {
		maps.Copy(children, named)
	}
	if list, ok := node["anyOf"].([]any); ok {
		for i, v := range list {
			children[fmt.Sprintf("anyOf %d", i)] = v
		}
	}
	for name, v := range children {
		if child, ok := v.(map[string]any); ok {
			if err := claudeRejectsSchema(at+"."+name, child); err != nil {
				return err
			}
		}
	}
	return nil
}
