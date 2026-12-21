package html

import (
	"github.com/neokapi/neokapi/core/config"

	coreschema "github.com/neokapi/neokapi/core/schema"
)

// okapiHTMLTransformer converts OkfHtmlFilterConfig specs to HtmlFormatConfig.
// It keeps shared parameters (parser, codeFinder) and drops parameters the
// native reader does not apply: the okapi-only ones, and the element and
// attribute rules (https://github.com/neokapi/neokapi/issues/4915).
type okapiHTMLTransformer struct{}

func (okapiHTMLTransformer) Transform(spec map[string]any) (map[string]any, error) {
	result := make(map[string]any)

	for key, val := range spec {
		switch key {
		// Okapi-only params — drop silently
		case "quoteMode", "quoteModeDefined":
			continue

		// Parser section: keep shared params, drop okapi-only ones
		case "parser":
			m, ok := val.(map[string]any)
			if !ok {
				result[coreschema.SnakeCase(key)] = val
				continue
			}
			cleaned := make(map[string]any)
			for pk, pv := range m {
				switch pk {
				case "assumeWellformed":
					// Go parser always handles malformed HTML — drop
				default:
					cleaned[coreschema.SnakeCase(pk)] = pv
				}
			}
			if len(cleaned) > 0 {
				result[coreschema.SnakeCase(key)] = cleaned
			}

		// Element and attribute rules: the native reader does not apply
		// them yet, and its config refuses them.
		case "elements", "attributes":
			continue

		// Shared params — keep as-is
		default:
			result[coreschema.SnakeCase(key)] = val
		}
	}

	return result, nil
}

func init() {
	config.DefaultTransforms.Register(
		config.OkapiFilterConfigKind("html"), config.FormatConfigKind("html"),
		okapiHTMLTransformer{},
	)
}
