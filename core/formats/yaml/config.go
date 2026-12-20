package yaml

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/neokapi/neokapi/core/format"
)

// Config holds configuration for the YAML format.
type Config struct {
	// ValidationConfigField carries the reader validation mode (RVM). Zero value
	// is ValidationOff, so YAML extraction stays byte-identical until the CLI
	// turns it on.
	format.ValidationConfigField

	// ExtractNonStrings controls whether non-string scalar values
	// (booleans, numbers, nulls) are extracted as translatable blocks.
	// Default: false (only string scalars are extracted).
	ExtractNonStrings bool

	// TranslateURLs controls whether a scalar whose whole value is an
	// absolute URL is translatable. Default false: such a block is
	// extracted and marked non-translatable, so the writer keeps the
	// source bytes. Mirrors the markdown format's translate_urls.
	TranslateURLs bool

	// UseCodeFinder enables inline code detection within string values.
	// When enabled, patterns like \n in double-quoted strings are
	// recognized as inline codes.
	UseCodeFinder bool

	// CodeFinderRules defines inline code patterns.
	CodeFinderRules []string

	// KeyPathPatterns defines extraction rules based on key paths.
	// When non-empty, only keys matching one of these patterns are extracted.
	// Patterns support glob-style matching: * matches any single key,
	// ** matches any number of keys.
	// Example: ["en.**"] extracts only keys under "en".
	KeyPathPatterns []string

	// Subfilter specifies a sub-filter to apply to scalar values.
	// Currently supported: "html" (process HTML within YAML values).
	Subfilter string

	// compiled regex caches
	compiledCodeFinder []*regexp.Regexp
}

// FormatName returns the format this config applies to.
func (c *Config) FormatName() string { return "yaml" }

// Reset restores default values.
func (c *Config) Reset() {
	c.ExtractNonStrings = false
	c.TranslateURLs = false
	c.UseCodeFinder = false
	c.CodeFinderRules = nil
	c.KeyPathPatterns = nil
	c.Subfilter = ""
	c.compiledCodeFinder = nil
}

// Validate checks configuration validity.
func (c *Config) Validate() error { return nil }

// ApplyMap applies configuration values from a map.
func (c *Config) ApplyMap(values map[string]any) error {
	for key, val := range values {
		switch key {
		case "extract_non_strings":
			b, ok := val.(bool)
			if !ok {
				return errors.New("yaml: extract_non_strings must be bool")
			}
			c.ExtractNonStrings = b
		case "translate_urls":
			b, ok := val.(bool)
			if !ok {
				return errors.New("yaml: translate_urls must be bool")
			}
			c.TranslateURLs = b
		case "use_code_finder":
			b, ok := val.(bool)
			if !ok {
				return errors.New("yaml: use_code_finder must be bool")
			}
			c.UseCodeFinder = b
		case "key_path_patterns":
			switch v := val.(type) {
			case []any:
				patterns := make([]string, len(v))
				for i, p := range v {
					s, ok := p.(string)
					if !ok {
						return errors.New("yaml: key_path_patterns items must be strings")
					}
					patterns[i] = s
				}
				c.KeyPathPatterns = patterns
			case []string:
				c.KeyPathPatterns = v
			default:
				return errors.New("yaml: key_path_patterns must be a string array")
			}
		case "code_finder_rules":
			rules, err := format.CodeFinderRules(val)
			if err != nil {
				return fmt.Errorf("code_finder_rules: %w", err)
			}
			c.CodeFinderRules = rules
			c.compiledCodeFinder = nil
		case "subfilter":
			s, ok := val.(string)
			if !ok {
				return errors.New("yaml: subfilter must be string")
			}
			c.Subfilter = s
		default:
			return format.UnknownParameterError(c, "yaml", key)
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
