package tools_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/neokapi/neokapi/core/ai/ner"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/schema"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAIEntityExtractSchema_ProducesEntityOverlay locks the NER tool's declared
// output: it produces the source-side entity overlay that redact consumes, so an
// entity-extract → redact flow satisfies redact's required entity input.
func TestAIEntityExtractSchema_ProducesEntityOverlay(t *testing.T) {
	s := tools.AIEntityExtractSchema()
	require.NotNil(t, s.ToolMeta)
	var hasEntity bool
	for _, p := range s.ToolMeta.Produces {
		if p.Type == string(model.OverlayEntity) && p.Side == model.SideSource {
			hasEntity = true
		}
	}
	assert.True(t, hasEntity, "entity-extract must declare it produces the source entity overlay")
}

// mockNERProvider implements ner.Provider for testing.
type mockNERProvider struct {
	entities map[string][]ner.DetectedEntity // keyed by text prefix
}

func (m *mockNERProvider) Name() string                       { return "mock-ner" }
func (m *mockNERProvider) Close() error                       { return nil }
func (m *mockNERProvider) SupportedLocales() []model.LocaleID { return nil }

func (m *mockNERProvider) DetectEntities(_ context.Context, req ner.Request) (*ner.Response, error) {
	if m.entities != nil {
		for prefix, ents := range m.entities {
			if len(req.Text) >= len(prefix) && req.Text[:len(prefix)] == prefix {
				return &ner.Response{Entities: ents}, nil
			}
		}
	}
	return &ner.Response{}, nil
}

func (m *mockNERProvider) DetectEntitiesBatch(ctx context.Context, reqs []ner.Request) ([]ner.Response, error) {
	results := make([]ner.Response, len(reqs))
	for i, req := range reqs {
		resp, err := m.DetectEntities(ctx, req)
		if err != nil {
			return nil, err
		}
		results[i] = *resp
	}
	return results, nil
}

// extractionResponse builds a mock LLM extraction response JSON.
func extractionResponse(blocks []extractionBlock) string {
	result := struct {
		Blocks []extractionBlock `json:"blocks"`
	}{Blocks: blocks}
	b, _ := json.Marshal(result)
	return string(b)
}

type extractionBlock struct {
	BlockID        string              `json:"block_id"`
	Entities       []extractionEntity  `json:"entities"`
	TermCandidates []extractionTermCan `json:"term_candidates"`
}

type extractionEntity struct {
	Text       string  `json:"text"`
	Type       string  `json:"type"`
	DNT        bool    `json:"dnt"`
	Offset     int     `json:"offset"`
	Length     int     `json:"length"`
	Confidence float64 `json:"confidence"`
}

type extractionTermCan struct {
	Text            string  `json:"text"`
	Definition      string  `json:"definition"`
	Category        string  `json:"category"`
	Translatability string  `json:"translatability"`
	Confidence      float64 `json:"confidence"`
	Offset          int     `json:"offset"`
	Length          int     `json:"length"`
}

func TestAIEntityExtractTool_LLMOnly(t *testing.T) {
	mock := aiprovider.NewMockProvider()
	mock.ChatStructuredFunc = func(_ context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		assert.Equal(t, "extraction_result", schema.Name)
		return &aiprovider.ChatResponse{
			Content: extractionResponse([]extractionBlock{
				{
					BlockID: "tu1",
					Entities: []extractionEntity{
						{Text: "John Smith", Type: "person", DNT: true, Offset: 0, Length: 10, Confidence: 0.95},
					},
					TermCandidates: []extractionTermCan{
						{Text: "Dashboard", Definition: "Main overview screen", Category: "ui", Translatability: "consistent", Confidence: 0.88, Offset: 20, Length: 9},
					},
				},
			}),
			Model: "test",
		}, nil
	}

	tool := tools.NewAIEntityExtractTool(mock, nil, tools.AIEntityExtractConfig{
		Locale: "en-US",
	})

	ctx := t.Context()
	in := make(chan *model.Part, 1)
	out := make(chan *model.Part, 1)

	block := model.NewBlock("tu1", "John Smith uses the Dashboard daily")
	in <- &model.Part{Type: model.PartBlock, Resource: block}
	close(in)

	err := tool.Process(ctx, in, out)
	require.NoError(t, err)

	result := <-out
	resultBlock := result.Resource.(*model.Block)

	// Check entity annotation.
	entitySpan := resultBlock.OverlaySpan(model.OverlayEntity, "entity:0")
	require.NotNil(t, entitySpan, "should have entity:0 span")
	entity := entitySpan.Value.(*model.EntityAnnotation)
	assert.Equal(t, "John Smith", entity.Text)
	assert.Equal(t, model.EntityPerson, entity.Type)
	assert.True(t, entity.DNT)
	assert.Equal(t, model.ExtractionSourceLLM, entity.Source)

	// Check term candidate annotation.
	tcSpan := resultBlock.OverlaySpan(model.OverlayTermCandidate, "term-candidate:0")
	require.NotNil(t, tcSpan, "should have term-candidate:0 span")
	tc := tcSpan.Value.(*model.TermCandidateAnnotation)
	assert.Equal(t, "Dashboard", tc.Text)
	assert.Equal(t, "Main overview screen", tc.Definition)
	assert.Equal(t, model.TermCategoryUI, tc.Category)
	assert.Equal(t, model.TranslatabilityConsistent, tc.Translatability)
	assert.Equal(t, model.CandidateStatusPending, tc.Status)
	assert.Equal(t, model.ExtractionSourceLLM, tc.Source)
}

func TestAIEntityExtractTool_WithNER(t *testing.T) {
	nerProv := &mockNERProvider{
		entities: map[string][]ner.DetectedEntity{
			"John": {
				{Text: "John Smith", Type: model.EntityPerson, Confidence: 0.95, Offset: 0, Length: 10},
				{Text: "March 15", Type: model.EntityDate, Confidence: 0.99, Offset: 25, Length: 8},
			},
		},
	}

	mock := aiprovider.NewMockProvider()
	mock.ChatStructuredFunc = func(_ context.Context, _ []aiprovider.Message, _ aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		return &aiprovider.ChatResponse{
			Content: extractionResponse([]extractionBlock{
				{
					BlockID: "tu1",
					Entities: []extractionEntity{
						// LLM also finds John Smith: prefer the LLM classification.
						{Text: "John Smith", Type: "person", DNT: true, Offset: 0, Length: 10, Confidence: 0.97},
					},
					TermCandidates: []extractionTermCan{
						{Text: "Sprint", Definition: "Agile iteration", Category: "technical", Translatability: "consistent", Confidence: 0.85, Offset: 40, Length: 6},
					},
				},
			}),
			Model: "test",
		}, nil
	}

	tool := tools.NewAIEntityExtractTool(mock, nerProv, tools.AIEntityExtractConfig{
		Locale: "en-US",
	})

	ctx := t.Context()
	in := make(chan *model.Part, 1)
	out := make(chan *model.Part, 1)

	block := model.NewBlock("tu1", "John Smith ordered on March 15 during Sprint 5")
	in <- &model.Part{Type: model.PartBlock, Resource: block}
	close(in)

	err := tool.Process(ctx, in, out)
	require.NoError(t, err)

	result := <-out
	resultBlock := result.Resource.(*model.Block)

	// entity:0 should be LLM's "John Smith" (preferred over NER for same position).
	span0 := resultBlock.OverlaySpan(model.OverlayEntity, "entity:0")
	require.NotNil(t, span0)
	entityAnn0, _ := span0.Value.(*model.EntityAnnotation)
	assert.Equal(t, "John Smith", entityAnn0.Text)
	assert.Equal(t, model.ExtractionSourceLLM, entityAnn0.Source)

	// entity:1 should be NER's "March 15" (not in LLM result, so NER fills in).
	span1 := resultBlock.OverlaySpan(model.OverlayEntity, "entity:1")
	require.NotNil(t, span1)
	entityAnn1, _ := span1.Value.(*model.EntityAnnotation)
	assert.Equal(t, "March 15", entityAnn1.Text)
	assert.Equal(t, model.EntityDate, entityAnn1.Type)
	assert.Equal(t, model.ExtractionSourceNER, entityAnn1.Source)

	// Term candidate should be present.
	tcSpan := resultBlock.OverlaySpan(model.OverlayTermCandidate, "term-candidate:0")
	require.NotNil(t, tcSpan)
	termAnn, _ := tcSpan.Value.(*model.TermCandidateAnnotation)
	assert.Equal(t, "Sprint", termAnn.Text)
}

func TestAIEntityExtractTool_SkipsKnownTerms(t *testing.T) {
	mock := aiprovider.NewMockProvider()
	mock.ChatStructuredFunc = func(_ context.Context, _ []aiprovider.Message, _ aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		return &aiprovider.ChatResponse{
			Content: extractionResponse([]extractionBlock{
				{
					BlockID:  "tu1",
					Entities: []extractionEntity{},
					TermCandidates: []extractionTermCan{
						{Text: "Dashboard", Definition: "Known term", Category: "ui", Translatability: "consistent", Confidence: 0.9, Offset: 0, Length: 9},
						{Text: "Workflow", Definition: "New term", Category: "technical", Translatability: "consistent", Confidence: 0.85, Offset: 15, Length: 8},
					},
				},
			}),
			Model: "test",
		}, nil
	}

	tool := tools.NewAIEntityExtractTool(mock, nil, tools.AIEntityExtractConfig{
		Locale:     "en-US",
		KnownTerms: []string{"Dashboard"}, // Already in terms.
	})

	ctx := t.Context()
	in := make(chan *model.Part, 1)
	out := make(chan *model.Part, 1)

	block := model.NewBlock("tu1", "Dashboard and Workflow settings")
	in <- &model.Part{Type: model.PartBlock, Resource: block}
	close(in)

	err := tool.Process(ctx, in, out)
	require.NoError(t, err)

	result := <-out
	resultBlock := result.Resource.(*model.Block)

	// Only "Workflow" should be a candidate (Dashboard is known).
	tcSpan := resultBlock.OverlaySpan(model.OverlayTermCandidate, "term-candidate:0")
	require.NotNil(t, tcSpan)
	tc, _ := tcSpan.Value.(*model.TermCandidateAnnotation)
	assert.Equal(t, "Workflow", tc.Text, "Dashboard should be filtered, leaving only Workflow")
}

func TestAIEntityExtractTool_SkipsEmptyBlocks(t *testing.T) {
	mock := aiprovider.NewMockProvider()

	tool := tools.NewAIEntityExtractTool(mock, nil, tools.AIEntityExtractConfig{
		Locale: "en-US",
	})

	ctx := t.Context()
	in := make(chan *model.Part, 2)
	out := make(chan *model.Part, 2)

	in <- &model.Part{Type: model.PartBlock, Resource: model.NewBlock("tu1", "")}
	in <- &model.Part{Type: model.PartBlock, Resource: model.NewBlock("tu2", "   ")}
	close(in)

	err := tool.Process(ctx, in, out)
	require.NoError(t, err)

	// Both blocks should pass through without LLM calls.
	<-out
	<-out
	assert.Empty(t, mock.ChatStructuredCalls)
}

func TestAIEntityExtractTool_PassesThroughNonBlocks(t *testing.T) {
	mock := aiprovider.NewMockProvider()
	mock.ChatStructuredFunc = func(_ context.Context, _ []aiprovider.Message, _ aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		return &aiprovider.ChatResponse{
			Content: extractionResponse([]extractionBlock{{BlockID: "tu1", Entities: []extractionEntity{}, TermCandidates: []extractionTermCan{}}}),
			Model:   "test",
		}, nil
	}

	tool := tools.NewAIEntityExtractTool(mock, nil, tools.AIEntityExtractConfig{
		Locale: "en-US",
	})

	ctx := t.Context()
	in := make(chan *model.Part, 5)
	out := make(chan *model.Part, 5)

	layer := &model.Layer{ID: "doc1", Format: "test"}
	in <- &model.Part{Type: model.PartLayerStart, Resource: layer}
	in <- &model.Part{Type: model.PartBlock, Resource: model.NewBlock("tu1", "Hello")}
	in <- &model.Part{Type: model.PartData, Resource: &model.Data{ID: "d1"}}
	in <- &model.Part{Type: model.PartLayerEnd, Resource: layer}
	close(in)

	err := tool.Process(ctx, in, out)
	require.NoError(t, err)
	close(out)

	var parts []*model.Part
	for p := range out {
		parts = append(parts, p)
	}
	assert.Len(t, parts, 4)
	assert.Equal(t, model.PartLayerStart, parts[0].Type)
	assert.Equal(t, model.PartBlock, parts[1].Type)
	assert.Equal(t, model.PartData, parts[2].Type)
	assert.Equal(t, model.PartLayerEnd, parts[3].Type)
}

func TestAIEntityExtractTool_BatchMode(t *testing.T) {
	mock := aiprovider.NewMockProvider()
	mock.ChatStructuredFunc = func(_ context.Context, _ []aiprovider.Message, _ aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		return &aiprovider.ChatResponse{
			Content: extractionResponse([]extractionBlock{
				{BlockID: "tu1", Entities: []extractionEntity{{Text: "Alice", Type: "person", DNT: true, Offset: 0, Length: 5, Confidence: 0.9}}, TermCandidates: []extractionTermCan{}},
				{BlockID: "tu2", Entities: []extractionEntity{}, TermCandidates: []extractionTermCan{{Text: "API", Definition: "Application Programming Interface", Category: "technical", Translatability: "dnt", Confidence: 0.95, Offset: 4, Length: 3}}},
				{BlockID: "tu3", Entities: []extractionEntity{}, TermCandidates: []extractionTermCan{}},
			}),
			Model: "test",
		}, nil
	}

	tool := tools.NewAIEntityExtractTool(mock, nil, tools.AIEntityExtractConfig{
		Locale:      "en-US",
		BatchSize:   10,
		Concurrency: 2,
	})

	ctx := t.Context()
	in := make(chan *model.Part, 5)
	out := make(chan *model.Part, 5)

	in <- &model.Part{Type: model.PartBlock, Resource: model.NewBlock("tu1", "Alice said hello")}
	in <- &model.Part{Type: model.PartBlock, Resource: model.NewBlock("tu2", "The API is fast")}
	in <- &model.Part{Type: model.PartBlock, Resource: model.NewBlock("tu3", "No entities here")}
	close(in)

	err := tool.Process(ctx, in, out)
	require.NoError(t, err)
	close(out)

	var parts []*model.Part
	for p := range out {
		parts = append(parts, p)
	}
	require.Len(t, parts, 3)

	// One ChatStructured call for the batch.
	assert.Len(t, mock.ChatStructuredCalls, 1)

	// Block 1: entity.
	b1 := parts[0].Resource.(*model.Block)
	assert.NotNil(t, b1.OverlaySpan(model.OverlayEntity, "entity:0"))

	// Block 2: term candidate.
	b2 := parts[1].Resource.(*model.Block)
	assert.NotNil(t, b2.OverlaySpan(model.OverlayTermCandidate, "term-candidate:0"))
}

// TestAIEntityExtract_NEREngine exercises `engine: ner`: extraction runs on
// the registered local NER provider only (no LLM is constructed or called)
// and the contract drops credentials, the API call, and remote egress.
func TestAIEntityExtract_NEREngine(t *testing.T) {
	t.Run("uses the local provider with no LLM", func(t *testing.T) {
		ner.SetLocalProvider(&mockNERProvider{
			entities: map[string][]ner.DetectedEntity{
				"Meet": {{
					Text: "Jane Doe", Type: model.EntityType(model.EntityPrefix + "person"),
					Confidence: 0.9, Offset: 5, Length: 8,
				}},
			},
		})
		defer ner.SetLocalProvider(nil)

		tl, err := tools.NewAIEntityExtractFromConfig(map[string]any{"engine": "ner"}, "")
		require.NoError(t, err)

		block := model.NewBlock("b1", "Meet Jane Doe")
		block.Translatable = true
		part := &model.Part{Type: model.PartBlock, Resource: block}
		_, err = tl.(*tools.AIEntityExtractTool).Apply(part)
		require.NoError(t, err)

		spans := block.OverlayOf(model.OverlayEntity)
		require.NotNil(t, spans, "entity overlay attached from the local model")
		require.Len(t, spans.Spans, 1)
		ea, ok := spans.Spans[0].Value.(*model.EntityAnnotation)
		require.True(t, ok)
		assert.Equal(t, "Jane Doe", ea.Text)
	})

	t.Run("errors actionably without a local provider", func(t *testing.T) {
		ner.SetLocalProvider(nil)
		_, err := tools.NewAIEntityExtractFromConfig(map[string]any{"engine": "ner"}, "")
		require.ErrorContains(t, err, "local NER model")
	})

	t.Run("contract drops credentials, api-call and remote egress", func(t *testing.T) {
		base := registry.ToolInfo{
			Name:        "entity-extract",
			Requires:    []string{schema.RequiresCredentials},
			SideEffects: []schema.SideEffect{schema.SideEffectAPICall, schema.SideEffectRemoteSourceEgress},
		}
		resolved := tools.ResolveEntityExtractContract(map[string]any{"engine": "ner"}, base)
		assert.Empty(t, resolved.Requires)
		assert.Empty(t, resolved.SideEffects)
		// Other engines keep the static contract (cloud default).
		llm := tools.ResolveEntityExtractContract(map[string]any{}, base)
		assert.Equal(t, base.Requires, llm.Requires)
		assert.Equal(t, base.SideEffects, llm.SideEffects)
	})
}

// An extraction reads a sentence a person has marked, or reads one it has read
// before. The marks a person made stay as they are, and its own new marks take
// the place of its old ones.
func TestAIEntityExtractTool_KeepsTheMarksPeopleMade(t *testing.T) {
	mock := aiprovider.NewMockProvider()
	mock.ChatStructuredFunc = func(context.Context, []aiprovider.Message, aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		return &aiprovider.ChatResponse{Model: "test", Content: extractionResponse([]extractionBlock{{
			BlockID: "tu1",
			Entities: []extractionEntity{
				{Text: "John Smith", Type: "person", Offset: 0, Length: 10, Confidence: 0.95},
				{Text: "Dashboard", Type: "other", Offset: 20, Length: 9, Confidence: 0.6},
			},
			TermCandidates: []extractionTermCan{
				{Text: "daily", Category: "ui", Translatability: "consistent", Offset: 30, Length: 5},
			},
		}})}, nil
	}
	block := model.NewBlock("tu1", "John Smith uses the Dashboard daily")
	runs := block.SourceRuns()
	marked := model.Span{ID: "entity:0", Range: model.RangeAnchor(runs, 20, 29),
		Value: &model.EntityAnnotation{Text: "Dashboard", Type: model.EntityProduct, DNT: true, Source: model.ExtractionSourceManual}}
	block.AddOverlaySpan(model.OverlayEntity, marked)
	block.AddOverlaySpan(model.OverlayEntity, model.Span{ID: "entity:1", Range: model.RangeAnchor(runs, 11, 15),
		Value: &model.EntityAnnotation{Text: "uses", Type: model.EntityOther, Source: model.ExtractionSourceLLM}})
	candidate := model.Span{ID: "term-candidate:0", Range: model.RangeAnchor(runs, 11, 15),
		Value: &model.TermCandidateAnnotation{Text: "uses", Source: model.ExtractionSourceManual}}
	block.AddOverlaySpan(model.OverlayTermCandidate, candidate)

	in, out := make(chan *model.Part, 1), make(chan *model.Part, 1)
	in <- &model.Part{Type: model.PartBlock, Resource: block}
	close(in)
	require.NoError(t, tools.NewAIEntityExtractTool(mock, nil, tools.AIEntityExtractConfig{Locale: "en-US"}).Process(t.Context(), in, out))
	got := (<-out).Resource.(*model.Block)

	entities := got.OverlayOf(model.OverlayEntity).Spans
	require.Len(t, entities, 2, "one mark for each name")
	assert.Equal(t, marked, *got.OverlaySpan(model.OverlayEntity, "entity:0"), "the mark a person made")
	assert.Equal(t, "John Smith", entities[1].Value.(*model.EntityAnnotation).Text)
	assert.NotEqual(t, entities[0].ID, entities[1].ID)

	candidates := got.OverlayOf(model.OverlayTermCandidate).Spans
	require.Len(t, candidates, 2)
	assert.Equal(t, candidate, candidates[0])
	assert.Equal(t, "daily", candidates[1].Value.(*model.TermCandidateAnnotation).Text)
	assert.NotEqual(t, candidates[0].ID, candidates[1].ID)
}

// Models count badly, so an entity is anchored at the words it names. One whose
// words the text does not write, at offsets it does not have, is anchored to all
// of the text. A term candidate like that is left out.
func TestAIEntityExtractTool_AnchorsAnEntityAtItsWords(t *testing.T) {
	token := model.Run{Ph: &model.PlaceholderRun{ID: "rdx1", Type: redaction.PlaceholderType("org"), Disp: "[REDACTED:Org]"}}
	for name, tc := range map[string]struct {
		runs           []model.Run
		text           string
		offset, length int
		want           string
	}{
		"where it says":           {[]model.Run{model.TextR("Ask Ann or Ann")}, "Ann", 11, 3, "Ann"},
		"at another place":        {[]model.Run{model.TextR("Annette asks Ann")}, "Ann", 0, 3, "Ann"},
		"outside the text":        {[]model.Run{model.TextR("Zoë asks Ann")}, "Ann", 90, 3, "Ann"},
		"over a line break":       {[]model.Run{model.TextR("Ask Ann\nBell")}, "Ann Bell", 90, 8, "Ann\nBell"},
		"on a token, not at it":   {[]model.Run{token, model.TextR(" asks Ann")}, "Ann", 2, 3, "Ann"},
		"a token":                 {[]model.Run{token, model.TextR(" asks Ann")}, "[REDACTED:Org]", 0, 14, ""},
		"nowhere, outside":        {[]model.Run{model.TextR("Ask A. Bell")}, "Ann Bell", 90, 8, "Ask A. Bell"},
		"nowhere, on a token":     {[]model.Run{token, model.TextR(" asks A. Bell")}, "Ann Bell", 0, 8, " asks A. Bell"},
		"nowhere, in the text":    {[]model.Run{model.TextR("Ask A. Bell")}, "Ann Bell", 4, 7, "A. Bell"},
		"no words, no such place": {[]model.Run{model.TextR("Ask A. Bell")}, " ", 90, 8, ""},
	} {
		t.Run(name, func(t *testing.T) {
			mock := aiprovider.NewMockProvider()
			mock.ChatStructuredFunc = func(context.Context, []aiprovider.Message, aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
				return &aiprovider.ChatResponse{Content: extractionResponse([]extractionBlock{{
					BlockID:        "tu1",
					Entities:       []extractionEntity{{Text: tc.text, Type: "person", Offset: tc.offset, Length: tc.length}},
					TermCandidates: []extractionTermCan{{Text: "Ann of nowhere", Category: "general", Offset: 90, Length: 3}},
				}})}, nil
			}
			block := model.NewBlock("tu1", "")
			block.SetSourceRuns(tc.runs)
			in, out := make(chan *model.Part, 1), make(chan *model.Part, 1)
			in <- &model.Part{Type: model.PartBlock, Resource: block}
			close(in)
			require.NoError(t, tools.NewAIEntityExtractTool(mock, nil, tools.AIEntityExtractConfig{Locale: "en"}).Process(t.Context(), in, out))
			got := (<-out).Resource.(*model.Block)
			assert.Nil(t, got.OverlayOf(model.OverlayTermCandidate), "no candidate the text does not write")
			span := got.OverlaySpan(model.OverlayEntity, "entity:0")
			if tc.want == "" {
				assert.Nil(t, span)
				return
			}
			require.NotNil(t, span)
			start, end := span.Range.ByteSpan(tc.runs)
			assert.Equal(t, tc.want, model.RunsText(tc.runs)[start:end])
		})
	}
}
