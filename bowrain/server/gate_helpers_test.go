package server

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// deriveShipStates judges every pair of a project and stamps its ship states,
// with nothing left for a later pass.
func deriveShipStates(ctx context.Context, cs platstore.ContentStore, projectID, stream string, gate *termGate, stats *platstore.TranslationDashboardStats) error {
	_, err := applyShipStates(ctx, cs, projectID, stream, gate, stats, math.MaxInt)
	return err
}

// testTermGate is a gate over a terms snapshot, with English originals and no
// voice in force.
func testTermGate(t *testing.T, tb terms.Terminology, termsFP string) *termGate {
	t.Helper()
	g, err := newTermGate(t.Context(), "en", tb, termsFP)
	require.NoError(t, err)
	return g
}

// testGate resolves the gate of a project's main stream for the languages
// named.
func testGate(t *testing.T, s *Server, proj *platstore.Project, wsID string, locales ...model.LocaleID) *termGate {
	t.Helper()
	g, err := s.resolveTermGate(t.Context(), proj, "main", wsID, locales)
	require.NoError(t, err)
	return g
}

// withVoice puts one voice in force for a gate's languages, wherever an item
// sits.
func (g *termGate) withVoice(profile *coreprofile.VoiceProfile, locales ...model.LocaleID) *termGate {
	at := map[voicePlace]gateVoice{}
	for _, l := range locales {
		at[voicePlace{locale: l}] = gateVoice{profile: profile, scorer: jobs.NewVoiceScorer(profile, terms.SourceWordRules(g.concepts, l))}
	}
	g.voices = &gateVoices{at: at}
	return g
}

// demanding is a voice that asks for a perfect score, so one word the terms
// retired puts a translation below its bar.
func demanding(id, scope string) *coreprofile.VoiceProfile {
	return &coreprofile.VoiceProfile{ID: id, Scope: scope, Name: id, MinScore: 100}
}

// retired is a concept whose only word the terms retired. A translation that
// uses the word breaks no rule, and loses one point of its voice score.
func retired(locale model.LocaleID, word string) termtypes.Concept {
	return termtypes.Concept{ID: "retired-" + word, Source: termtypes.TermSourceTerminology,
		Terms: []termtypes.Term{{Text: word, Locale: locale, Status: model.TermDeprecated}}}
}

// retire has the workspace terms retire a French word.
func retire(t *testing.T, s *Server, word string) {
	t.Helper()
	tb, err := s.wsStores.getTerms(t.Context(), "rc")
	require.NoError(t, err)
	require.NoError(t, tb.AddConcept(t.Context(), retired("fr", word)))
}

// recordVoiceScore puts a score of a French translation on record, as a job does
// for the text it drafted.
func recordVoiceScore(t *testing.T, s *Server, projID, blockID, profileID string, score int) {
	t.Helper()
	require.NoError(t, s.VoiceStore.StoreScore(t.Context(), &coreprofile.StoredScore{
		ProjectID: projID, Stream: "main", BlockID: blockID, ProfileID: profileID,
		Locale: "fr", Score: score, CheckedAt: time.Now().UTC(),
	}))
}

// assertVoiceShown checks the score and the bar a review surface shows, -1 for
// one it leaves out.
func assertVoiceShown(t *testing.T, wantScore, wantBar int, score, bar *int, what string) {
	t.Helper()
	shown := func(p *int) int {
		if p == nil {
			return -1
		}
		return *p
	}
	assert.Equal(t, wantScore, shown(score), "%s: the voice score", what)
	assert.Equal(t, wantBar, shown(bar), "%s: the voice bar", what)
}
