package xcstrings

import (
	"fmt"

	"github.com/neokapi/neokapi/core/config"
	"github.com/neokapi/neokapi/core/format"
)

// Compile-time assertions that Config satisfies the framework config
// interfaces, including the optional schema and config-kind providers used by
// CLI introspection and config decoding.
var (
	_ format.DataFormatConfig   = (*Config)(nil)
	_ format.SchemaProvider     = (*Config)(nil)
	_ format.ConfigKindProvider = (*Config)(nil)
)

// Config holds configuration for the Apple String Catalog format.
//
// Apple String Catalogs (.xcstrings) are produced by Xcode's localization
// tooling and have a fixed, well-defined JSON schema. The format therefore
// exposes only a small number of toggles; the bulk of its behaviour is
// dictated by the schema rather than by user configuration.
type Config struct {
	// ExtractStale controls whether entries whose extractionState is
	// "stale" (the source string no longer appears in the code base) are
	// emitted as translatable blocks. Defaults to true: Xcode keeps a stale
	// entry until somebody removes it.
	ExtractStale bool

	// MarkTranslatedState is the state of a translation the writer adds: into a
	// language that has none for the string, or into an empty value. Xcode
	// writes "translated". A translation the file holds keeps its state.
	MarkTranslatedState string

	// disableNonTranslatableContent keeps what nobody translates out of the
	// part stream: a string marked "shouldTranslate" : false, and the block that
	// carries the developer's comment on a stale string ExtractStale leaves out.
	// Off by default, so both are read, as blocks that are not translatable.
	disableNonTranslatableContent bool
}

// FormatName returns the format this config applies to.
func (c *Config) FormatName() string { return "xcstrings" }

// ConfigKind returns the Kind for the xcstrings format config.
func (c *Config) ConfigKind() config.Kind { return config.FormatConfigKind("xcstrings") }

// Reset restores default values.
func (c *Config) Reset() {
	*c = Config{
		ExtractStale:        true,
		MarkTranslatedState: "translated",
	}
}

// Validate checks configuration validity.
func (c *Config) Validate() error {
	return nil
}

// ExtractNonTranslatableContent reports whether the strings nobody translates
// are read as blocks that are not translatable. Default true.
func (c *Config) ExtractNonTranslatableContent() bool {
	return !c.disableNonTranslatableContent
}

// SetExtractNonTranslatableContent sets ExtractNonTranslatableContent. The
// parity runner turns it off through this method.
func (c *Config) SetExtractNonTranslatableContent(v bool) {
	c.disableNonTranslatableContent = !v
}

// ApplyMap applies configuration values from a map.
func (c *Config) ApplyMap(values map[string]any) error {
	for key, val := range values {
		switch key {
		case "extract_stale":
			b, ok := val.(bool)
			if !ok {
				return fmt.Errorf("extract_stale: expected bool, got %T", val)
			}
			c.ExtractStale = b
		case "mark_translated_state":
			s, ok := val.(string)
			if !ok {
				return fmt.Errorf("mark_translated_state: expected string, got %T", val)
			}
			c.MarkTranslatedState = s
		case "extract_non_translatable_content":
			b, ok := val.(bool)
			if !ok {
				return fmt.Errorf("extract_non_translatable_content: expected bool, got %T", val)
			}
			c.disableNonTranslatableContent = !b
		default:
			return format.UnknownParameterError(c, "xcstrings", key)
		}
	}
	return nil
}
