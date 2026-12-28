package tools

import (
	"slices"

	"github.com/neokapi/neokapi/core/model"
	mttools "github.com/neokapi/neokapi/core/mt/tools"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/tool"
	libtools "github.com/neokapi/neokapi/core/tools"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// This file defines the consolidated top-level `translate` and `qa` tools.
//
// `translate` is a single command whose `--provider` selects the backend: any
// LLM provider (anthropic, openai, …) routes to the AI translate tool, any
// plugin-registered MT engine routes to the machine-translation tool. The
// framework ships no classic MT engines: the translation core is LLM-only,
// and plugins populate mttools.Providers. Provider is the only dimension.
//
// `qa` selects its backend with `--mode`: `rules` (the default) runs the
// deterministic rule checks from core/tools, which need no credentials, and
// `ai` runs the LLM judge with the configured provider.

// IsMTProvider reports whether id names a machine translation engine rather
// than an LLM provider.
func IsMTProvider(id string) bool { return isMTProvider(id) }

// isMTProvider reports whether a provider id names a machine-translation engine
// (as opposed to an LLM provider). MT ids route `translate` to the MT tool.
func isMTProvider(id string) bool {
	return slices.ContainsFunc(mttools.Providers, func(p mttools.Provider) bool {
		return string(p.ID) == id
	})
}

// Translate is a two-level group: an engine discriminator (AI LLM vs machine
// translation) selects which providers are offered, and the provider drives
// runtime dispatch (NewTranslateFromConfig keys on provider, deriving the engine
// from it). The engine field exists for the cascading UI (it filters the
// provider list) and as the group discriminator that gates the MT credentials.
const (
	translateEngineField = "engine"
	translateEngineLLM   = "llm"
	translateEngineMT    = "mt"
)

// translateCommonSchema is the translate group's shared config: the engine
// selector, the provider selector (its options cascade off the engine), and the
// apiKey/model/batch options common to every provider.
func translateCommonSchema() *schema.ComponentSchema {
	s := schema.FromStruct(&AITranslateConfig{}, schema.ToolMeta{
		ID:                    "translate",
		Category:              schema.CategoryTranslation,
		DisplayName:           "Translate",
		Description:           "Translate content with an LLM or machine-translation provider (select an engine, then a provider)",
		Tags:                  []string{"translation", schema.TagLanguages},
		WritesOutput:          true,
		DefaultParallelBlocks: 5,
		Requires:              []string{schema.RequiresTargetLanguage, schema.RequiresCredentials},
		Accepts:               []string{schema.AcceptsMemory},
		Cardinality:           schema.Bilingual,
		Produces:              []schema.IOPort{{Type: schema.PortTarget, Side: model.SideTarget}},
		SideEffects:           []schema.SideEffect{schema.SideEffectAPICall, schema.SideEffectRemoteSourceEgress},
	})

	// Engine selector (the group discriminator).
	engineOrder := 0
	s.Properties[translateEngineField] = schema.PropertySchema{
		Type:        "string",
		Title:       "Engine",
		Description: "Translation engine: an AI model or a machine-translation provider",
		Default:     translateEngineLLM,
		Widget:      "select",
		Order:       &engineOrder,
		Options: []schema.OptionItem{
			{Value: translateEngineLLM, Label: "AI (LLM)"},
			{Value: translateEngineMT, Label: "Machine translation"},
		},
	}

	// Provider selector: the flat union of all providers (for CLI/docs), plus
	// cascading option-sets so the UI offers only the providers for the selected
	// engine.
	if p, ok := s.Properties["provider"]; ok {
		p.Widget = "select"
		p.Options = allTranslateProviders()
		p.OptionSets = []schema.ConditionalOptions{
			{When: &schema.ConditionExpr{Field: translateEngineField, Eq: translateEngineLLM}, Options: aiProviderOptions()},
			{When: &schema.ConditionExpr{Field: translateEngineField, Eq: translateEngineMT}, Options: mtProviderOptions()},
		}
		s.Properties["provider"] = p
	}

	// Put the engine selector at the front of the provider group so the member
	// sections (MT credentials) insert directly beneath the selectors.
	for i := range s.Groups {
		if slices.Contains(s.Groups[i].Fields, "provider") {
			s.Groups[i].Fields = append([]string{translateEngineField}, s.Groups[i].Fields...)
			break
		}
	}
	return s
}

// translateMembers are the two engines. The LLM engine adds no fields beyond
// the common apiKey/model; the MT engine offers only plugin-registered
// providers (the framework ships none), whose config is the common apiKey
// already on the base schema.
func translateMembers() []registry.ToolGroupMember {
	return []registry.ToolGroupMember{
		{Name: translateEngineLLM, Label: "AI (LLM)", Description: "Translate with a large language model."},
		{
			Name:        translateEngineMT,
			Label:       "Machine translation",
			Description: "Translate with a plugin-provided machine-translation engine.",
		},
	}
}

// translateGroup is the translate tool group: an engine discriminator (LLM / MT,
// LLM default) whose provider list cascades off the engine. The MT engine lists
// only plugin-registered providers.
func translateGroup() registry.ToolGroupDef {
	return registry.ToolGroupDef{
		Name:          "translate",
		Discriminator: translateEngineField,
		Default:       translateEngineLLM,
		Common:        translateCommonSchema(),
		Members:       translateMembers(),
		ConfigFactory: NewTranslateFromConfig,
		Resolver:      ResolveAIEgressContract,
	}
}

// TranslateSchema returns the composed (flat) projection of the translate group.
func TranslateSchema() *schema.ComponentSchema {
	return registry.ComposeGroupSchema(translateGroup())
}

// checkToolMeta is the `qa` tool metadata shared by the schema and contract resolver.
// The contract is the AI-path superset (credentials + API egress); rule mode
// drops those at runtime via ResolveCheckContract.
func checkToolMeta() schema.ToolMeta {
	return schema.ToolMeta{
		ID:                    "qa",
		Category:              schema.CategoryQuality,
		DisplayName:           "Quality Check",
		Description:           "Check translation quality with deterministic rules or an LLM (select with --mode)",
		Tags:                  []string{"quality", schema.TagLanguages},
		WritesOutput:          true,
		DefaultParallelBlocks: 5,
		Requires:              []string{schema.RequiresTargetLanguage, schema.RequiresCredentials},
		Accepts:               []string{schema.AcceptsMemory},
		Cardinality:           schema.Bilingual,
		Consumes:              []schema.IOPort{schema.Port(schema.PortTarget, model.SideTarget)},
		Produces:              []schema.IOPort{schema.Port(model.OverlayCheck, model.SideTarget)},
		SideEffects:           []schema.SideEffect{schema.SideEffectAPICall, schema.SideEffectRemoteSourceEgress},
	}
}

// checkCommonSchema is the qa group's shared config: just the mode selector.
func checkCommonSchema() *schema.ComponentSchema {
	meta := checkToolMeta()
	return &schema.ComponentSchema{
		ID:          "qa",
		Title:       meta.DisplayName,
		Description: meta.Description,
		Type:        "object",
		ToolMeta:    &meta,
		Properties: map[string]schema.PropertySchema{
			checkModeField: {
				Type:        "string",
				Title:       "Check mode",
				Description: "How to check quality: deterministic local rules, or an AI provider's review",
				Default:     checkModeRules,
			},
		},
		Unlisted: []string{},
		Groups:   []schema.ParameterGroup{{ID: "qa", Label: "Quality check", Fields: []string{checkModeField}}},
	}
}

// checkMembers are the two check backends: deterministic rules and an LLM judge.
func checkMembers() []registry.ToolGroupMember {
	rules := schema.FromStruct(libtools.NewRuleCheckConfig(model.LocaleEnglish), schema.ToolMeta{ID: "qa-rules"})
	ai := schema.FromStruct(&AICheckConfig{}, schema.ToolMeta{ID: "qa-ai"})
	setProviderOptions(ai, aiProviderOptions())
	label := func(mode string) string {
		for _, m := range registry.CheckModes {
			if m.Value == mode {
				return m.Label
			}
		}
		return mode
	}
	return []registry.ToolGroupMember{
		{Name: checkModeRules, Label: label(checkModeRules), Description: "Local rule-based checks: no credentials, no network.", Schema: rules},
		{Name: checkModeAI, Label: label(checkModeAI), Description: "LLM-judged quality review via an AI provider.", Schema: ai},
	}
}

// checkGroup is the qa tool group: a `mode` selector (rules / AI), rules as the
// default so qa needs no credentials unless AI is selected.
func checkGroup() registry.ToolGroupDef {
	return registry.ToolGroupDef{
		Name:          "qa",
		Discriminator: checkModeField,
		Default:       checkModeRules,
		Common:        checkCommonSchema(),
		Members:       checkMembers(),
		ConfigFactory: NewCheckFromConfig,
		Resolver:      ResolveCheckContract,
	}
}

// CheckSchema returns the composed (flat) projection of the qa group.
func CheckSchema() *schema.ComponentSchema {
	return registry.ComposeGroupSchema(checkGroup())
}

// NewTranslateFromConfig builds the translation tool for the configured
// provider: an MT engine when the provider id names one, otherwise the LLM
// translator (which itself defaults to anthropic when no provider is given).
func NewTranslateFromConfig(config map[string]any, targetLang string) (tool.Tool, error) {
	if provider, _ := config["provider"].(string); isMTProvider(provider) {
		// An MT engine is built with its key; it cannot wait for a call.
		if err, ok := config[registry.DeferredCredentialErrorKey].(error); ok {
			return nil, err
		}
		for _, p := range mttools.Providers {
			if string(p.ID) == provider {
				// An MT engine calls no LLM, so a host's injected provider
				// means nothing to it and must not reach its config round trip.
				dropInjected(config)
				// Nor does it have a prompt, so a policy for translations made
				// with an older one has nothing to apply to.
				delete(config, tool.OlderPromptKey)
				return mttools.NewMTTranslateFromConfig(p.ID)(config, targetLang)
			}
		}
	}
	return NewAITranslateFromConfig(config, targetLang)
}

// Check mode discriminator: the `qa` tool selects its backend with `mode`
// (Deterministic rules vs AI review). The values double as the
// ComposeVariants variant names; core/registry holds them so the recipe
// loader can name them when it refuses a qa step.
const (
	checkModeField = registry.CheckModeField
	checkModeRules = registry.CheckModeRules
	checkModeAI    = registry.CheckModeAI
)

// checkUsesAI reports whether a qa config selects the AI backend: `mode: ai`
// does, and anything else runs the rule checks. A provider in the config
// selects nothing, so a host that injects one into every step leaves a qa
// step in the mode it states. The recipe loader refuses a qa step that names
// a provider without a mode (registry.StepConfigError).
func checkUsesAI(config map[string]any) bool {
	mode, _ := config[checkModeField].(string)
	return mode == checkModeAI
}

// NewCheckFromConfig builds the deterministic rule-based checker in rules mode, or
// the LLM-judged checker in AI mode.
func NewCheckFromConfig(config map[string]any, targetLang string) (tool.Tool, error) {
	if checkUsesAI(config) {
		return NewAICheckFromConfig(config, targetLang)
	}
	// Rules mode runs locally and calls no model, so a host's injected provider
	// is dropped rather than carried into the rule checker's config.
	dropInjected(config)
	return libtools.NewRuleCheckFromConfig(config, targetLang)
}

// ResolveCheckContract refines `qa`'s contract from its config: in rules mode the
// tool runs local rule checks, no credentials, no API call, no egress. In AI
// mode it resolves like the other AI tools (local providers drop the egress
// effect; cloud providers keep the full contract).
func ResolveCheckContract(config map[string]any, base registry.ToolInfo) registry.ToolInfo {
	if checkUsesAI(config) {
		return ResolveAIEgressContract(config, base)
	}
	base.Requires = removeStrings(base.Requires, schema.RequiresCredentials)
	base.SideEffects = removeEffects(base.SideEffects, schema.SideEffectAPICall, schema.SideEffectRemoteSourceEgress)
	return base
}

// setProviderOptions replaces the "provider" property's enum options.
func setProviderOptions(s *schema.ComponentSchema, opts []schema.OptionItem) {
	if p, ok := s.Properties["provider"]; ok {
		p.Options = opts
		s.Properties["provider"] = p
	}
}

// aiProviderOptions lists every registered LLM provider as enum options.
func aiProviderOptions() []schema.OptionItem {
	var opts []schema.OptionItem
	for _, p := range aiprovider.Providers() {
		opts = append(opts, schema.OptionItem{Value: string(p.Name), Label: p.Label})
	}
	return opts
}

// mtProviderOptions lists every registered MT provider as enum options.
func mtProviderOptions() []schema.OptionItem {
	opts := make([]schema.OptionItem, 0, len(mttools.Providers))
	for _, p := range mttools.Providers {
		opts = append(opts, schema.OptionItem{Value: string(p.ID), Label: p.Label})
	}
	return opts
}

// allTranslateProviders lists every LLM provider followed by every MT engine:
// the flat union used by CLI flags and docs (the UI uses the engine-cascading
// option-sets instead).
func allTranslateProviders() []schema.OptionItem {
	return append(aiProviderOptions(), mtProviderOptions()...)
}

func removeStrings(in []string, drop ...string) []string {
	out := in[:0:0]
	for _, v := range in {
		if !slices.Contains(drop, v) {
			out = append(out, v)
		}
	}
	return out
}

func removeEffects(in []schema.SideEffect, drop ...schema.SideEffect) []schema.SideEffect {
	out := in[:0:0]
	for _, v := range in {
		if !slices.Contains(drop, v) {
			out = append(out, v)
		}
	}
	return out
}
