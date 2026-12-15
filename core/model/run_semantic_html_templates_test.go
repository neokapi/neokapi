package model_test

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// selfClosingElement is a placeholder template that is one element closing
// itself and holds no template field.
var selfClosingElement = regexp.MustCompile(`^<\w[\w-]*(\s+[\w:-]+="[^"{}]*")*\s*/>$`)

// emptyPair matches an element with no content.
var emptyPair = regexp.MustCompile(`<(\w[\w-]*)([^<>/]*)></(\w[\w-]*)>`)

// selfClosing writes each empty element as one that closes itself, the way a
// provider that serialises XML gives it back.
func selfClosing(html string) string {
	return emptyPair.ReplaceAllStringFunc(html, func(pair string) string {
		m := emptyPair.FindStringSubmatch(pair)
		if m[1] != m[3] {
			return pair
		}
		return "<" + m[1] + m[2] + "/>"
	})
}

// TestSemanticHTMLRoundTripsEveryTemplatedType sends a block through the MT
// wire form for every vocabulary type whose HTML template is not a plain
// element. Three kinds are covered. A placeholder template can hold content
// (a tab, a footnote, a JSX variable). A template can hold a field to fill
// ({equiv}, {subType}, {id}). A type can have no placeholder template while a
// format still writes it as a placeholder (a JSX component such as
// <MoreHorizontalIcon />). Each must reach the provider as tags only and read
// back as the runs it was made from.
//
// Each vocabulary file is loaded on its own over the base it extends, because
// a later file can replace a type an earlier one defines (rich-html.json
// replaces the footnote of common-formatting.json), and both templates are in
// use. Each file's own types are the ones checked.
func TestSemanticHTMLRoundTripsEveryTemplatedType(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("vocabularies", "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, files)

	type vocabFile struct {
		Name    string                     `json:"name"`
		Extends *string                    `json:"extends"`
		Types   map[string]json.RawMessage `json:"types"`
		data    []byte
	}
	byName := map[string]vocabFile{}
	for _, file := range files {
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		var v vocabFile
		require.NoError(t, json.Unmarshal(data, &v))
		v.data = data
		byName[v.Name] = v
	}
	// load loads a vocabulary after the chain of vocabularies it extends.
	var load func(reg *model.VocabularyRegistry, name string)
	load = func(reg *model.VocabularyRegistry, name string) {
		v, ok := byName[name]
		require.True(t, ok, "vocabulary %q", name)
		if v.Extends != nil {
			load(reg, *v.Extends)
		}
		require.NoError(t, reg.Load(v.data))
	}

	var phSeen, pcSeen []string
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		reg := model.NewVocabularyRegistry()
		load(reg, name)
		file := name + ".json"
		for _, typeName := range slices.Sorted(maps.Keys(byName[name].Types)) {
			info := reg.Lookup(typeName)
			if ph := info.HTML.Placeholder; !selfClosingElement.MatchString(ph) {
				phSeen = append(phSeen, typeName)
				t.Run(filepath.Base(file)+"/ph/"+typeName, func(t *testing.T) {
					checkSemanticHTMLRoundTrip(t, reg, []model.Run{
						{Text: &model.TextRun{Text: "You have "}},
						{Ph: &model.PlaceholderRun{ID: "1", Type: typeName, SubType: "number", Equiv: "count", Data: "{count}"}},
						{Text: &model.TextRun{Text: " new messages"}},
					})
				})
			}
			if strings.Contains(info.HTML.Open, "{") || strings.Contains(info.HTML.Close, "{") {
				pcSeen = append(pcSeen, typeName)
				t.Run(filepath.Base(file)+"/pc/"+typeName, func(t *testing.T) {
					checkSemanticHTMLRoundTrip(t, reg, []model.Run{
						{Text: &model.TextRun{Text: "Read the "}},
						{PcOpen: &model.PcOpenRun{ID: "1", Type: typeName, SubType: "a", Data: "<0>"}},
						{Text: &model.TextRun{Text: "guide"}},
						{PcClose: &model.PcCloseRun{ID: "1", Type: typeName, SubType: "a", Data: "</0>"}},
						{Text: &model.TextRun{Text: " first"}},
					})
				})
			}
		}
	}
	// The filter must find the templates the MT path sent unexpanded.
	assert.Subset(t, phSeen, []string{"jsx:var", "jsx:node", "jsx:element", "struct:tab", "struct:footnote"})
	assert.Subset(t, pcSeen, []string{"jsx:element"})

	// A JSX catalog holds a component that closes itself and a wrapping
	// element of the same name, <span> <span style={…} /> label</span>: both
	// are sent as <span></span>, and each reads back as what it was.
	t.Run("placeholder and paired code with one element", func(t *testing.T) {
		checkSemanticHTMLRoundTrip(t, newVocabRegistry(t), []model.Run{
			{PcOpen: &model.PcOpenRun{ID: "0", Type: "jsx:element", SubType: "span", Data: "<span>"}},
			{Text: &model.TextRun{Text: " "}},
			{Ph: &model.PlaceholderRun{ID: "2", Type: "jsx:element", SubType: "span", Data: "<span style={swatch} />"}},
			{Text: &model.TextRun{Text: " governed here "}},
			{PcClose: &model.PcCloseRun{ID: "0", Type: "jsx:element", SubType: "span", Data: "</span>"}},
			{PcOpen: &model.PcOpenRun{ID: "4", Type: "jsx:element", SubType: "span", Data: "<span>"}},
			{Ph: &model.PlaceholderRun{ID: "6", Type: "jsx:element", SubType: "span", Data: "<span style={empty} />"}},
			{Text: &model.TextRun{Text: " no content"}},
			{PcClose: &model.PcCloseRun{ID: "4", Type: "jsx:element", SubType: "span", Data: "</span>"}},
		})
	})
	t.Run("placeholder inside a paired code", func(t *testing.T) {
		checkSemanticHTMLRoundTrip(t, newVocabRegistry(t), []model.Run{
			{PcOpen: &model.PcOpenRun{ID: "1", Type: "jsx:element", SubType: "strong", Data: "<1>"}},
			{Ph: &model.PlaceholderRun{ID: "2", Type: "jsx:var", Equiv: "count", Data: "{count}"}},
			{PcClose: &model.PcCloseRun{ID: "1", Type: "jsx:element", SubType: "strong", Data: "</1>"}},
			{Text: &model.TextRun{Text: " signed in"}},
		})
	})
}

func checkSemanticHTMLRoundTrip(t *testing.T, reg *model.VocabularyRegistry, src []model.Run) {
	t.Helper()
	wire := model.RunsSemanticHTML(src, reg)
	assert.NotContains(t, wire, "{", "a template field reached the provider")
	assert.NotContains(t, wire, "count", "placeholder content reached the provider")
	assert.NotContains(t, wire, "\t", "placeholder content reached the provider")
	assert.NotContains(t, wire, "[*]", "placeholder content reached the provider")

	// The provider gives the tags back as sent.
	assert.Equal(t, src, model.ParseRunsSemanticHTML(wire, src, reg), "wire: %s", wire)

	// The provider gives each empty element back closing itself.
	xml := selfClosing(wire)
	assert.Equal(t, src, model.ParseRunsSemanticHTML(xml, src, reg), "reply: %s", xml)
}
