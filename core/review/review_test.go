package review

import (
	"encoding/json"
	"testing"
	"time"

	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/memory"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDefaultWindowMatchesTheTranslateTool: a reviewer reading the neighbourhood
// reads the neighbourhood the model read, which holds only while the two
// defaults agree.
func TestDefaultWindowMatchesTheTranslateTool(t *testing.T) {
	assert.Equal(t, aitools.DefaultContextWindow, DefaultWindow)
}

func TestMatchOfRendersOnePercentScale(t *testing.T) {
	entry := memory.Entry{
		ID: "m1",
		Variants: map[model.LocaleID][]model.Run{
			"en": {model.TextR("Hello {name}!")},
			"nb": {model.TextR("Hei {name}!")},
		},
	}

	tests := []struct {
		name  string
		match memory.Match
		want  *MemoryMatch
	}{
		{
			name:  "a fraction rounds half up to a percent",
			match: memory.Match{Entry: entry, Score: 0.915, MatchType: memory.MatchFuzzy},
			want:  &MemoryMatch{Score: 92, Kind: "fuzzy", Source: "Hello {name}!", Target: "Hei {name}!"},
		},
		{
			name:  "an exact match reads as 100",
			match: memory.Match{Entry: entry, Score: 1, MatchType: memory.MatchExact},
			want:  &MemoryMatch{Score: 100, Kind: "exact", Source: "Hello {name}!", Target: "Hei {name}!"},
		},
		{
			name: "an answer holding a code carries its runs, so using it keeps the code",
			match: memory.Match{Entry: memory.Entry{
				ID: "coded",
				Variants: map[model.LocaleID][]model.Run{
					"en": {model.TextR("Hello "), model.PhR(model.PlaceholderRun{ID: "1", Equiv: "{name}"})},
					"nb": {model.TextR("Hei "), model.PhR(model.PlaceholderRun{ID: "1", Equiv: "{name}"})},
				},
			}, Score: 1, MatchType: memory.MatchExact},
			// The text names the code for a person, which a save would store
			// as words.
			want: &MemoryMatch{Score: 100, Kind: "exact", Source: "Hello name", Target: "Hei name",
				TargetRuns: []model.Run{model.TextR("Hei "), model.PhR(model.PlaceholderRun{ID: "1", Equiv: "{name}"})}},
		},
		{
			name: "a match with no wording for the target locale is withheld",
			match: memory.Match{Entry: memory.Entry{
				ID:       "half",
				Variants: map[model.LocaleID][]model.Run{"en": {model.TextR("Only the source")}},
			}, Score: 0.9},
			want: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, MatchOf(tc.match, "en", "nb"))
		})
	}
}

// What was approved for a text's words is an answer for it. A text that only
// reads alike is none, and neither is a translation that writes other
// placeholders.
func TestApprovedFor(t *testing.T) {
	tm := memory.NewInMemoryStore()
	for id, pair := range map[string][3]string{
		"settings": {"Open the settings now", "Ouvrez les réglages", "docs"},
		"greeting": {"Hello {{name}}", "Bonjour", "docs"},
		"signin":   {"Sign in", "Connexion", "app"},
	} {
		require.NoError(t, tm.Add(t.Context(), memory.Entry{ID: id, ProjectID: pair[2], HintSrcLang: "en",
			Variants: map[model.LocaleID][]model.Run{"en": {model.TextR(pair[0])}, "fr": {model.TextR(pair[1])}}}))
	}
	docs := &memory.ProjectAllowList{IDs: []string{"docs"}}
	for _, tc := range []struct {
		what, text, want string
		allow            *memory.ProjectAllowList
	}{
		{"the same text", "Open the settings now", "Ouvrez les réglages", nil},
		{"other capitals and punctuation", "open the settings, now!", "Ouvrez les réglages", nil},
		{"one other word", "Open the settings later", "", nil},
		{"a translation without the placeholder", "Hello {{name}}", "", nil},
		{"of a project the reader may view", "Open the settings now", "Ouvrez les réglages", docs},
		{"of a project the reader may not view", "Sign in", "", docs},
	} {
		got, err := ApprovedFor(t.Context(), tm, model.NewBlock("b", tc.text), "en", "fr", "docs", tc.allow)
		require.NoError(t, err)
		if tc.want == "" {
			assert.Nil(t, got, tc.what)
		} else if assert.NotNil(t, got, tc.what) {
			assert.Equal(t, tc.want, got.Target, tc.what)
		}
	}
	got, err := ApprovedFor(t.Context(), nil, model.NewBlock("b", "Sign in"), "en", "fr", "", nil)
	require.NoError(t, err)
	assert.Nil(t, got, "no content memory")
}

func TestPriorVersionOfReadsTheChain(t *testing.T) {
	ctx := t.Context()
	tm := memory.NewInMemoryStore()

	older := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 2, 1, 9, 0, 0, 0, time.UTC)
	require.NoError(t, tm.Add(ctx, chainAnswer("v1", "settings.save", "Save file", "Lagre fil", "fp-old", older)))
	require.NoError(t, tm.Add(ctx, chainAnswer("v2", "settings.save", "Save the file", "Lagre filen", "fp-now", newer)))

	block := &model.Block{
		ID:           "b1",
		Name:         "settings.save",
		Key:          "settings.save",
		Translatable: true,
	}
	block.SetSourceText("Save this file")

	tests := []struct {
		name         string
		fingerprint  string
		wantGoverned bool
	}{
		{name: "the newest answer wins, governed by the context in force", fingerprint: "fp-now", wantGoverned: true},
		{name: "an answer produced under superseded rules is reported ungoverned", fingerprint: "fp-moved"},
		{name: "with no stamp the chain still answers, ungoverned", fingerprint: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			prior := priorVersion(t, tm, "", block, "en", "nb", tc.fingerprint)
			require.NotNil(t, prior)
			assert.Equal(t, "Save the file", prior.Source)
			assert.Equal(t, "Lagre filen", prior.Target)
			assert.Equal(t, "fp-now", prior.ContextFingerprint)
			assert.Equal(t, tc.wantGoverned, prior.Governed)
		})
	}
}

// priorVersion is PriorVersionOf for a memory that can be read.
func priorVersion(t *testing.T, vr memory.VersionReader, project string, b *model.Block, source, target model.LocaleID, fingerprint string) *PriorVersion {
	t.Helper()
	v, err := PriorVersionOf(t.Context(), vr, project, b, source, target, fingerprint)
	require.NoError(t, err)
	return v
}

// Once a text is approved it is the newest answer of its own chain. The version
// before it is what a reviewer reads, and a text that never said anything else
// has none. Another translation of the same words is an earlier version.
func TestPriorVersionOfIsNeverTheTextItself(t *testing.T) {
	at := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	tm := memory.NewInMemoryStore()
	approve := func(id, source, target string, hour int) {
		require.NoError(t, tm.Add(t.Context(), chainAnswer(id, "settings.save", source, target, "fp", at.Add(time.Duration(hour)*time.Hour))))
	}
	prior := func(source, target string) string {
		b := &model.Block{ID: "b1", Key: "settings.save", Translatable: true}
		b.SetSourceText(source)
		b.SetTargetText("nb", target)
		if v := priorVersion(t, tm, "", b, "en", "nb", "fp"); v != nil {
			return v.Source + " > " + v.Target
		}
		return ""
	}
	approve("v1", "Save file", "Lagre fil", 0)
	assert.Empty(t, prior("Save file", "Lagre fil"), "it has no earlier version")
	assert.Equal(t, "Save file > Lagre fil", prior("Save the file", "Lagre filen"), "written, not approved yet")
	approve("v2", "Save the file", "Lagre filen", 1)
	assert.Equal(t, "Save file > Lagre fil", prior("Save the file", "Lagre filen"), "approved")
	approve("v3", "Save the file", "Lagre filen", 2) // the same pair, approved at another point
	assert.Equal(t, "Save file > Lagre fil", prior("Save the file", "Lagre filen"))
	assert.Equal(t, "Save the file > Lagre filen", prior("Save the file", "Lagre dokumentet"))
}

// The earlier version is the newest one in the language under review, whatever
// another language approved after it.
func TestPriorVersionOfIsInItsOwnLanguage(t *testing.T) {
	at := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	answer := func(id, source string, hour int, langs ...model.LocaleID) memory.Entry {
		e := chainAnswer(id, "settings.save", source, "", "fp-"+id, at.Add(time.Duration(hour)*time.Hour))
		delete(e.Variants, "nb")
		origin := e.Origins[0]
		e.Origins = nil
		for _, l := range langs {
			e.Variants[l] = []model.Run{model.TextR(string(l) + " for " + source)}
			origin.Locale = l
			e.Origins = append(e.Origins, origin)
		}
		return e
	}
	block := &model.Block{ID: "b1", Key: "settings.save", Translatable: true}
	block.SetSourceText("Save this file")
	for name, entries := range map[string][]memory.Entry{
		"an entry for each language": {answer("1", "Save file", 0, "fr"), answer("2", "Save the file", 1, "de")},
		"an entry for each source":   {answer("1", "Save file", 0, "fr", "de"), answer("2", "Save the file", 1, "de")},
	} {
		t.Run(name, func(t *testing.T) {
			tm := memory.NewInMemoryStore()
			for _, e := range entries {
				require.NoError(t, tm.Add(t.Context(), e))
			}
			french := priorVersion(t, tm, "", block, "en", "fr", "fp-1")
			assert.Equal(t, &PriorVersion{Source: "Save file", Target: "fr for Save file", ContextFingerprint: "fp-1", Governed: true}, french)
			german := priorVersion(t, tm, "", block, "en", "de", "fp-1")
			assert.Equal(t, &PriorVersion{Source: "Save the file", Target: "de for Save the file", ContextFingerprint: "fp-2"}, german)
			assert.Nil(t, priorVersion(t, tm, "", block, "en", "nb", "fp-1"))
		})
	}
}

func TestPriorVersionOfWithoutAChain(t *testing.T) {
	ctx := t.Context()
	tm := memory.NewInMemoryStore()

	t.Run("no reader answers nothing", func(t *testing.T) {
		assert.Nil(t, priorVersion(t, nil, "", &model.Block{ID: "b", Key: "x"}, "en", "nb", ""))
	})

	t.Run("a block with no chain identity asks nothing", func(t *testing.T) {
		assert.Nil(t, priorVersion(t, tm, "", &model.Block{ID: "b"}, "en", "nb", ""))
	})

	t.Run("a chain the corpus has never seen answers nothing", func(t *testing.T) {
		block := &model.Block{ID: "b", Key: "never.written", Translatable: true}
		assert.Nil(t, priorVersion(t, tm, "", block, "en", "nb", ""))
	})

	t.Run("an answer missing one locale is withheld", func(t *testing.T) {
		require.NoError(t, tm.Add(ctx, memory.Entry{
			ID:          "half",
			Unit:        "half.answer",
			HintSrcLang: "en",
			Variants: map[model.LocaleID][]model.Run{
				"en": {model.TextR("Only the source")},
			},
			CreatedAt: time.Now(),
			UpdatedAt: time.Now(),
		}))
		block := &model.Block{ID: "b", Key: "half.answer", Translatable: true}
		assert.Nil(t, priorVersion(t, tm, "", block, "en", "nb", ""))
	})
}

func TestGoverningFingerprintPrefersTheFormatStamp(t *testing.T) {
	stamped := &model.Block{ID: "b", Translatable: true}
	stamped.SetEdition(model.Variant("nb"), model.Edition{Runs: []model.Run{model.TextR("Hei")}, Origin: model.Origin{ContextFingerprint: "fp-file"}})
	bare := &model.Block{ID: "b", Translatable: true}
	bare.SetEdition(model.Variant("nb"), model.Edition{Runs: []model.Run{model.TextR("Hei")}})

	tests := []struct {
		name     string
		block    *model.Block
		recorded string
		want     string
	}{
		{name: "the format's stamp wins", block: stamped, recorded: "fp-record", want: "fp-file"},
		{name: "the record answers when the format keeps none", block: bare, recorded: "fp-record", want: "fp-record"},
		{name: "no stamp anywhere reads as ungoverned", block: bare, want: ""},
		{name: "no block at all still reads the record", block: nil, recorded: "fp-record", want: "fp-record"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, GoverningFingerprint(tc.block, "nb", tc.recorded))
		})
	}
}

// TestContextWireKeys pins the JSON spelling every client reads: the five
// layers by name, and the facts a platform used to spell differently.
func TestContextWireKeys(t *testing.T) {
	score := 74
	c := Context{
		Point:         Point{Path: "content/app.json", Voice: &Voice{Name: "Retail", Guide: "Be brief."}, TermsTotal: 1},
		Neighbourhood: Neighbourhood{Key: "greeting", After: []Neighbour{{Key: "bye", Source: []model.Run{model.TextR("Bye")}, Status: "established"}}, Window: 2},
		History:       History{Match: &MemoryMatch{Score: 88, Kind: "fuzzy", Target: "Hei"}},
		Judgement:     Judgement{AIScore: &score},
		Provenance:    Provenance{ReviewState: "approved", Status: "established", Stale: true},
	}
	raw, err := json.Marshal(c)
	require.NoError(t, err)

	var got map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &got))
	for _, layer := range []string{"point", "neighbourhood", "history", "judgement", "provenance"} {
		assert.Contains(t, got, layer)
	}
	s := string(raw)
	assert.Contains(t, s, `"terms_total":1`)
	assert.Contains(t, s, `"guide":"Be brief."`)
	assert.Contains(t, s, `"status":"established"`)
	assert.Contains(t, s, `"score":88`)
	assert.Contains(t, s, `"kind":"fuzzy"`)
	assert.Contains(t, s, `"review_state":"approved"`)
	assert.Contains(t, s, `"stale":true`)
	assert.Contains(t, s, `"window":2`)
}

// chainAnswer builds one approved answer in a block's version chain.
func chainAnswer(id, unit, source, target, fingerprint string, at time.Time) memory.Entry {
	return memory.Entry{
		ID:          id,
		Unit:        unit,
		HintSrcLang: "en",
		Variants: map[model.LocaleID][]model.Run{
			"en": {model.TextR(source)},
			"nb": {model.TextR(target)},
		},
		Origins:   []memory.Origin{{Source: "tool", AddedAt: at, ContextFingerprint: fingerprint}},
		CreatedAt: at,
		UpdatedAt: at,
	}
}

// The approved translation a person is shown, and can take over, leads where
// the text under review leads.
func TestApprovedForHasTheLinksOfTheText(t *testing.T) {
	link := func(words, address string) []model.Run {
		return []model.Run{
			model.PcOpenR(model.PcOpenRun{ID: "1", Type: "link:hyperlink", Data: "[", Attrs: map[string]string{model.AttrHref: address}}),
			model.TextR(words),
			{PcClose: &model.PcCloseRun{ID: "1", Type: "link:hyperlink", Data: "](" + address + ")"}},
		}
	}
	tm := memory.NewInMemoryStore()
	require.NoError(t, tm.Add(t.Context(), memory.Entry{ID: "m", HintSrcLang: "en", Variants: map[model.LocaleID][]model.Run{
		"en": link("Sign in", "https://a.example/one"), "fr": link("Se connecter", "https://a.example/one"),
	}}))
	b := model.NewBlock("b", "")
	b.SetSourceRuns(link("Sign in", "https://b.example/two"))

	got, err := ApprovedFor(t.Context(), tm, b, "en", "fr", "", nil)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, link("Se connecter", "https://b.example/two"), got.TargetRuns)
	assert.Equal(t, 99, got.Score, "the approval was about another link")
}
