package host

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/surface"
)

// designTokens is a DTCG file as a design system writes one: a body
// typography token whose family and size are aliases, a line width in rem,
// and component limits under groups the slot kinds name.
const designTokens = `{
  "font": {
    "family": {
      "$type": "fontFamily",
      "sans": {"$value": ["Inter", "Helvetica", "sans-serif"]},
      "mono": {"$value": "JetBrains Mono"}
    },
    "size": {
      "$type": "dimension",
      "sm": {"$value": "14px"},
      "md": {"$value": {"value": 16, "unit": "px"}}
    }
  },
  "typography": {
    "$type": "typography",
    "heading": {"$value": {"fontFamily": "{font.family.mono}", "fontSize": "24px"}},
    "body": {"$value": {"fontFamily": "{font.family.sans}", "fontSize": "{font.size.md}", "lineHeight": 1.5}}
  },
  "layout": {
    "content-width": {"$type": "dimension", "$value": "22.5rem"}
  },
  "component": {
    "button": {
      "label": {"max-chars": {"$type": "number", "$value": 18}},
      "maxLines": {"$type": "number", "$value": 1}
    },
    "notificationTitle": {"maxLength": {"$type": "number", "$value": 40}},
    "chip": {"max-chars": {"$value": 12}},
    "tabs": {"lineClamp": {"$value": 2.5}}
  }
}`

func TestProposeSurfaceFromTokens_ReadsTheBodyTextAndComponentLimits(t *testing.T) {
	res, err := ProposeSurfaceFromTokens([]byte(designTokens), "design.tokens.json", SurfaceTokenOptions{ID: "phone", FormFactor: "phone"})
	require.NoError(t, err)
	p := res.Profile
	assert.Equal(t, "phone", p.ID)
	assert.Equal(t, "phone", p.FormFactor)
	require.NotNil(t, p.Measure)
	assert.Equal(t, surface.Measure{WidthPx: 360, FontFamily: "Inter", FontSize: 16}, *p.Measure,
		"the body typography wins over the heading, its aliases are followed, and 22.5rem reads as 360px")
	assert.Equal(t, map[string]surface.Slot{
		"button":             {MaxChars: 18, MaxLines: 1},
		"notification-title": {MaxChars: 40},
		"chip":               {MaxChars: 12},
	}, p.Slots, "a slot kind is read from the outermost group that names one (a button's label is the button), and an open kind is kept as a slug")
	assert.Contains(t, res.Skipped, "component.tabs.lineClamp (not a positive whole number)")

	byField := map[string]SurfaceTokenSource{}
	for _, s := range res.Sources {
		byField[s.Field] = s
	}
	assert.Equal(t, "typography.body", byField["measure.font_family"].Token)
	assert.Equal(t, "layout.content-width", byField["measure.width_px"].Token)
	assert.Contains(t, byField["measure.width_px"].Note, "16px")
	assert.Equal(t, "component.button.label.max-chars", byField["slots.button.max_chars"].Token)
}

// The proposal is a document import reads back, with the token behind each
// number in its comments.
func TestProposeSurfaceFromTokens_WritesWhatImportReads(t *testing.T) {
	res, err := ProposeSurfaceFromTokens([]byte(designTokens), "design.tokens.json", SurfaceTokenOptions{ID: "phone"})
	require.NoError(t, err)
	res.Out = "phone.yaml"
	doc, err := res.Document()
	require.NoError(t, err)
	assert.Contains(t, string(doc), "#   kapi context surface import phone.yaml")
	assert.Contains(t, string(doc), "# measure.font_size = 16, from typography.body")
	back, err := DecodeSurface(doc, "ignored")
	require.NoError(t, err)
	assert.Equal(t, res.Profile, back)
}

func TestProposeSurfaceFromTokens_Refusals(t *testing.T) {
	for _, tc := range []struct {
		name, data, id, want string
	}{
		{"not JSON", `{`, "phone", "read t.json as a design tokens file"},
		{"no tokens", `{"color": {"red": "#f00"}}`, "phone", "contains no design tokens"},
		{"nothing a surface holds", `{"color": {"$type": "color", "red": {"$value": "#f00"}}}`, "phone", "states no font family"},
		{"an id that is not a slug", `{"font": {"$type": "fontFamily", "body": {"$value": "Inter"}}}`, "Design Tokens", "is not a slug"},
		{"an alias to nothing", `{"font": {"$type": "fontFamily", "body": {"$value": "{font.missing}"}}}`, "phone", "states no font family"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ProposeSurfaceFromTokens([]byte(tc.data), "t.json", SurfaceTokenOptions{ID: tc.id})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestKebab(t *testing.T) {
	for in, want := range map[string]string{
		"notificationTitle":  "notification-title",
		"Notification Title": "notification-title",
		"tab_bar":            "tab-bar",
		"button":             "button",
		"h1":                 "h1",
	} {
		assert.Equal(t, want, kebab(in), in)
	}
}
