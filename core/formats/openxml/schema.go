package openxml

import (
	"github.com/neokapi/neokapi/core/format/schema"
	coreschema "github.com/neokapi/neokapi/core/schema"
)

// Schema returns the JSON Schema metadata for the OpenXML format's parameters.
func (c *Config) Schema() *schema.FormatSchema {
	return &schema.FormatSchema{
		Title:       "OpenXML Filter",
		Description: "Configuration for the DOCX/PPTX/XLSX format reader/writer",
		Type:        "object",
		FormatMeta: schema.FormatMeta{
			ID:         "openxml",
			Extensions: []string{".docx", ".pptx", ".xlsx"},
			MimeTypes: []string{
				"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
				"application/vnd.openxmlformats-officedocument.presentationml.presentation",
				"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
			},
		},
		Groups: []schema.ParameterGroup{
			{
				ID:    "word",
				Label: "Word Options",
				Fields: []string{
					"translate_doc_properties", "translate_hidden_text",
					"translate_headers_footers", "translate_footnotes",
					"translate_comments", "automatically_accept_revisions",
				},
			},
			{
				ID:    "excel",
				Label: "Excel Options",
				Fields: []string{
					"translate_shared_strings", "translate_shapes",
				},
			},
			{
				ID:    "powerpoint",
				Label: "PowerPoint Options",
				Fields: []string{
					"translate_slide_notes", "translate_slide_masters",
					"translate_hidden_slides", "included_slides",
				},
			},
			{
				ID:    "general",
				Label: "General",
				Fields: []string{
					"translate_charts", "translate_diagrams",
					"aggressive_cleanup", "tab_as_character",
					"ignore_soft_hyphen_tag", "replace_no_break_hyphen_tag",
					"extract_non_translatable_content",
				},
			},
			{
				ID:        "inlineCodes",
				Label:     "Inline Codes",
				Collapsed: true,
				Fields: []string{
					"use_code_finder", "code_finder_rules",
				},
			},
			{
				ID:        "advanced",
				Label:     "Advanced",
				Collapsed: true,
				Fields: []string{
					"complex_field_definitions_to_extract",
					"font_mappings", "extract_run_fonts_info",
				},
			},
		},
		Properties: map[string]schema.PropertySchema{
			// Word options
			"translate_doc_properties": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Translate document properties",
				Default:     true,
				Description: "Extract title, subject, keywords from document properties.",
			}),
			"translate_hidden_text": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Translate hidden text",
				Default:     false,
				Description: "Extract text with the vanish (hidden) property in Word documents.",
			}),
			"translate_headers_footers": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Translate headers and footers",
				Default:     true,
				Description: "Extract text from headers and footers in Word documents.",
			}),
			"translate_footnotes": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Translate footnotes and endnotes",
				Default:     true,
				Description: "Extract footnotes and endnotes from Word documents.",
			}),
			"translate_comments": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Translate comments",
				Default:     true,
				Description: "Extract comment text from Word documents.",
			}),
			"automatically_accept_revisions": schema.Prop(coreschema.PropertySchema{
				Type:    "boolean",
				Title:   "Accept revisions automatically",
				Default: true,
				Description: "Automatically accept tracked changes before extraction. " +
					"When true (default, matching Okapi), inserted runs are kept and " +
					"deleted runs are dropped; rows marked with <w:trPr><w:del/> " +
					"(ECMA-376 §17.13.5.13) are removed entirely; rows marked with " +
					"<w:trPr><w:ins/> (§17.13.5.16) are kept.",
			}),
			// Excel options
			"translate_shared_strings": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Translate shared strings",
				Default:     true,
				Description: "Extract shared strings from Excel workbooks.",
			}),
			// PowerPoint options
			"translate_slide_notes": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Translate slide notes",
				Default:     true,
				Description: "Extract speaker notes in PowerPoint presentations.",
			}),
			"translate_slide_masters": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Translate master slides",
				Default:     false,
				Description: "Extract text from slide masters in PowerPoint.",
			}),
			"translate_hidden_slides": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Translate hidden slides",
				Default:     false,
				Description: "Extract content from hidden slides in PowerPoint.",
			}),
			"translate_charts": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Translate chart text",
				Default:     true,
				Description: "Read the title, the axis titles and other text written in a chart.",
			}),
			"translate_diagrams": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Translate SmartArt text",
				Default:     true,
				Description: "Read the text of SmartArt graphics.",
			}),
			"translate_shapes": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Translate shapes on a sheet",
				Default:     true,
				Description: "Read the text of shapes and text boxes on an Excel sheet.",
			}),
			"included_slides": schema.Prop(coreschema.PropertySchema{
				Type:        "array",
				Title:       "Included slide numbers",
				Description: "Extract only the slides with these numbers. The first slide is 1.",
			}),
			// General options
			"aggressive_cleanup": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Aggressive code cleanup",
				Default:     true,
				Description: "Strip revision IDs, proofing errors, and other noise before merging runs.",
			}),
			"tab_as_character": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Add tab as character",
				Default:     false,
				Description: "Treat tab elements as tab characters instead of placeholder spans.",
			}),
			"ignore_soft_hyphen_tag": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Ignore soft hyphen tags",
				Default:     false,
				Description: "Ignore soft hyphen tags in the document.",
			}),
			"replace_no_break_hyphen_tag": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Replace no-break hyphen tags",
				Default:     false,
				Description: "Replace no-break hyphen tags with the non-breaking hyphen character.",
			}),
			"extract_non_translatable_content": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Extract non-translatable content",
				Default:     true,
				Description: "If true (default), non-translatable contextual content is surfaced: image/shape alt-text (descr/title on docPr/cNvPr) as content blocks (visible to ingestion/LLM consumers, skipped by machine translation), PowerPoint/Excel comment text as data parts, and the place of each picture, instead of being hidden in opaque skeleton. Disable to keep it opaque.",
			}),
			// Inline codes
			"use_code_finder": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Enable Inline Code Detection",
				Default:     false,
				Description: "Enable pattern-based detection of inline codes (placeholders, tags, etc.).",
			}),
			"code_finder_rules": schema.Prop(coreschema.PropertySchema{
				Type:        "array",
				Title:       "Code Finder Rules",
				Description: "Regex patterns that match inline codes within translatable text.",
				Widget:      "code-finder",
				Visible:     &coreschema.ConditionExpr{Field: "use_code_finder", Eq: true},
			}),
			// Advanced
			"complex_field_definitions_to_extract": schema.Prop(coreschema.PropertySchema{
				Type:        "array",
				Title:       "Complex field definitions to extract",
				Description: "Field instruction prefixes to extract (e.g., \"HYPERLINK\", \"REF\").",
			}),
			"font_mappings": schema.Prop(coreschema.PropertySchema{
				Type:        "object",
				Title:       "Font mappings",
				Description: "Font name to script group mapping (e.g., \"MS Gothic\": \"ja\").",
			}),
			"extract_run_fonts_info": schema.Prop(coreschema.PropertySchema{
				Type:        "boolean",
				Title:       "Extract run fonts info",
				Default:     false,
				Description: "Emit font metadata as annotations on blocks.",
			}),
		},
	}
}
