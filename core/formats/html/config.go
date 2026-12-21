package html

import (
	"fmt"
	"regexp"

	"github.com/neokapi/neokapi/core/config"
	"github.com/neokapi/neokapi/core/format"
)

// Config holds configuration for the HTML format.
type Config struct {
	// ValidationConfigField carries the reader validation mode (RVM). Zero value
	// is ValidationOff, so HTML extraction stays byte-identical until the CLI
	// turns it on.
	format.ValidationConfigField

	// PreserveWhitespace preserves significant whitespace in text nodes.
	PreserveWhitespace bool

	// CompactOutput disables pretty-printing in the semantic (cross-format)
	// export path — when set, body block elements are emitted run-together on a
	// single line, as before. Zero value = pretty output (one block element per
	// line, indented at structural nesting depth with IndentString). This only
	// affects the block-only reconstruction path (no skeleton, no original
	// content); the skeleton and re-parse round-trip modes stay byte-exact
	// regardless, so whitespace-significant content (<pre>, xml:space) is never
	// reflowed.
	CompactOutput bool

	// IndentString is the per-level indent for pretty-printed semantic output.
	// Empty → two spaces.
	IndentString string

	// UseCodeFinder enables regex-based inline code detection.
	UseCodeFinder bool

	// CodeFinderRules are regex patterns that match inline codes.
	CodeFinderRules []string

	// disableNonTranslatableContent, when set, keeps renderable
	// non-translatable contextual content (the <noscript> fallback subtree and
	// JSON data islands, <script type="application/ld+json"|"application/json">)
	// buried in opaque skeleton/Data instead of surfacing it as RoleCode
	// content blocks (visible to ingestion/LLM consumers, skipped by MT). Zero
	// value = surfacing ON (the opt-out default). Generic executable <script>
	// and <style> always stay opaque regardless of this flag.
	disableNonTranslatableContent bool

	// compiledCodeFinder caches compiled regex patterns.
	compiledCodeFinder []*regexp.Regexp
}

// FormatName returns the format this config applies to.
func (c *Config) FormatName() string { return "html" }

// ConfigKind returns the Kind for HTML format config.
func (c *Config) ConfigKind() config.Kind { return config.FormatConfigKind("html") }

// Reset restores default values.
func (c *Config) Reset() {
	c.PreserveWhitespace = false
	c.CompactOutput = false
	c.IndentString = ""
	c.UseCodeFinder = false
	c.CodeFinderRules = nil
	c.disableNonTranslatableContent = false
	c.compiledCodeFinder = nil
}

// Validate checks configuration validity.
func (c *Config) Validate() error { return nil }

// ExtractNonTranslatableContent reports whether renderable non-translatable
// contextual content (the <noscript> fallback subtree and JSON data islands)
// is surfaced as RoleCode content blocks. Default true.
func (c *Config) ExtractNonTranslatableContent() bool {
	return !c.disableNonTranslatableContent
}

// SetExtractNonTranslatableContent toggles surfacing of non-translatable
// contextual content as content blocks (used by the parity runner to match the
// Okapi bridge, which keeps such content in skeleton).
func (c *Config) SetExtractNonTranslatableContent(v bool) {
	c.disableNonTranslatableContent = !v
}

// ApplyMap applies configuration values from a map.
// Uses the same hierarchical structure as the okf_html bridge config:
// parser settings are nested under "parser", element/attribute rules and
// inline code settings are top-level.
func (c *Config) ApplyMap(values map[string]any) error {
	for key, val := range values {
		switch key {
		case "parser":
			m, ok := val.(map[string]any)
			if !ok {
				return fmt.Errorf("parser: expected map[string]any, got %T", val)
			}
			if err := c.applyParserSettings(m); err != nil {
				return err
			}
		case "extract_non_translatable_content":
			b, ok := val.(bool)
			if !ok {
				return fmt.Errorf("extract_non_translatable_content: expected bool, got %T", val)
			}
			c.disableNonTranslatableContent = !b
		case "compact_output":
			b, ok := val.(bool)
			if !ok {
				return fmt.Errorf("compact_output: expected bool, got %T", val)
			}
			c.CompactOutput = b
		case "indent":
			s, ok := val.(string)
			if !ok {
				return fmt.Errorf("indent: expected string, got %T", val)
			}
			c.IndentString = s
		case "use_code_finder":
			b, ok := val.(bool)
			if !ok {
				return fmt.Errorf("use_code_finder: expected bool, got %T", val)
			}
			c.UseCodeFinder = b
		case "code_finder_rules":
			rules, err := format.CodeFinderRules(key, val)
			if err != nil {
				return err
			}
			c.CodeFinderRules = rules
		case "elements", "attributes":
			return fmt.Errorf("%s: the HTML reader does not apply element or attribute rules yet "+
				"(https://github.com/neokapi/neokapi/issues/4915); remove the key", key)
		default:
			// A camelCase spelling of a renamed key fails; any other
			// unknown key is ignored for forward compatibility.
			if err := format.RenamedParameterError(c, "html", key); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Config) applyParserSettings(m map[string]any) error {
	for key, val := range m {
		switch key {
		case "preserve_whitespace":
			b, ok := val.(bool)
			if !ok {
				return fmt.Errorf("parser.preserve_whitespace: expected bool, got %T", val)
			}
			c.PreserveWhitespace = b
		default:
			// Ignore unknown parser settings for forward compatibility
		}
	}
	return nil
}

// CodeFinderPatterns returns compiled regex patterns for code finder.
func (c *Config) CodeFinderPatterns() []*regexp.Regexp {
	if c.compiledCodeFinder != nil {
		return c.compiledCodeFinder
	}
	if !c.UseCodeFinder || len(c.CodeFinderRules) == 0 {
		return nil
	}
	for _, pattern := range c.CodeFinderRules {
		re, err := regexp.Compile(pattern)
		if err == nil {
			c.compiledCodeFinder = append(c.compiledCodeFinder, re)
		}
	}
	return c.compiledCodeFinder
}
