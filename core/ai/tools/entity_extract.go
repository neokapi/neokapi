package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/ai/ner"
	"github.com/neokapi/neokapi/core/ai/prompt"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/tool"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// AIEntityExtractTool extracts named entities and term candidates from Blocks
// using an LLM provider (via ChatStructured) and an optional NER provider for
// fast entity detection. Follows the hybrid extraction approach from Bowrain AD-015.
type AIEntityExtractTool struct {
	tool.BaseTool
	usageAccumulator
	llm         aiprovider.LLMProvider
	nerProvider ner.Provider // optional; nil means LLM-only
	locale      model.LocaleID
	knownTerms  map[string]bool // terms already in terms (skip during extraction)
	batchSize   int
	concurrency int
	unread      unreadTexts
}

// unreadTexts counts the texts an extractor was given and did not look at, by
// what went wrong. Its zero value is ready to use, from several goroutines.
type unreadTexts struct {
	mu sync.Mutex
	by []unreadCount
}

type unreadCount struct {
	why   string
	first error // the first error of this kind, or nil
	texts int
}

func (u *unreadTexts) add(why string, err error, texts int) {
	if texts == 0 {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	i := slices.IndexFunc(u.by, func(c unreadCount) bool { return c.why == why })
	if i < 0 {
		i, u.by = len(u.by), append(u.by, unreadCount{why: why, first: err})
	}
	u.by[i].texts += texts
}

// NotRead returns a line for each reason why the run did not look for names in
// some of its texts.
func (t *AIEntityExtractTool) NotRead() []string {
	t.unread.mu.Lock()
	defer t.unread.mu.Unlock()
	var lines []string
	for _, c := range t.unread.by {
		blocks, it := "1 block", "it"
		if c.texts > 1 {
			blocks, it = fmt.Sprintf("%d blocks", c.texts), "them"
		}
		line := fmt.Sprintf("entity-extract did not look for names in %s: %s", blocks, c.why)
		if c.why == unansweredByModel || c.why == unansweredByFinder {
			line += " for " + it
		}
		if c.first != nil {
			line += ": " + c.first.Error()
		}
		lines = append(lines, line)
	}
	return lines
}

// What can go wrong with an extractor, as NotRead writes it.
const (
	unansweredByModel  = "the model returned no result"
	unansweredByFinder = "the recognizer returned no result"
	failedFinder       = "the recognizer failed"
	partlyRead         = "the recognizer did not read the whole text"
)

// Extraction engines for AIEntityExtractConfig.Engine.
const (
	// EngineLLM extracts with the configured LLM provider (the default).
	EngineLLM = "llm"
	// EngineNER extracts with the local on-device NER model only: no LLM
	// call, no credentials, and no content leaves the machine. Requires a
	// registered local NER provider (ner.LocalProvider): the browser build's
	// JS-bridged GLiNER model, or a native local-model provider.
	EngineNER = "ner"
	// EngineHybrid runs the local NER model AND the LLM, merging results.
	EngineHybrid = "hybrid"
)

// AIEntityExtractConfig holds configuration for the entity extraction tool.
type AIEntityExtractConfig struct {
	Engine   string `json:"engine,omitempty" schema:"title=Extraction Engine,description=llm (AI provider; default) / ner (local on-device model: nothing leaves the machine) / hybrid (both),enum=llm|ner|hybrid,default=llm"`
	Provider string `json:"provider,omitempty" schema:"title=AI Provider,description=AI provider,default=anthropic,group=provider"`
	APIKey   string `json:"api_key,omitempty" schema:"title=API Key,description=API key for the AI provider,group=provider"`
	// BaseURL is the endpoint the provider is called at, for a self-hosted or
	// proxied deployment. The host resolves it from the credential the key
	// came from and injects it here; a recipe cannot set it, which is why it
	// is off the form (see host/credentials.stripRecipeEndpoint).
	BaseURL     string         `json:"base_url,omitempty" schema:"-"`
	Model       string         `json:"model,omitempty" schema:"title=Model,description=AI model name,group=provider"`
	Locale      model.LocaleID `json:"locale,omitempty" schema:"description=Locale of the source content"`
	KnownTerms  []string       `json:"known_terms,omitempty" schema:"description=Terms to exclude from extraction (already in the terms store)"`                // terms to exclude from extraction (already in terms)
	BatchSize   int            `json:"batch_size,omitempty" schema:"description=Number of blocks per LLM call (0 or 1 = one block per call),default=1,min=1"`   // Blocks per LLM call. 0 or 1 = one block per call.
	Concurrency int            `json:"batch_concurrency,omitempty" schema:"description=Number of concurrent batch calls (0 or 1 = sequential),default=1,min=1"` // Concurrent batch calls. 0 or 1 = sequential.
}

// entityExtractFull is the reflected schema of the whole config, the source of
// the common fields and the LLM member fields.
func entityExtractFull() *schema.ComponentSchema {
	return schema.FromStruct(&AIEntityExtractConfig{}, schema.ToolMeta{
		ID:          "entity-extract",
		Category:    schema.CategoryAnalysis,
		DisplayName: "AI Entity Extract",
		Description: "Detect named entities (people, organizations, products, locations) with an LLM, a local NER model, or both",
		Tags:        []string{"ai-powered"},
		Requires:    []string{schema.RequiresCredentials},
		Cardinality: schema.Monolingual,
		SideEffects: []schema.SideEffect{schema.SideEffectAPICall, schema.SideEffectRemoteSourceEgress},
		// NER annotator: produces the source-side entity and term-candidate
		// overlays a later tool (e.g. redact) consumes. Declaring them lets the
		// data-flow contract satisfy redact's required entity input when the two
		// run in one flow's settle stage (AD-006).
		Produces: []schema.IOPort{
			{Type: string(model.OverlayEntity), Side: model.SideSource},
			{Type: string(model.OverlayTermCandidate), Side: model.SideSource},
		},
	})
}

// entityExtractCommonSchema is the group's shared config: the engine selector
// plus locale and known-terms, common to every engine.
func entityExtractCommonSchema() *schema.ComponentSchema {
	full := entityExtractFull()
	return &schema.ComponentSchema{
		ID:          full.ID,
		Title:       full.Title,
		Description: full.Description,
		Type:        "object",
		ToolMeta:    full.ToolMeta,
		Properties: map[string]schema.PropertySchema{
			"engine":      full.Properties["engine"],
			"locale":      full.Properties["locale"],
			"known_terms": full.Properties["known_terms"],
		},
		Unlisted: full.Unlisted,
		Groups:   []schema.ParameterGroup{{ID: "extract", Label: "Extraction", Fields: []string{"engine", "locale", "known_terms"}}},
	}
}

// entityExtractMembers are the three extraction engines. The LLM provider/batch
// config is shared by the engines that call an LLM (llm and hybrid) via When.
func entityExtractMembers() []registry.ToolGroupMember {
	full := entityExtractFull()
	llmParams := &schema.ComponentSchema{
		Type: "object",
		Properties: map[string]schema.PropertySchema{
			"provider":          full.Properties["provider"],
			"api_key":           full.Properties["api_key"],
			"model":             full.Properties["model"],
			"batch_size":        full.Properties["batch_size"],
			"batch_concurrency": full.Properties["batch_concurrency"],
		},
		Unlisted: full.Unlisted,
		Groups:   []schema.ParameterGroup{{ID: "provider", Label: "Provider", Fields: []string{"provider", "api_key", "model"}}},
	}
	setProviderOptions(llmParams, aiProviderOptions())
	usesLLM := &schema.ConditionExpr{Any: []*schema.ConditionExpr{
		{Field: "engine", Eq: EngineLLM},
		{Field: "engine", Eq: EngineHybrid},
	}}
	return []registry.ToolGroupMember{
		{Name: EngineLLM, Label: "LLM (AI provider)", Description: "Extract with an AI provider.", Schema: llmParams, When: usesLLM},
		{Name: EngineNER, Label: "Local NER (on-device)", Description: "On-device model: no credentials, nothing leaves the machine."},
		{Name: EngineHybrid, Label: "Hybrid (NER + LLM)", Description: "Run the local model and the LLM, merging results."},
	}
}

// entityExtractGroup is the entity-extract tool group: engine members (llm /
// ner / hybrid), llm as the default.
func entityExtractGroup() registry.ToolGroupDef {
	return registry.ToolGroupDef{
		Name:          "entity-extract",
		Discriminator: "engine",
		Default:       EngineLLM,
		Common:        entityExtractCommonSchema(),
		Members:       entityExtractMembers(),
		ConfigFactory: NewAIEntityExtractFromConfig,
		Resolver:      ResolveEntityExtractContract,
	}
}

// AIEntityExtractSchema returns the composed (flat) projection of the group.
func AIEntityExtractSchema() *schema.ComponentSchema {
	return registry.ComposeGroupSchema(entityExtractGroup())
}

// NewAIEntityExtractFromConfig creates an entity-extraction tool from a config
// map, resolving the LLM provider the same way translate does. With
// `engine: ner` no LLM provider is resolved at all: extraction runs on the
// registered local NER model (ner.LocalProvider) and nothing leaves the
// machine; `hybrid` resolves both.
func NewAIEntityExtractFromConfig(config map[string]any, _ string) (tool.Tool, error) {
	injected := TakeInjected(config)
	var cfg AIEntityExtractConfig
	if err := schema.ApplyConfig(config, &cfg); err != nil {
		return nil, fmt.Errorf("entity-extract config: %w", err)
	}

	var nerProvider ner.Provider
	if cfg.Engine == EngineNER || cfg.Engine == EngineHybrid {
		nerProvider = ner.LocalProvider()
		if nerProvider == nil {
			return nil, fmt.Errorf("entity-extract: engine %q needs a local NER model, but none is available in this environment. In the browser load the local NER model first; natively use the default llm engine", cfg.Engine)
		}
	}
	if cfg.Engine == EngineNER {
		return NewAIEntityExtractTool(nil, nerProvider, cfg), nil
	}

	p, err := providerFor(injected, cfg.Provider, aiprovider.Config{APIKey: cfg.APIKey, BaseURL: cfg.BaseURL, Model: cfg.Model})
	if err != nil {
		return nil, err
	}
	return NewAIEntityExtractTool(p, nerProvider, cfg), nil
}

// NewAIEntityExtractTool creates a new entity/term extraction tool.
// The nerProvider parameter is optional: pass nil for LLM-only extraction.
func NewAIEntityExtractTool(llm aiprovider.LLMProvider, nerProvider ner.Provider, cfg AIEntityExtractConfig) *AIEntityExtractTool {
	llm = aiprovider.Redacting(llm)
	known := make(map[string]bool, len(cfg.KnownTerms))
	for _, t := range cfg.KnownTerms {
		known[strings.ToLower(t)] = true
	}
	et := &AIEntityExtractTool{
		llm:         llm,
		nerProvider: nerProvider,
		locale:      cfg.Locale,
		knownTerms:  known,
		batchSize:   cfg.BatchSize,
		concurrency: cfg.Concurrency,
	}
	if et.batchSize < 1 {
		et.batchSize = 1
	}
	if et.concurrency < 1 {
		et.concurrency = 1
	}
	et.ToolName = "entity-extract"
	et.ToolDescription = "Extracts named entities and term candidates using AI/LLM + optional NER"
	// Annotate: extraction reads source and writes only entity/term-candidate
	// annotations. The batched path (Process override) reuses it via NewBlockView.
	et.Annotate = et.annotate
	return et
}

// Process overrides BaseTool.Process to support batch + concurrent extraction.
func (t *AIEntityExtractTool) Process(ctx context.Context, in <-chan *model.Part, out chan<- *model.Part) error {
	if t.batchSize <= 1 && t.concurrency <= 1 {
		return t.BaseTool.Process(ctx, in, out)
	}
	return t.processBatched(ctx, in, out)
}

// ---------------------------------------------------------------------------
// Single-block processing
// ---------------------------------------------------------------------------

func (t *AIEntityExtractTool) annotate(v tool.BlockView) error {
	// A withheld value reads as its visible token; mergeAndAttach anchors
	// what the extractors report back in the runs.
	sourceText := redaction.VisibleForms(v.SourceRuns())
	if strings.TrimSpace(sourceText) == "" {
		return nil
	}

	// Run NER if available.
	var found extracted
	if t.nerProvider != nil {
		resp, err := t.nerProvider.DetectEntities(v.Context(), ner.Request{
			Text:   sourceText,
			Locale: t.locale,
		})
		if err == nil && resp != nil {
			found.recognized(resp, &t.unread)
		} else {
			found.unread = true
			t.unread.add(recognizerFailed(err), err, 1)
		}
	}

	// Run LLM extraction (skipped for the ner engine: t.llm is nil and the
	// local model's entities are the whole result).
	if t.llm != nil {
		answers, err := t.extractWithLLM(v.Context(), []extractionEntry{
			{blockID: v.ID(), text: sourceText},
		})
		if err != nil {
			return fmt.Errorf("entity-extract: %w", err)
		}
		found.llm = answers[0]
	}

	// Merge and attach annotations.
	t.mergeAndAttach(v, found)

	return nil
}

// ---------------------------------------------------------------------------
// Batch + concurrent processing
// ---------------------------------------------------------------------------

type extractionEntry struct {
	index   int
	part    *model.Part
	block   *model.Block
	blockID string
	text    string
}

func (t *AIEntityExtractTool) processBatched(ctx context.Context, in <-chan *model.Part, out chan<- *model.Part) error {
	// 1. Drain input.
	parts, err := tool.ReadAll(ctx, in)
	if err != nil {
		return err
	}

	// 2. Identify blocks with text.
	var entries []extractionEntry
	for i, part := range parts {
		if part.Type != model.PartBlock {
			continue
		}
		block, ok := part.Resource.(*model.Block)
		if !ok {
			continue
		}
		text := redaction.VisibleForms(block.SourceRuns())
		if strings.TrimSpace(text) == "" {
			continue
		}
		entries = append(entries, extractionEntry{
			index: i, part: part, block: block,
			blockID: block.ID, text: text,
		})
	}

	// 3. Run NER batch (if available).
	found := make([]extracted, len(entries))
	if t.nerProvider != nil {
		reqs := make([]ner.Request, len(entries))
		for i, e := range entries {
			reqs[i] = ner.Request{Text: e.text, Locale: t.locale}
		}
		responses, err := t.nerProvider.DetectEntitiesBatch(ctx, reqs)
		// Responses pair with requests by position, so another number of them
		// says of no text what was found in it.
		if err == nil && len(responses) == len(reqs) {
			for i := range responses {
				found[i].recognized(&responses[i], &t.unread)
			}
		} else {
			for i := range found {
				found[i].unread = true
			}
			t.unread.add(recognizerFailed(err), err, len(reqs))
		}
	}

	// 4. Run LLM extraction over batches with bounded concurrency (skipped for
	// the ner engine: t.llm is nil). Each batch writes its own result slot,
	// so no mutex is needed; goBatches returns the first error.
	batches := chunkBlocks(entries, t.batchSize)
	if t.llm != nil {
		if err := goBatches(batches, t.concurrency, func(idx int, batch []extractionEntry) error {
			blocks := make([]*model.Block, len(batch))
			for i, e := range batch {
				blocks[i] = e.block
			}
			answers, err := t.extractWithLLM(redaction.BindBlocks(ctx, blocks...), batch)
			if err != nil {
				return err
			}
			for i, answer := range answers {
				found[idx*t.batchSize+i].llm = answer
			}
			return nil
		}); err != nil {
			return err
		}
	}

	// 5. Merge what the extractors found in each block and attach it.
	for i, entry := range entries {
		if err := tool.WriteAs(ctx, entry.block, t.ToolName, func(v tool.VariantView) error {
			t.mergeAndAttach(v, found[i])
			return nil
		}); err != nil {
			return err
		}
	}

	// 6. Write all parts in original order.
	for _, part := range parts {
		select {
		case out <- part:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	return nil
}

// ---------------------------------------------------------------------------
// LLM extraction
// ---------------------------------------------------------------------------

// llmExtractionResult is the parsed JSON from the LLM.
type llmExtractionResult struct {
	Blocks []llmBlockResult `json:"blocks"`
}

type llmBlockResult struct {
	BlockID        string             `json:"block_id"`
	Entities       []llmEntity        `json:"entities"`
	TermCandidates []llmTermCandidate `json:"term_candidates"`
}

type llmEntity struct {
	Text       string  `json:"text"`
	Type       string  `json:"type"`
	DNT        bool    `json:"dnt"`
	Offset     int     `json:"offset"`
	Length     int     `json:"length"`
	Confidence float64 `json:"confidence"`
}

type llmTermCandidate struct {
	Text            string  `json:"text"`
	Definition      string  `json:"definition"`
	Category        string  `json:"category"`
	Translatability string  `json:"translatability"`
	Confidence      float64 `json:"confidence"`
	Offset          int     `json:"offset"`
	Length          int     `json:"length"`
}

func extractionSchema() aiprovider.JSONSchema {
	return aiprovider.JSONSchema{
		Name:        "extraction_result",
		Description: "Named entities and terminology candidates extracted from source content",
		Strict:      true,
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"blocks": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"block_id": map[string]any{"type": "string"},
							"entities": map[string]any{
								"type": "array",
								"items": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"text":       map[string]any{"type": "string"},
										"type":       map[string]any{"type": "string", "enum": []string{"person", "organization", "product", "location", "date", "time", "currency", "measurement", "other"}},
										"dnt":        map[string]any{"type": "boolean"},
										"offset":     map[string]any{"type": "integer"},
										"length":     map[string]any{"type": "integer"},
										"confidence": map[string]any{"type": "number"},
									},
									"required":             []string{"text", "type", "dnt", "offset", "length", "confidence"},
									"additionalProperties": false,
								},
							},
							"term_candidates": map[string]any{
								"type": "array",
								"items": map[string]any{
									"type": "object",
									"properties": map[string]any{
										"text":            map[string]any{"type": "string"},
										"definition":      map[string]any{"type": "string"},
										"category":        map[string]any{"type": "string", "enum": []string{"brand", "technical", "ui", "legal", "marketing", "general"}},
										"translatability": map[string]any{"type": "string", "enum": []string{"dnt", "consistent", "free"}},
										"confidence":      map[string]any{"type": "number"},
										"offset":          map[string]any{"type": "integer"},
										"length":          map[string]any{"type": "integer"},
									},
									"required":             []string{"text", "definition", "category", "translatability", "confidence", "offset", "length"},
									"additionalProperties": false,
								},
							},
						},
						"required":             []string{"block_id", "entities", "term_candidates"},
						"additionalProperties": false,
					},
				},
			},
			"required":             []string{"blocks"},
			"additionalProperties": false,
		},
	}
}

// extractWithLLM asks the model about entries and returns its answer for each. It
// asks once more about the ones the answer leaves out. A text without an answer
// then has nil.
func (t *AIEntityExtractTool) extractWithLLM(ctx context.Context, entries []extractionEntry) ([]*llmBlockResult, error) {
	answers, err := t.askLLM(ctx, entries)
	if err != nil {
		return nil, err
	}
	var left []extractionEntry
	var at []int
	for i, a := range answers {
		if a == nil {
			left, at = append(left, entries[i]), append(at, i)
		}
	}
	if len(left) == 0 {
		return answers, nil
	}
	again, err := t.askLLM(ctx, left)
	if err != nil {
		return nil, err
	}
	unread := 0
	for i, a := range again {
		answers[at[i]] = a
		if a == nil {
			unread++
		}
	}
	t.unread.add(unansweredByModel, nil, unread)
	return answers, nil
}

// askLLM asks the model about entries in one request, or in smaller ones when the
// answer is too long. An answer belongs to the text whose id it repeats: two files
// of one run can hold blocks with the same id, so a repeated id is asked about
// under a number of its own.
func (t *AIEntityExtractTool) askLLM(ctx context.Context, entries []extractionEntry) ([]*llmBlockResult, error) {
	blocks := make([]prompt.EntityBlock, 0, len(entries))
	asked := make(map[string]int, len(entries))
	for i, entry := range entries {
		id := entry.blockID
		for n := 2; ; n++ {
			if _, taken := asked[id]; !taken {
				break
			}
			id = fmt.Sprintf("%s#%d", entry.blockID, n)
		}
		asked[id] = i
		blocks = append(blocks, prompt.EntityBlock{ID: id, Text: entry.text})
	}

	turns := prompt.EntityExtract{
		Locale:     t.locale,
		KnownTerms: slices.Collect(maps.Keys(t.knownTerms)),
	}.Turns(blocks)

	ctx = prompt.WithID(ctx, prompt.IDEntityExtract)
	// Ask for what this batch could need. Extraction echoes spans of its input
	// back with a label each, so the input's own token count is a generous bound
	// on the reply; without a budget the batch runs under the provider's fixed
	// default and a long batch is cut off.
	ctx = aiprovider.WithMaxOutputTokens(ctx, extractOutputBudget(entries))

	resp, err := t.llm.ChatStructured(ctx, aiprovider.MessagesFromTurns(turns), extractionSchema())
	if err != nil {
		if errors.Is(err, aiprovider.ErrOutputTruncated) && len(entries) > 1 {
			return t.extractSplitAndRetry(ctx, entries)
		}
		return nil, err
	}
	t.addUsage(resp.Usage)

	// A reply stopped at the cap is a JSON fragment. It is our batch that was too
	// big, not the model's formatting that was wrong. Halve it and ask again,
	// exactly as batch translation does.
	if resp.Truncated && len(entries) > 1 {
		return t.extractSplitAndRetry(ctx, entries)
	}

	var result llmExtractionResult
	if err := json.Unmarshal([]byte(resp.Content), &result); err != nil {
		if resp.Truncated {
			return nil, fmt.Errorf("%w: this block alone exceeds what %s can emit in one reply",
				aiprovider.ErrOutputTruncated, t.llm.Name())
		}
		return nil, fmt.Errorf("unmarshal extraction result: %w", err)
	}

	answers := make([]*llmBlockResult, len(entries))
	for _, b := range result.Blocks {
		i, ok := asked[b.BlockID]
		switch {
		case !ok:
		case answers[i] == nil:
			answers[i] = &b
		default:
			answers[i].Entities = append(answers[i].Entities, b.Entities...)
			answers[i].TermCandidates = append(answers[i].TermCandidates, b.TermCandidates...)
		}
	}
	return answers, nil
}

// extractSplitAndRetry halves a batch the model could not answer in one reply and
// merges the two halves' results. Recursion bottoms out at a single block, whose
// reply can no longer be shrunk by batching.
func (t *AIEntityExtractTool) extractSplitAndRetry(ctx context.Context, entries []extractionEntry) ([]*llmBlockResult, error) {
	mid := len(entries) / 2
	first, err := t.askLLM(ctx, entries[:mid])
	if err != nil {
		return nil, err
	}
	second, err := t.askLLM(ctx, entries[mid:])
	if err != nil {
		return nil, err
	}
	return append(first, second...), nil
}

// extractOutputBudget is the cap to request for one extraction batch's reply:
// the entities of a block are drawn from its own text, plus the JSON scaffolding
// each block's result carries, plus a floor for a batch of very short strings.
// Like blockOutputBudget it only raises the cap, never below what a provider's
// own default would have allowed.
func extractOutputBudget(entries []extractionEntry) int {
	need := MinOutputBudgetTokens
	for _, e := range entries {
		need += estimateTokens(e.text) + estimateTokens(e.blockID) + ReplyItemOverheadTokens
	}
	return max(need, aiprovider.ConservativeMaxOutputTokens)
}

// ---------------------------------------------------------------------------
// Annotation attachment
// ---------------------------------------------------------------------------

// extracted is what the extractors said of one block.
type extracted struct {
	ner []ner.DetectedEntity
	llm *llmBlockResult // nil when the model did not answer for the block, or did not run
	// unread says that the recognizer did not look at the whole text.
	unread bool
}

func (x *extracted) recognized(resp *ner.Response, unread *unreadTexts) {
	x.ner, x.unread = resp.Entities, resp.Unread
	if resp.Unread {
		unread.add(partlyRead, nil, 1)
	}
}

// recognizerFailed says what went wrong with a recognizer. err is nil when it
// gave no answer, or another number of answers than it was asked for.
func recognizerFailed(err error) string {
	if err == nil {
		return unansweredByFinder
	}
	return failedFinder
}

// markUnread leaves [redaction.EntitiesUnread] on a block an extractor of this
// step did not look at.
func (t *AIEntityExtractTool) markUnread(v tool.BlockView, found extracted) {
	if found.unread || t.llm != nil && found.llm == nil {
		v.Annotate(redaction.EntitiesUnreadKey, &redaction.EntitiesUnread{})
	}
}

// mergeAndAttach writes what the extractors found on the block. New marks take
// the place of the ones an earlier extraction left, and the marks a person made
// stay: an extractor adds none on the same words.
func (t *AIEntityExtractTool) mergeAndAttach(v tool.BlockView, found extracted) {
	nerEntities, llmBlock := found.ner, found.llm
	t.markUnread(v, found)

	// The extractors read the block with each withheld value as its visible
	// token, and report spans in that text. A model counts badly, so the words it
	// names say where a span is, and the offsets only when the text does not write
	// the words. A span is anchored at the same text in the runs. No span holds a
	// token, which names a value that is withheld already.
	visible, toSource := redaction.VisibleSource(v.SourceRuns())
	read := []model.Run{model.TextR(visible)}
	locate := func(text string, offset, length int) (start, end int, written bool) {
		if start, end, written = redaction.LocateNear(read, text, offset, offset+length); written {
			return start, end, true
		}
		return offset, offset + length, false
	}
	anchor := func(start, end int) (at model.Anchor, ok bool) {
		if start, end, ok = toSource(start, end); ok {
			at = model.RangeAnchorForBytes(v.SourceRuns(), start, end)
		}
		return at, ok
	}

	// An extractor that gave no answer for this block replaces nothing.
	replaces := func(source model.ExtractionSource) bool {
		return source == model.ExtractionSourceLLM && llmBlock != nil ||
			source == model.ExtractionSourceNER && len(nerEntities) > 0
	}
	entities := newMarkSet(v, model.OverlayEntity, func(p model.Payload) bool {
		a, ok := p.(*model.EntityAnnotation)
		return ok && replaces(a.Source)
	})

	// The entities extractors found, to add each one once.
	seen := map[entityMention]bool{}
	for _, s := range entities.spans {
		if a, ok := s.Value.(*model.EntityAnnotation); ok && byExtractor(a) {
			from, to := s.Range.ByteSpan(v.SourceRuns())
			_, _, written := redaction.LocateNear(v.SourceRuns(), a.Text, from, to)
			seen[mentionOf(entities.words(s.Range), a, written)] = true
		}
	}
	mark := func(at model.Anchor, ann *model.EntityAnnotation, placed bool) {
		mention := mentionOf(entities.words(at), ann, placed)
		if seen[mention] {
			return
		}
		seen[mention] = true
		if placed {
			entities.add(at, ann)
		} else {
			entities.put(at, ann)
		}
	}
	everything := func() model.Anchor {
		return model.RangeAnchorForBytes(v.SourceRuns(), 0, len(model.RunsText(v.SourceRuns())))
	}
	addEntity := func(offset, length int, ann *model.EntityAnnotation) {
		start, end, placed := locate(ann.Text, offset, length)
		placed = placed || strings.TrimSpace(ann.Text) == ""
		at, ok := anchor(start, end)
		switch {
		case ok:
			mark(at, ann, placed)
		case placed:
			// The name touches a value that is withheld, or stands in a plural form
			// that holds one. The rest of it is a name too.
			for _, part := range redaction.BesideTokens(v.SourceRuns(), start, end) {
				rest := *ann
				rest.Text = visible[part[0]:part[1]]
				if at, ok := anchor(part[0], part[1]); ok {
					mark(at, &rest, true)
				} else {
					mark(everything(), &rest, false)
				}
			}
		default:
			// The text does not write the name and does not have the offsets. The mark
			// goes on all of the text, so a redact step after this one knows of it.
			mark(everything(), ann, false)
		}
	}

	// Add LLM entities first (preferred classification).
	if llmBlock != nil {
		for _, e := range llmBlock.Entities {
			addEntity(e.Offset, e.Length, &model.EntityAnnotation{
				Text:   e.Text,
				Type:   llmEntityType(e.Type),
				Locale: t.locale,
				DNT:    e.DNT,
				Source: model.ExtractionSourceLLM,
			})
		}
	}

	// Add the NER entities the LLM did not name.
	for _, e := range nerEntities {
		addEntity(e.Offset, e.Length, &model.EntityAnnotation{
			Text:   e.Text,
			Type:   e.Type,
			Locale: t.locale,
			DNT:    isDefaultDNT(e.Type),
			Source: model.ExtractionSourceNER,
		})
	}
	entities.write()

	// Add term candidates (LLM only: NER doesn't produce these).
	if llmBlock != nil {
		candidates := newMarkSet(v, model.OverlayTermCandidate, func(p model.Payload) bool {
			a, ok := p.(*model.TermCandidateAnnotation)
			return ok && replaces(a.Source)
		})
		for _, tc := range llmBlock.TermCandidates {
			if t.knownTerms[strings.ToLower(tc.Text)] {
				continue
			}
			start, end, _ := locate(tc.Text, tc.Offset, tc.Length)
			at, ok := anchor(start, end)
			if !ok {
				continue
			}
			ann := &model.TermCandidateAnnotation{
				Text:            tc.Text,
				Definition:      tc.Definition,
				Category:        model.TermCategory(tc.Category),
				Translatability: model.Translatability(tc.Translatability),
				Confidence:      tc.Confidence,
				Locale:          t.locale,
				Source:          model.ExtractionSourceLLM,
				Status:          model.CandidateStatusPending,
			}
			candidates.add(at, ann)
		}
		candidates.write()
	}
}

// entityMention is what tells one entity of a block from another: the words it is
// on and its type. Two extractors can read the same words as a date and as a
// person, and a redact step asks for one of them only. Names the text does not
// write can share an anchor, so for those the name counts as well.
type entityMention struct {
	words [2]int
	typ   model.EntityType
	name  string
}

func mentionOf(words [2]int, a *model.EntityAnnotation, placed bool) entityMention {
	m := entityMention{words: words, typ: a.Type}
	if !placed {
		m.name = strings.ToLower(strings.Join(strings.Fields(a.Text), " "))
	}
	return m
}

// byExtractor reports whether an extractor made the mark. Any other mark is a
// person's, and an extractor adds none on the words of it.
func byExtractor(a *model.EntityAnnotation) bool {
	return a.Source == model.ExtractionSourceLLM || a.Source == model.ExtractionSourceNER
}

// markSet is the marks of one kind on a block while an extraction adds its own.
type markSet struct {
	v       tool.BlockView
	kind    model.OverlayType
	runs    []model.Run
	spans   []model.Span
	ids     map[string]bool
	covered map[[2]int]bool // the words that take no further mark
	changed bool
	next    int
}

// newMarkSet starts from the marks of kind on the block, without those old
// reports as left by an earlier extraction.
func newMarkSet(v tool.BlockView, kind model.OverlayType, old func(model.Payload) bool) *markSet {
	m := &markSet{v: v, kind: kind, runs: v.SourceRuns(), ids: map[string]bool{}, covered: map[[2]int]bool{}}
	for _, s := range v.OverlaySpans(kind) {
		if old(s.Value) {
			m.changed = true
			continue
		}
		m.spans = append(m.spans, s)
		m.ids[s.ID] = true
		if a, ok := s.Value.(*model.EntityAnnotation); !ok || !byExtractor(a) {
			m.covered[m.words(s.Range)] = true
		}
	}
	return m
}

func (m *markSet) words(at model.Anchor) [2]int {
	start, end := at.TextSpan(m.runs)
	return [2]int{start, end}
}

// add places a mark, unless one that keeps its words to itself is on them.
func (m *markSet) add(at model.Anchor, value model.Payload) {
	if !m.covered[m.words(at)] {
		m.put(at, value)
	}
}

// put places a mark under the next free id.
func (m *markSet) put(at model.Anchor, value model.Payload) {
	id := ""
	for id == "" || m.ids[id] {
		id = fmt.Sprintf("%s:%d", m.kind, m.next)
		m.next++
	}
	m.ids[id] = true
	m.spans = append(m.spans, model.Span{ID: id, Range: at, Value: value})
	m.changed = true
}

// write puts the marks on the block when the extraction changed them.
func (m *markSet) write() {
	switch {
	case !m.changed:
	case len(m.spans) == 0:
		m.v.RemoveOverlay(m.kind)
	default:
		m.v.SetOverlay(model.Overlay{Type: m.kind, Spans: m.spans})
	}
}

// llmEntityType converts the LLM's entity type string to model.EntityType.
func llmEntityType(typeStr string) model.EntityType {
	switch typeStr {
	case "person":
		return model.EntityPerson
	case "organization":
		return model.EntityOrganization
	case "product":
		return model.EntityProduct
	case "location":
		return model.EntityLocation
	case "date":
		return model.EntityDate
	case "time":
		return model.EntityTime
	case "currency":
		return model.EntityCurrency
	case "measurement":
		return model.EntityMeasurement
	default:
		return model.EntityOther
	}
}

// isDefaultDNT returns the default DNT setting for obvious entity types.
func isDefaultDNT(entityType model.EntityType) bool {
	switch entityType {
	case model.EntityPerson, model.EntityOrganization, model.EntityProduct:
		return true
	default:
		return false
	}
}
