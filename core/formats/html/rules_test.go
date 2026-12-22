package html_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/neokapi/neokapi/core/format"
	htmlfmt "github.com/neokapi/neokapi/core/formats/html"
	"github.com/neokapi/neokapi/core/internal/testutil"
	"github.com/neokapi/neokapi/core/model"
)

// ruleConfig reads a recipe's HTML format config from YAML.
func ruleConfig(t *testing.T, src string) *htmlfmt.Config {
	t.Helper()
	cfg := &htmlfmt.Config{}
	if src == "" {
		return cfg
	}
	var values map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(src), &values))
	require.NoError(t, cfg.ApplyMap(values))
	return cfg
}

// ruleRead reads input with cfg on the tokenizer path (skeleton) or the DOM
// path, and returns the parts and, for the tokenizer path, the store.
func ruleRead(t *testing.T, cfg *htmlfmt.Config, input string, skeleton bool) ([]*model.Part, *format.SkeletonStore) {
	t.Helper()
	reader := htmlfmt.NewReader()
	require.NoError(t, reader.SetConfig(cfg))
	var store *format.SkeletonStore
	if skeleton {
		store = format.NewMemorySkeletonStore()
		reader.SetSkeletonStore(store)
	}
	require.NoError(t, reader.Open(t.Context(), testutil.RawDocFromString(input, model.LocaleEnglish)))
	parts := testutil.CollectParts(t, reader.Read(t.Context()))
	require.NoError(t, reader.Close())
	return parts, store
}

// texts returns "name: text" for every translatable block, text with its
// codes.
func texts(parts []*model.Part) []string {
	out := []string{}
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok && b.Translatable {
			out = append(out, b.Name+": "+model.RenderRunsWithData(b.SourceRuns()))
		}
	}
	return out
}

// plainTexts returns the text of every translatable block without its codes:
// the two read paths write a code's data apart (a self-closing slash, an
// attribute value or its reference).
func plainTexts(parts []*model.Part) []string {
	out := []string{}
	for _, p := range parts {
		if b, ok := p.Resource.(*model.Block); ok && b.Translatable {
			out = append(out, model.RunsText(b.SourceRuns()))
		}
	}
	return out
}

// writeTargets writes parts through the skeleton with every translatable
// block's text upper-cased as its French target.
func writeTargets(t *testing.T, cfg *htmlfmt.Config, store *format.SkeletonStore, parts []*model.Part) string {
	t.Helper()
	for _, p := range parts {
		b, ok := p.Resource.(*model.Block)
		if !ok || !b.Translatable {
			continue
		}
		src := b.SourceRuns()
		tr := make([]model.Run, len(src))
		for i, r := range src {
			tr[i] = r
			if r.Text != nil {
				tr[i].Text = &model.TextRun{Text: strings.ToUpper(r.Text.Text)}
			}
		}
		b.SetTargetRuns(model.LocaleFrench, tr)
	}
	writer := htmlfmt.NewWriter()
	writer.SetConfig(cfg)
	writer.SetSkeletonStore(store)
	writer.SetLocale(model.LocaleFrench)
	var buf bytes.Buffer
	require.NoError(t, writer.SetOutputWriter(&buf))
	require.NoError(t, writer.Write(t.Context(), testutil.PartsToChannel(parts)))
	require.NoError(t, writer.Close())
	return buf.String()
}

// Each rule type and condition, read on both paths, and written back.
func TestElementAndAttributeRules(t *testing.T) {
	cases := []struct {
		name   string
		config string
		input  string
		// want is the tokenizer path's blocks, "name: text" with codes. The
		// DOM path must read the same text.
		want []string
		// before is the tokenizer path's blocks with no config, when the
		// rule changes them.
		before []string
		// written is a fragment the translated output holds.
		written string
	}{
		{
			name:    "INLINE makes a custom element a code in the text around it",
			config:  "elements:\n  my-icon: {rule_types: [INLINE]}\n",
			input:   `<html><body><div>Press <my-icon>x</my-icon> now</div></body></html>`,
			before:  []string{"div/text(): Press", "div/my-icon: x", "div/text()#2: now"},
			want:    []string{"div: Press <my-icon>x</my-icon> now"},
			written: `<div>PRESS <my-icon>X</my-icon> NOW</div>`,
		},
		{
			name:    "TEXTUNIT makes an inline element a block of its own",
			config:  "elements:\n  span: {rule_types: [TEXTUNIT]}\n",
			input:   `<html><body><div>Hello <span>World</span></div></body></html>`,
			before:  []string{"div: Hello <span>World</span>"},
			want:    []string{"div/text(): Hello", "div/span: World"},
			written: `<span>WORLD</span>`,
		},
		{
			name:    "GROUP makes an element a container",
			config:  "elements:\n  section: {rule_types: [GROUP]}\n",
			input:   `<html><body><section>Intro text</section></body></html>`,
			before:  []string{"section: Intro text"},
			want:    []string{"section/text(): Intro text"},
			written: `<section>INTRO TEXT</section>`,
		},
		{
			name:    "EXCLUDE with an EQUALS condition",
			config:  "elements:\n  div: {rule_types: [EXCLUDE], conditions: [class, EQUALS, notranslate]}\n",
			input:   `<html><body><div class="notranslate"><p>Skip</p></div><div class="x"><p>Keep</p></div></body></html>`,
			before:  []string{"div/p: Skip", "div#2/p: Keep"},
			want:    []string{"div#2/p: Keep"},
			written: `<div class="notranslate"><p>Skip</p></div><div class="x"><p>KEEP</p></div>`,
		},
		{
			name:   "EXCLUDE with a MATCHES condition",
			config: "elements:\n  div: {rule_types: [EXCLUDE], conditions: [class, MATCHES, 'no-.*']}\n",
			input:  `<html><body><div class="no-mt"><p>Skip</p></div><div class="mt"><p>Keep</p></div></body></html>`,
			want:   []string{"div#2/p: Keep"},
		},
		{
			name:   "EXCLUDE with a NOT_EQUALS condition on a list",
			config: "elements:\n  div: {rule_types: [EXCLUDE], conditions: [lang, NOT_EQUALS, [en, en-US]]}\n",
			input:  `<html><body><div lang="EN-us"><p>Keep</p></div><div lang="de"><p>Skip</p></div><div><p>Skip too</p></div></body></html>`,
			want:   []string{"div/p: Keep"},
		},
		{
			name:    "INCLUDE inside an excluded element",
			config:  "elements:\n  div: {rule_types: [EXCLUDE], conditions: [class, EQUALS, notranslate]}\n  p: {rule_types: [INCLUDE], conditions: [class, EQUALS, keep]}\n",
			input:   `<html><body><div class="notranslate"><p>Skip</p><p class="keep">Keep</p></div></body></html>`,
			want:    []string{"div/p#2: Keep"},
			written: `<p>Skip</p><p class="keep">KEEP</p>`,
		},
		{
			name:    "EXCLUDE on an inline element keeps it as one code",
			config:  "elements:\n  span: {rule_types: [INLINE, EXCLUDE], conditions: [class, EQUALS, brand]}\n",
			input:   `<html><body><p>Try <span class="brand">Acme Cloud</span></p></body></html>`,
			before:  []string{"p: Try <span class=\"brand\">Acme Cloud</span>"},
			want:    []string{"p: Try <span class=\"brand\">Acme Cloud</span>"},
			written: `<p>TRY <span class="brand">Acme Cloud</span></p>`,
		},
		{
			name:    "PRESERVE_WHITESPACE keeps the white space of the text",
			config:  "elements:\n  div: {rule_types: [PRESERVE_WHITESPACE], conditions: [class, EQUALS, verbatim]}\n",
			input:   "<html><body><div class=\"verbatim\">a\n  b</div><div>c\n  d</div></body></html>",
			before:  []string{"div: a b", "div#2: c d"},
			want:    []string{"div: a\n  b", "div#2: c d"},
			written: "<div class=\"verbatim\">A\n  B</div>",
		},
		{
			name:    "ATTRIBUTES_ONLY with translatable attributes",
			config:  "elements:\n  figure: {rule_types: [ATTRIBUTES_ONLY], translatable_attributes: [data-caption]}\n",
			input:   `<html><body><figure data-caption="A chart"><p>Body</p></figure></body></html>`,
			before:  []string{"figure/p: Body"},
			want:    []string{"figure@data-caption: A chart", "figure/p: Body"},
			written: `<figure data-caption="A CHART"><p>BODY</p></figure>`,
		},
		{
			name:    "a translatable attribute under a condition",
			config:  "elements:\n  img: {rule_types: [INLINE], translatable_attributes: {alt: [role, NOT_EQUALS, presentation]}}\n",
			input:   `<html><body><p>A <img alt="Logo"><img alt="Spacer" role="presentation"></p></body></html>`,
			before:  []string{"p/img@alt: Logo", "p/img#2@alt: Spacer", "p: A <img alt=\"\x00BLOCK:tu2\x00\"><img alt=\"\x00BLOCK:tu3\x00\" role=\"presentation\">"},
			want:    []string{"p/img@alt: Logo", "p: A <img alt=\"\x00BLOCK:tu2\x00\"><img alt=\"Spacer\" role=\"presentation\">"},
			written: `<p>A <img alt="LOGO"><img alt="Spacer" role="presentation"></p>`,
		},
		{
			name:    "translatable attributes as alternative conditions",
			config:  "elements:\n  button: {rule_types: [INLINE], translatable_attributes: {value: [[type, EQUALS, submit], [type, EQUALS, reset]]}}\n",
			input:   `<html><body><p><button type="submit" value="Send">S</button><button type="reset" value="Clear">R</button><button type="button" value="x">B</button></p></body></html>`,
			want:    []string{"p/button@value: Send", "p/button#2@value: Clear", "p: <button type=\"submit\" value=\"\x00BLOCK:tu2\x00\">S</button><button type=\"reset\" value=\"\x00BLOCK:tu3\x00\">R</button><button type=\"button\" value=\"x\">B</button>"},
			written: `<button type="submit" value="SEND">S</button><button type="reset" value="CLEAR">R</button><button type="button" value="x">B</button>`,
		},
		{
			name:    "id_attributes name the block",
			config:  "elements:\n  p: {id_attributes: [data-key]}\n",
			input:   `<html><body><p data-key="greeting">Hi</p><p>Bye</p></body></html>`,
			before:  []string{"p: Hi", "p#2: Bye"},
			want:    []string{"greeting-id: Hi", "p#2: Bye"},
			written: `<p data-key="greeting">HI</p>`,
		},
		{
			name:    "ATTRIBUTE_TRANS on every element except some",
			config:  "attributes:\n  aria-label: {rule_types: [ATTRIBUTE_TRANS], all_elements_except: [span]}\n",
			input:   `<html><body><nav aria-label="Main"><p>A</p></nav><p>B <span aria-label="no">c</span></p></body></html>`,
			before:  []string{"nav/p: A", "p: B <span aria-label=\"no\">c</span>"},
			want:    []string{"nav@aria-label: Main", "nav/p: A", "p: B <span aria-label=\"no\">c</span>"},
			written: `<nav aria-label="MAIN">`,
		},
		{
			name:    "ATTRIBUTE_TRANS on only some elements, under a condition",
			config:  "attributes:\n  data-tip: {rule_types: [ATTRIBUTE_TRANS], only_these_elements: [abbr], conditions: [lang, EQUALS, en]}\n",
			input:   `<html><body><p><abbr data-tip="HyperText" lang="en">HTML</abbr> <abbr data-tip="x">CSS</abbr> <em data-tip="y">z</em></p></body></html>`,
			want:    []string{"p/abbr@data-tip: HyperText", "p: <abbr data-tip=\"\x00BLOCK:tu2\x00\" lang=\"en\">HTML</abbr> <abbr data-tip=\"x\">CSS</abbr> <em data-tip=\"y\">z</em>"},
			written: `<abbr data-tip="HYPERTEXT" lang="en">HTML</abbr>`,
		},
		{
			name:   "ATTRIBUTE_ID on every element",
			config: "attributes:\n  data-key: {rule_types: [ATTRIBUTE_ID]}\n",
			input:  `<html><body><h1 data-key="title">Welcome</h1></body></html>`,
			before: []string{"h1: Welcome"},
			want:   []string{"title-id: Welcome"},
		},
		{
			name:    "a recipe rule replaces a default one",
			config:  "elements:\n  img: {rule_types: [INLINE]}\n",
			input:   `<html><body><p>See <img src="a.png" alt="A chart"></p></body></html>`,
			before:  []string{"p/img@alt: A chart", "p: See <img src=\"a.png\" alt=\"\x00BLOCK:tu2\x00\">"},
			want:    []string{"p: See <img src=\"a.png\" alt=\"A chart\">"},
			written: `<p>SEE <img src="a.png" alt="A chart"></p>`,
		},
		{
			name:   "a default attribute rule narrowed",
			config: "attributes:\n  title: {rule_types: [ATTRIBUTE_TRANS], only_these_elements: [abbr]}\n",
			input:  `<html><body><p title="Tip">Text <abbr title="World Wide Web">WWW</abbr></p></body></html>`,
			before: []string{"p@title: Tip", "p/abbr@title: World Wide Web", "p: Text <abbr title=\"\x00BLOCK:tu3\x00\">WWW</abbr>"},
			want:   []string{"p/abbr@title: World Wide Web", "p: Text <abbr title=\"\x00BLOCK:tu2\x00\">WWW</abbr>"},
		},
		{
			name:    "an empty rule removes a default one",
			config:  "elements:\n  \"'.*'\": {}\n",
			input:   `<html><body><p translate="no">Brand</p></body></html>`,
			before:  []string{},
			want:    []string{"p: Brand"},
			written: `<p translate="no">BRAND</p>`,
		},
		{
			name:   "a regular expression names elements",
			config: "elements:\n  \"'h[1-6]'\": {rule_types: [EXCLUDE]}\n",
			input:  `<html><body><h1>Skip</h1><h3>Skip</h3><p>Keep</p></body></html>`,
			want:   []string{"p: Keep"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.before != nil {
				parts, _ := ruleRead(t, ruleConfig(t, ""), tc.input, true)
				assert.Equal(t, tc.before, texts(parts), "without the rule")
			}

			cfg := ruleConfig(t, tc.config)
			parts, store := ruleRead(t, cfg, tc.input, true)
			assert.Equal(t, tc.want, texts(parts), "tokenizer path")

			domParts, _ := ruleRead(t, cfg, tc.input, false)
			assert.Equal(t, plainTexts(parts), plainTexts(domParts), "DOM path")

			// An unedited write is the input, byte for byte.
			unedited, store2 := ruleRead(t, cfg, tc.input, true)
			w := htmlfmt.NewWriter()
			w.SetConfig(cfg)
			w.SetSkeletonStore(store2)
			var buf bytes.Buffer
			require.NoError(t, w.SetOutputWriter(&buf))
			require.NoError(t, w.Write(t.Context(), testutil.PartsToChannel(unedited)))
			require.NoError(t, w.Close())
			assert.Equal(t, tc.input, buf.String(), "unedited round trip")

			if tc.written != "" {
				assert.Contains(t, writeTargets(t, cfg, store, parts), tc.written, "translated output")
			}
		})
	}
}

// Writable and read-only attributes are recorded as block properties, beside
// the identifier.
func TestWritableAndReadOnlyAttributesAreBlockProperties(t *testing.T) {
	cfg := ruleConfig(t, "elements:\n  p:\n    writable_localizable_attributes: [data-href]\n    read_only_localizable_attributes: {data-ver: [class, EQUALS, doc]}\n")
	input := `<html><body><p id="intro" dir="ltr" data-href="/en/" data-ver="3" class="doc">Text</p><p data-ver="4">Other</p></body></html>`
	for _, skeleton := range []bool{true, false} {
		parts, _ := ruleRead(t, cfg, input, skeleton)
		var props []map[string]string
		for _, p := range parts {
			if b, ok := p.Resource.(*model.Block); ok {
				props = append(props, b.Properties)
			}
		}
		require.Len(t, props, 2)
		assert.Equal(t, map[string]string{"id": "intro", "dir": "ltr", "data-href": "/en/", "data-ver": "3"}, props[0])
		assert.Empty(t, props[1])
	}
}
