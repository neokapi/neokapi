package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"unicode"

	"github.com/neokapi/neokapi/core/ai/prompt"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/segment"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// llmSegmenter is the "llm" segmentation engine: it asks an LLM to split a
// block's masked text into coherent semantic chunks suitable for translation,
// then aligns those chunks back to rune-offset breaks for the overlay model
// (AD-002). It is registered under the name "llm" and produces the
// [segment.LayerLLMChunk] layer.
//
// All model access goes through the [aiprovider.LLMProvider] interface so tests
// drive it with the mock provider — there are no direct network calls here.
type llmSegmenter struct {
	provider      aiprovider.LLMProvider
	language      string // optional locale override from cfg.Language
	instruction   string // optional chunking instruction from cfg.Instruction
	maxChunkRunes int    // soft size hint; 0 = no hint
	mask          segment.MaskOptions
}

// LLMParams is the LLM engine's own configuration. APIKey and BaseURL are
// resolved at runtime from Credential by the host and are not form fields:
// they are decoded from the params map the host hands in, and kept off the
// generated schema so nothing offers them for authoring.
type LLMParams struct {
	Provider      string `json:"provider,omitempty"      schema:"title=Provider,description=AI provider id (anthropic, openai, gemini, …),order=10"`
	Model         string `json:"model,omitempty"         schema:"title=Model,description=Model name,order=20"`
	Credential    string `json:"credential,omitempty"    schema:"title=Credential,description=Stored credential name,widget=credential-picker,order=30"`
	Instruction   string `json:"instruction,omitempty"   schema:"title=Chunking Instruction,description=Optional guidance for how to chunk,widget=textarea,order=40"`
	MaxChunkRunes int    `json:"max_chunk_runes,omitempty" schema:"title=Max Chunk Size,description=Soft upper bound on chunk size in characters (0 = model default),min=0,order=50"`

	// Resolved at runtime by the host, not exposed as form fields. They carry
	// their real JSON names because schema.ApplyConfig decodes the params map
	// through JSON: under `json:"-"` the host's resolved key and endpoint were
	// dropped on the way in and the engine called the vendor's public endpoint
	// with no credential.
	APIKey  string `json:"api_key,omitempty"  schema:"-"`
	BaseURL string `json:"base_url,omitempty" schema:"-"`
}

// init wires the LLM engine into the global segment registry, mirroring the
// aiprovider/mtprovider init-time registration pattern.
func init() {
	segment.Register(segment.EngineDescriptor{
		Name:        "llm",
		Label:       "LLM (semantic chunks)",
		Description: "Semantic chunking via an AI provider: produces meaning-based chunks rather than sentence boundaries.",
		Order:       30,
		Schema:      schema.FromStruct(&LLMParams{}, schema.ToolMeta{ID: "segment-engine-llm"}),
		Requires:    []string{schema.RequiresCredentials},
		SideEffects: func(params map[string]any) []schema.SideEffect {
			return ResolveAIEgressContract(params, registry.ToolInfo{
				SideEffects: []schema.SideEffect{schema.SideEffectAPICall, schema.SideEffectRemoteSourceEgress},
			}).SideEffects
		},
		Handles: []string{ProviderKey, ObserverKey},
		New: func(base segment.BaseConfig, params map[string]any) (segment.Segmenter, error) {
			// The tool keeps params, so the handles come out of a copy.
			params = maps.Clone(params)
			injected := TakeInjected(params)
			p := &LLMParams{}
			if err := schema.ApplyConfig(params, p); err != nil {
				return nil, fmt.Errorf("segment llm config: %w", err)
			}
			return newLLMSegmenter(base, p, injected)
		},
	})
}

// newLLMSegmenter builds the LLM engine from the shared base options and LLM
// [LLMParams]. The provider id defaults to the same default as translate
// (anthropic) when Provider is empty and the host injected none. Credential
// resolution (keychain → APIKey) is the integrator's responsibility; this
// constructor only consumes the resolved APIKey / Provider / Model / BaseURL
// fields.
func newLLMSegmenter(base segment.BaseConfig, p *LLMParams, injected Injected) (segment.Segmenter, error) {
	if p == nil {
		p = &LLMParams{}
	}
	prov, err := providerFor(injected, p.Provider, aiprovider.Config{
		APIKey:  p.APIKey,
		BaseURL: p.BaseURL,
		Model:   p.Model,
	})
	if err != nil {
		return nil, fmt.Errorf("segment llm: %w", err)
	}
	if prov == nil {
		return nil, fmt.Errorf("segment llm: no provider for %q", p.Provider)
	}
	return &llmSegmenter{
		provider:      aiprovider.Redacting(prov),
		language:      base.Language,
		instruction:   p.Instruction,
		maxChunkRunes: p.MaxChunkRunes,
		mask:          base.Mask,
	}, nil
}

// Layer reports the overlay layer this engine produces.
func (s *llmSegmenter) Layer() string { return segment.LayerLLMChunk }

// chunkSchema constrains the structured response to {"chunks": ["...", ...]}.
func chunkSchema() aiprovider.JSONSchema {
	return aiprovider.JSONSchema{
		Name:        "semantic_chunks",
		Description: "Ordered, contiguous slices of the input text",
		Strict:      true,
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"chunks": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string"},
				},
			},
			"required":             []string{"chunks"},
			"additionalProperties": false,
		},
	}
}

// chunkResult is the JSON structure returned by the structured chat call.
type chunkResult struct {
	Chunks []string `json:"chunks"`
}

// Segment splits runs into LLM-derived semantic chunks and returns run-anchored
// spans. A failed call to the model is an error. An answer that cannot be used
// (malformed JSON, or chunks that cannot be aligned to the source) gives nil,
// which leaves the block whole.
func (s *llmSegmenter) Segment(ctx context.Context, runs []model.Run, loc model.LocaleID) ([]model.Span, error) {
	fl := segment.Flatten(runs, s.mask)
	txt := fl.Text()
	if strings.TrimSpace(txt) == "" {
		return nil, nil
	}

	lang := s.language
	if lang == "" {
		lang = string(loc)
	}

	turns := prompt.Segment{
		Language:      lang,
		MaxChunkRunes: s.maxChunkRunes,
		Instruction:   s.instruction,
	}.Turns(txt)

	ctx = prompt.WithID(ctx, prompt.IDSegment)
	resp, err := s.provider.ChatStructured(ctx, aiprovider.MessagesFromTurns(turns), chunkSchema())
	if err != nil {
		return nil, fmt.Errorf("llm segmentation: %w", err)
	}
	if resp == nil {
		return nil, errors.New("llm segmentation: the model returned no result")
	}

	var result chunkResult
	if err := json.Unmarshal([]byte(resp.Content), &result); err != nil {
		return nil, nil
	}
	if len(result.Chunks) < 2 {
		// Zero or one chunk means "no interior boundary" — whole block.
		return nil, nil
	}

	breaks := alignChunks([]rune(txt), result.Chunks)
	if breaks == nil {
		// Alignment failed; degrade to whole-block rather than guess.
		return nil, nil
	}
	return fl.Spans(breaks), nil
}

// alignChunks converts an ordered chunk list into strictly-increasing interior
// break offsets (rune indices into txt, each the position at which a new chunk
// begins). It walks txt once and greedily matches each chunk's whitespace-
// normalized content, tolerating whitespace differences and small model drift
// by scanning forward a bounded window.
//
// It returns the interior breaks (the boundary at the end of each chunk except
// the last). On failure — a chunk that cannot be located, or boundaries that do
// not advance — it returns nil so the caller can degrade to whole-block.
func alignChunks(txt []rune, chunks []string) []int {
	n := len(txt)
	breaks := make([]int, 0, len(chunks))
	cursor := 0 // first rune of txt not yet consumed by a previous chunk

	for ci, chunk := range chunks {
		chunkRunes := normalizeWS([]rune(chunk))
		if len(chunkRunes) == 0 {
			// An empty chunk carries no boundary; skip it without advancing.
			continue
		}

		// Skip leading whitespace in txt before matching the chunk content.
		start := cursor
		for start < n && unicode.IsSpace(txt[start]) {
			start++
		}
		if start >= n {
			return nil
		}

		end, ok := matchChunk(txt, start, chunkRunes)
		if !ok {
			return nil
		}

		// The boundary sits at the end of this chunk's matched content. For the
		// last chunk there is no interior break.
		if ci < len(chunks)-1 {
			if end <= cursor || end >= n {
				return nil
			}
			breaks = append(breaks, end)
		}
		cursor = end
	}

	if len(breaks) == 0 {
		return nil
	}
	return breaks
}

// matchChunk tries to match the whitespace-normalized chunk content against
// txt starting at or shortly after `start`, returning the exclusive rune offset
// just past the matched content. It scans forward a bounded window to tolerate
// minor model drift (e.g. a chunk that begins a few runes later than expected).
func matchChunk(txt []rune, start int, chunk []rune) (int, bool) {
	const window = 8 // how many starting positions to try when drifting
	n := len(txt)
	for off := 0; off <= window && start+off < n; off++ {
		if end, ok := matchAt(txt, start+off, chunk); ok {
			return end, true
		}
		// Only drift across whitespace; never skip real content silently.
		if !unicode.IsSpace(txt[start+off]) {
			break
		}
	}
	return 0, false
}

// matchAt compares the whitespace-normalized chunk against txt from position p,
// consuming runs of whitespace flexibly (any run of whitespace in either side
// matches any run of whitespace in the other). Returns the exclusive end offset
// in txt on a full match.
func matchAt(txt []rune, p int, chunk []rune) (int, bool) {
	ti, ci := p, 0
	n := len(txt)
	for ci < len(chunk) {
		if unicode.IsSpace(chunk[ci]) {
			// Normalized chunk uses single spaces; match >=1 space in txt.
			if ti >= n || !unicode.IsSpace(txt[ti]) {
				return 0, false
			}
			for ti < n && unicode.IsSpace(txt[ti]) {
				ti++
			}
			ci++ // skip the single normalized space
			continue
		}
		if ti >= n || txt[ti] != chunk[ci] {
			return 0, false
		}
		ti++
		ci++
	}
	return ti, true
}

// normalizeWS collapses every run of whitespace to a single space and trims
// leading/trailing whitespace, so chunk content compares equal regardless of
// the model's whitespace rendering.
func normalizeWS(rs []rune) []rune {
	out := make([]rune, 0, len(rs))
	prevSpace := false
	for _, r := range rs {
		if unicode.IsSpace(r) {
			if !prevSpace {
				out = append(out, ' ')
				prevSpace = true
			}
			continue
		}
		out = append(out, r)
		prevSpace = false
	}
	// Trim leading/trailing single space.
	if len(out) > 0 && out[0] == ' ' {
		out = out[1:]
	}
	if len(out) > 0 && out[len(out)-1] == ' ' {
		out = out[:len(out)-1]
	}
	return out
}
