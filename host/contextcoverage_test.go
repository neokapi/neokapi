package host_test

import (
	"strings"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/memory"
)

// candidateRules is one proposal the project has accumulated and nobody has
// decided on.
func candidateRules() []coreprofile.TermRule {
	return []coreprofile.TermRule{{Term: "utilise", Replacement: "use"}}
}

// What an answer with nothing in it says.
//
// A project that has recorded nothing is the ordinary first hour. The answer
// for a location in one used to be four lines of caveats, which an assistant
// read as "there is nothing here" and carried on without the project's context
// for the rest of the session. These hold the answer to saying, plainly, that
// it is empty and what is worth noticing while the work is done.

func TestContextPointCoverageCountsWhatStandsBehindTheAnswer(t *testing.T) {
	proj := pointRecipe(t, "")
	req := host.ContextPointRequest{Path: "docs/guide.md"}

	tests := []struct {
		name string
		src  host.ContextPointSources
		want host.ContextCoverage
	}{
		{
			name: "no voice and no terms is empty",
			src:  host.ContextPointSources{},
			want: host.CoverageEmpty,
		},
		{
			name: "a voice and no terms is thin",
			src:  host.ContextPointSources{Voice: pointVoice()},
			want: host.CoverageThin,
		},
		{
			name: "terms and no voice is thin",
			src:  host.ContextPointSources{Concepts: pointConcepts()},
			want: host.CoverageThin,
		},
		{
			name: "both is covered",
			src:  host.ContextPointSources{Voice: pointVoice(), Concepts: pointConcepts()},
			want: host.CoverageCovered,
		},
		{
			// A candidate is evidence that someone looked here, so the answer
			// stops saying nothing has been recorded. It confirms nothing, so
			// it never reaches covered on its own.
			name: "candidates alone lift empty to thin",
			src: host.ContextPointSources{
				Rules: contextop.Resolution{Advisory: candidateRules()},
			},
			want: host.CoverageThin,
		},
		{
			name: "candidates beside a voice stay thin",
			src: host.ContextPointSources{
				Voice: pointVoice(),
				Rules: contextop.Resolution{Advisory: candidateRules()},
			},
			want: host.CoverageThin,
		},
		{
			// A confirmed rule was decided on and holds, so it counts like the
			// terms store does.
			name: "a confirmed rule beside a voice is covered",
			src: host.ContextPointSources{
				Voice: pointVoice(),
				Rules: contextop.Resolution{Binding: candidateRules()},
			},
			want: host.CoverageCovered,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := resolveAt(t, proj, req, tc.src)
			assert.Equal(t, tc.want, res.Coverage)
		})
	}
}

func TestContextPointTeachesWhenItIsEmpty(t *testing.T) {
	proj := pointRecipe(t, "")
	res := resolveAt(t, proj, host.ContextPointRequest{Path: "docs/guide.md"}, host.ContextPointSources{})
	require.Equal(t, host.CoverageEmpty, res.Coverage)

	notes := strings.Join(res.Notes, "\n")
	assert.Contains(t, notes, "records nothing for this location",
		"an empty answer says so rather than leaving a caller to infer it")
	assert.Contains(t, notes, "who the text addresses",
		"and says what is worth noticing, so the next answer is better than this one")

	// The teaching leads, behind nothing but a freshness note.
	assert.Contains(t, res.Notes[0], "records nothing for this location")

	// It states no rule. A project that holds none must not be handed one.
	assert.Empty(t, res.Terms)
	assert.Nil(t, res.Voice)
	assert.NotContains(t, notes, "must", "the note describes what to notice and prescribes nothing")

	text := renderAnswer(t, res)
	assert.Contains(t, text, "Nothing is recorded for this file yet.",
		"the text rendering says the answer is empty")
	assert.Contains(t, text, "context_note", "and how to make the next one better")
}

// TestContextPointNamesACandidateAsACandidate: an answer that mentioned a
// proposal beside the rules in force would be handing a writer a rule the
// project has not agreed to.
func TestContextPointNamesASuggestionAsASuggestion(t *testing.T) {
	proj := pointRecipe(t, "")
	res := resolveAt(t, proj, host.ContextPointRequest{Path: "docs/guide.md"},
		host.ContextPointSources{Rules: contextop.Resolution{Advisory: candidateRules()}})

	require.Equal(t, host.CoverageThin, res.Coverage,
		"a candidate is evidence someone looked, so the answer is no longer empty")
	notes := strings.Join(res.Notes, "\n")
	assert.Contains(t, notes, "1 suggested rule")
	assert.Contains(t, notes, "kept or dropped")
	assert.NotContains(t, notes, "records nothing for this location")
}

func TestContextPointSaysNothingExtraWhenItIsCovered(t *testing.T) {
	proj := pointRecipe(t, "")
	res := resolveAt(t, proj, host.ContextPointRequest{Path: "docs/guide.md"},
		host.ContextPointSources{Voice: pointVoice(), Concepts: pointConcepts()})

	require.Equal(t, host.CoverageCovered, res.Coverage)
	for _, note := range res.Notes {
		assert.NotContains(t, note, "who the text addresses",
			"an answer with context behind it does not lecture the caller about collecting some")
	}
}

func TestContextSearchCoverageCountsWhatItFound(t *testing.T) {
	tests := []struct {
		name string
		src  host.ContextSearchSources
		want host.ContextCoverage
	}{
		{name: "nothing found is empty", src: host.ContextSearchSources{}, want: host.CoverageEmpty},
		{
			name: "terms alone is thin",
			src: host.ContextSearchSources{
				Terms: fakeTerms{concepts: []termtypes.Concept{renameConcept()}},
			},
			want: host.CoverageThin,
		},
		{
			name: "terms and prior wording is covered",
			src: host.ContextSearchSources{
				Terms: fakeTerms{concepts: []termtypes.Concept{renameConcept()}},
				Memory: fakeMemory{entries: []memory.Entry{{
					ID:          "m1",
					HintSrcLang: model.LocaleEnglish,
					Variants: map[model.LocaleID][]model.Run{
						model.LocaleEnglish: {{Text: &model.TextRun{Text: "Drag a gadget onto the dashboard."}}},
					},
				}}},
			},
			want: host.CoverageCovered,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res, err := host.SearchContext(t.Context(), tc.src, host.ContextSearchRequest{Query: "widget"})
			require.NoError(t, err)
			assert.Equal(t, tc.want, res.Coverage)
		})
	}
}

func TestContextSearchTeachesWhenItFindsNothing(t *testing.T) {
	res, err := host.SearchContext(t.Context(), host.ContextSearchSources{},
		host.ContextSearchRequest{Query: "widget"})
	require.NoError(t, err)

	require.Equal(t, host.CoverageEmpty, res.Coverage)
	notes := strings.Join(res.Notes, "\n")
	assert.Contains(t, notes, `records nothing about "widget"`,
		"the note names what was asked, so a caller holding two answers can tell them apart")
	assert.Contains(t, notes, "who the text addresses")
	assert.Empty(t, res.Terms)
	assert.Empty(t, res.Precedent)
}
