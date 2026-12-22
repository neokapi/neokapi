package tools_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/tool"
	libtools "github.com/neokapi/neokapi/core/tools"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// A block a context file keeps as written (`translate: false`) is owed no
// translation, but its source is content like any other: entity-extract
// finds its entities, redact withholds them, and voice-check sends the model
// the redacted text. A block the format marks not translatable is left alone
// by a redact step that is not asked for the whole block.
func TestKeptBlockIsRedactedBeforeVoiceCheck(t *testing.T) {
	const name = "John Smith"
	kept := model.NewBlock("legal", "Signed by John Smith for Example Holdings.")
	kept.SourceLocale = "en"
	kept.SetKeptAsWritten()
	body := model.NewBlock("body", "Ask John Smith today.")
	body.SourceLocale = "en"
	body.Translatable = true

	extract := aiprovider.NewMockProvider()
	extract.ChatStructuredFunc = func(_ context.Context, _ []aiprovider.Message, _ aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		return &aiprovider.ChatResponse{Model: "m", Content: extractionResponse([]extractionBlock{
			{BlockID: "legal", Entities: []extractionEntity{{Text: name, Type: "person", Offset: 10, Length: 10, Confidence: 0.97}}},
			{BlockID: "body", Entities: []extractionEntity{{Text: name, Type: "person", Offset: 4, Length: 10, Confidence: 0.97}}},
		})}, nil
	}
	var mu sync.Mutex
	var sent []string
	voice := aiprovider.NewMockProvider()
	voice.ChatStructuredFunc = func(_ context.Context, messages []aiprovider.Message, _ aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		raw, _ := json.Marshal(messages)
		mu.Lock()
		sent = append(sent, string(raw))
		mu.Unlock()
		return &aiprovider.ChatResponse{Model: "m", Content: `{"findings": []}`}, nil
	}

	redact, err := libtools.NewRedactTool(&libtools.RedactConfig{Detectors: []string{libtools.DetectEntities}})
	require.NoError(t, err)
	chain := []tool.Tool{
		tools.NewAIEntityExtractTool(extract, nil, tools.AIEntityExtractConfig{Locale: "en"}),
		redact,
		tools.NewVoiceCheckTool(voice, &coreprofile.VoiceProfile{Name: "plain", Tone: coreprofile.ToneProfile{Formality: "formal"}}),
	}
	parts := []*model.Part{{Type: model.PartBlock, Resource: kept}, {Type: model.PartBlock, Resource: body}}
	for _, step := range chain {
		parts = runStep(t, step, parts)
	}

	require.Len(t, sent, 2, "voice-check read both blocks")
	all := strings.Join(sent, "\n")
	assert.NotContains(t, all, name, "no request holds the original value")
	assert.Contains(t, all, "Example Holdings", "the kept block was sent, redacted")
	assert.False(t, kept.Translatable, "the kept block is still owed no translation")
}

// runStep runs one tool over parts and returns what it emits.
func runStep(t *testing.T, step tool.Tool, parts []*model.Part) []*model.Part {
	t.Helper()
	in := make(chan *model.Part, len(parts))
	out := make(chan *model.Part, len(parts)+4)
	for _, p := range parts {
		in <- p
	}
	close(in)
	require.NoError(t, step.Process(t.Context(), in, out))
	close(out)
	var got []*model.Part
	for p := range out {
		got = append(got, p)
	}
	return got
}
