package tools

import (
	"context"
	"slices"
	"testing"

	coreprofile "github.com/neokapi/neokapi/core/profile"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/segment"
	coretools "github.com/neokapi/neokapi/core/tools"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// ExportCacheFingerprint exposes the session cache key for tests in the
// external test package. It is the one piece of this tool that must be
// asserted from outside and cannot be observed through a prompt.
func ExportCacheFingerprint(t *AITranslateTool, ctx context.Context, b *model.Block) string {
	return t.cacheFingerprint(ctx, b)
}

// ToolProvider exposes the LLM provider an AI tool was built with, so the
// external tests can assert which one a config factory chose. Every tool
// calls its provider through the redaction wrapper, which this looks past.
// It answers nil for a tool that holds none (an MT engine, the deterministic
// check, the local NER model, a segmentation engine that follows rules).
func ToolProvider(t any) aiprovider.LLMProvider {
	var p aiprovider.LLMProvider
	switch v := t.(type) {
	case *AITranslateTool:
		p = v.provider
	case *AIReviewTool:
		p = v.provider
	case *AICheckTool:
		p = v.provider
	case *VoiceCheckTool:
		p = v.provider
	case *VoiceInferTool:
		p = v.provider
	case *AITerminologyTool:
		p = v.provider
	case *MediaRefineTool:
		p = v.provider
	case *AIEntityExtractTool:
		p = v.llm
	case *coretools.SegmentationTool:
		cfg := v.Cfg.(*coretools.SegmentationConfig)
		seg, err := segment.Build(cfg.Engine, segment.BaseConfig{}, cfg.EngineParams)
		if llm, ok := seg.(*llmSegmenter); ok && err == nil {
			p = llm.provider
		}
	default:
		return nil
	}
	if p == nil {
		return nil
	}
	return aiprovider.WithoutRedaction(p)
}

// ExportConfigFingerprints exposes the tool's configuration key under the
// prompt contract and the key it carries computed over the rendered prompt,
// which a stored target made under prompt contract 1 holds.
func ExportConfigFingerprints(t *AITranslateTool) (contract, rendered string) {
	return t.configFP, t.earlier[0].key
}

// ExportNearbyFingerprint is the key that a translation of the tool's
// configuration had when the blocks beside a block were part of it.
func ExportNearbyFingerprint(t *AITranslateTool) string {
	i := slices.IndexFunc(t.earlier, func(k earlierKey) bool { return k.nearby && k.contract == t.contract })
	return t.earlier[i].key
}

// RewordVoiceGuide replaces the translate prompt's voice section for the
// test, as a release that rewords it would.
func RewordVoiceGuide(t *testing.T, render func(*coreprofile.VoiceProfile) string) {
	t.Helper()
	was := renderVoiceGuide
	renderVoiceGuide = render
	t.Cleanup(func() { renderVoiceGuide = was })
}
