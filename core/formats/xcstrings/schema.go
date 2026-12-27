package xcstrings

import (
	coreschema "github.com/neokapi/neokapi/core/schema"

	"github.com/neokapi/neokapi/core/format/schema"
)

// Schema returns the JSON Schema metadata for the Apple String Catalog
// format's parameters. The format is schema-driven, so it exposes only a
// couple of behavioural toggles.
func (c *Config) Schema() *schema.FormatSchema {
	return &schema.FormatSchema{
		Title:       "Apple String Catalog",
		Description: "Configuration for the native Apple String Catalog (.xcstrings) reader/writer",
		Type:        "object",
		FormatMeta: schema.FormatMeta{
			ID:         "xcstrings",
			Extensions: []string{".xcstrings"},
			MimeTypes:  []string{"application/json"},
		},
		Groups: []schema.ParameterGroup{
			{
				ID:    "extraction",
				Label: "Extraction",
				Fields: []string{
					"extract_stale", "mark_translated_state", "extract_non_translatable_content",
				},
			},
		},
		Properties: map[string]schema.PropertySchema{
			"extract_stale": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Extract stale entries",
				Default:     true,
				Description: "Emit entries whose extractionState is \"stale\" (the source string no longer appears in the code base) as translatable blocks.",
			}),
			"mark_translated_state": schema.Prop(coreschema.PropertySchema{
				Type:        "string",
				Title:       "State for new translations",
				Default:     "translated",
				Description: "The state of a translation that is added to the catalog, in a language that has none for the string or in an empty value. A translation already in the catalog keeps its state.",
			}),
			"extract_non_translatable_content": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Surface non-translatable content",
				Default:     true,
				Description: "Read the strings marked as not to translate (\"shouldTranslate\" : false), and the developer comment of a stale entry that extract_stale leaves out, as blocks that are not translatable.",
			}),
		},
	}
}
