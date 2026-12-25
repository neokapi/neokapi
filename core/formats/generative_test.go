package formats_test

import (
	"testing"

	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/registry"
)

// TestWriterGenerativeCapability is the declarative source of truth for which
// formats can be cross-format conversion targets (AD-005 "Writer output modes").
// The registry probes each built-in writer's GenerativeWriter capability once at
// registration and records it on FormatInfo, so it is known without loading any
// plugin. Generative writers serialize a whole document from the content model;
// skeleton-bound (packaged/binary) writers only round-trip into their own file.
func TestWriterGenerativeCapability(t *testing.T) {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)

	// Skeleton-bound: packaged / binary formats that need the original file.
	skeletonBound := []string{"openxml", "odf", "epub", "image"}
	// Generative: document / interchange / catalog writers that build standalone.
	generative := []string{
		"doclang", "markdown", "html", "asciidoc", "plaintext",
		"xliff", "xliff2", "po", "tmx", "kbf", "json", "yaml",
	}

	for _, id := range skeletonBound {
		info := reg.FormatInfo(registry.FormatID(id))
		if info == nil || !info.HasWriter {
			t.Errorf("%s: expected a registered writer", id)
			continue
		}
		if info.Generative {
			t.Errorf("%s: expected skeleton-bound (Generative=false), got Generative=true", id)
		}
	}
	for _, id := range generative {
		info := reg.FormatInfo(registry.FormatID(id))
		if info == nil || !info.HasWriter {
			t.Errorf("%s: expected a registered writer", id)
			continue
		}
		if !info.Generative {
			t.Errorf("%s: expected Generative=true (valid conversion target)", id)
		}
	}

	// Bilingual interchange formats: generative-capable, but flagged Interchange
	// so `convert` excludes them (the extract→translate→merge loop owns them).
	interchange := []string{"xliff", "xliff2", "po", "tmx", "mo", "kbf"}
	for _, id := range interchange {
		info := reg.FormatInfo(registry.FormatID(id))
		if info == nil || !info.HasWriter {
			t.Errorf("%s: expected a registered writer", id)
			continue
		}
		if !info.Interchange {
			t.Errorf("%s: expected Interchange=true (extract/merge format, not a convert target)", id)
		}
	}
}

// One file of a multilingual format takes a text in every language. A file of any
// other format that holds translations is written in one language.
func TestWriterMultilingualCapability(t *testing.T) {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)

	for id, want := range map[registry.FormatID][2]bool{
		"tmx": {true, true}, "xcstrings": {true, true},
		"xliff": {false, true}, "xliff2": {false, true}, "po": {false, true}, "mo": {false, true}, "kbf": {false, true},
		"json": {}, "androidxml": {}, "applestrings": {}, "markdown": {}, "no-such-format": {},
	} {
		if got := reg.HoldsEveryLanguage(id); got != want[0] {
			t.Errorf("%s: HoldsEveryLanguage = %v", id, got)
		}
		if info := reg.FormatInfo(id); info != nil && info.HoldsTranslations() != want[1] {
			t.Errorf("%s: HoldsTranslations = %v", id, info.HoldsTranslations())
		}
	}
}
