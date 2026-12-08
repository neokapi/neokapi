package aiprovider

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodeSingleTranslation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		content string
		want    string
		wantErr bool
	}{
		{name: "object", content: `{"translation":"Hei"}`, want: "Hei"},
		{name: "surrounding whitespace", content: "\n {\"translation\":\"Hei\"} \n", want: "Hei"},
		{name: "empty translation is a value", content: `{"translation":""}`, want: ""},
		{name: "free text", content: "Hei", wantErr: true},
		{name: "text after the object", content: `{"translation":"Hei"} Wait, let me re-check.`, wantErr: true},
		{name: "second object", content: `{"translation":"Hei"}{"translation":"Hallo"}`, wantErr: true},
		{name: "text before the object", content: `Here it is: {"translation":"Hei"}`, wantErr: true},
		{name: "missing field", content: `{"text":"Hei"}`, wantErr: true},
		{name: "extra field", content: `{"translation":"Hei","reasoning":"I checked the tags"}`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := DecodeSingleTranslation(tc.content)
			if tc.wantErr {
				require.ErrorIs(t, err, ErrUnstructuredReply)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// The OpenAI provider's single-block translate asks for the translation schema
// and refuses a free-text reply, which is how a model's remarks reached the
// stored translation.
func TestOpenAITranslateRefusesFreeText(t *testing.T) {
	t.Parallel()
	leak := "Viser de første <x id=\"1/\"/> av <x id=\"2/\"/>\n\nWait, let me re-check the tags carefully.\n\nViser de første <x id=\"1/\"/> av <x id=\"2/\"/>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req openaiRequest
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		if assert.NotNil(t, req.ResponseFormat) && assert.NotNil(t, req.ResponseFormat.JSONSchema) {
			assert.Equal(t, "json_schema", req.ResponseFormat.Type)
			assert.Equal(t, "translation", req.ResponseFormat.JSONSchema.Name)
			assert.True(t, req.ResponseFormat.JSONSchema.Strict)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(openaiResponse{
			Choices: []openaiChoice{{Message: openaiMessage{Content: leak}}},
			Model:   "gpt-test",
		})
	}))
	defer srv.Close()

	p := NewOpenAIProvider(Config{BaseURL: srv.URL, APIKey: "k", Model: "gpt-test"})
	_, err := p.Translate(t.Context(), TranslateRequest{
		Source: "Showing first <x id=\"1/\"/> of <x id=\"2/\"/>", SourceLanguage: "en", TargetLocale: "nb", PreserveTags: true,
	})
	require.ErrorIs(t, err, ErrUnstructuredReply)
}

func TestTranslatesStructured(t *testing.T) {
	t.Parallel()
	for _, id := range []ProviderID{OpenAI, AzureOpenAI, Anthropic, Gemini} {
		assert.True(t, TranslatesStructured(id), id)
	}
	for _, id := range []ProviderID{Ollama, "mock", "demo"} {
		assert.False(t, TranslatesStructured(id), id)
	}
}
