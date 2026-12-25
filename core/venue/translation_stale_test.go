package venue_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// TestRejectsWording pins the one rule the server shows a translation as
// rejected by and a pull holds one back by.
func TestRejectsWording(t *testing.T) {
	nb := model.EditionKey{Locale: "nb"}
	runs := []model.Run{model.TextR("Slett alt")}
	d := venue.UnitDecision{ReviewState: venue.ReviewStateRejected, Revision: model.RunsRevision(nb, runs)}
	assert.True(t, venue.RejectsWording(d, nb, runs))
	assert.False(t, venue.RejectsWording(d, nb, []model.Run{model.TextR("Ferdig")}), "another wording")
	d.ReviewState = venue.ReviewStateApproved
	assert.False(t, venue.RejectsWording(d, nb, runs), "approved after it")
	d.ReviewState = ""
	assert.False(t, venue.RejectsWording(d, nb, runs), "taken back")
	assert.False(t, venue.RejectsWording(venue.UnitDecision{ReviewState: venue.ReviewStateRejected}, nb, runs), "a rejection that names no wording")
}

// TestTranslationStale pins the one rule the server shows a translation as
// stale by and a pull holds one back by.
func TestTranslationStale(t *testing.T) {
	nb := model.EditionKey{Locale: "nb"}
	runs := []model.Run{model.TextR("Slett alt")}
	revisionOf := func(source string) string { return venue.SourceRevision(model.NewBlock("", source), "en") }
	now, earlier := revisionOf("Done"), revisionOf("Delete all")
	about := func(state, basis string) venue.UnitDecision {
		return venue.UnitDecision{ReviewState: state, Basis: basis, Revision: model.RunsRevision(nb, runs)}
	}
	aboutAnother := func(basis string) venue.UnitDecision {
		d := about(venue.ReviewStateApproved, basis)
		d.Revision = model.RunsRevision(nb, []model.Run{model.TextR("Ferdig")})
		return d
	}

	for _, tc := range []struct {
		name     string
		madeFrom string // the revision the translation records, "" for none
		status   model.TargetStatus
		decision venue.UnitDecision
		want     bool
	}{
		{name: "nothing records what it was made from"},
		{name: "made from the source as it is now", madeFrom: now},
		{name: "made from an earlier source", madeFrom: earlier, want: true},
		{name: "established, so approved for the source as it is now", madeFrom: earlier, status: model.TargetStatusEstablished},
		{name: "approved for the source as it is now", madeFrom: earlier, decision: about(venue.ReviewStateApproved, now)},
		{name: "approved for the earlier source", madeFrom: earlier, decision: about(venue.ReviewStateApproved, earlier), want: true},
		{name: "another translation approved", madeFrom: earlier, decision: aboutAnother(now), want: true},
		{name: "rejected for the source as it is now", madeFrom: earlier, decision: about(venue.ReviewStateRejected, now), want: true},
		{name: "only its approval names a source, an earlier one", decision: about(venue.ReviewStateApproved, earlier), want: true},
		{name: "only its approval names a source, the present one", decision: about(venue.ReviewStateApproved, now)},
		{name: "an earlier translation approved for the earlier source", decision: aboutAnother(earlier)},
		{name: "a decision that names no translation", decision: venue.UnitDecision{ReviewState: venue.ReviewStateApproved, Basis: earlier}},
		{name: "made from the present source, approved for an earlier one", madeFrom: now, decision: about(venue.ReviewStateApproved, earlier)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &model.Block{ID: "b", Translatable: true, SourceLocale: "en"}
			b.SetSourceText("Done")
			e := model.Edition{Runs: runs, Status: model.Status(tc.status)}
			if tc.madeFrom != "" {
				e.Derived = &model.Derivation{From: model.EditionKey{Locale: "en"}, Rev: tc.madeFrom}
			}
			b.SetTargetEdition(nb, e)
			assert.Equal(t, tc.want, venue.TranslationStale(b, nb, tc.decision, now))
		})
	}

	// The record of a push names the source under no language, and a block
	// whose format declares none does not say that the project's is en.
	b := &model.Block{ID: "b", Translatable: true}
	b.SetSourceText("Done")
	for _, tc := range []struct {
		madeFrom string
		want     bool
	}{{now, false}, {earlier, true}} {
		b.SetTargetEdition(nb, model.Edition{Runs: runs, Derived: &model.Derivation{Rev: tc.madeFrom}})
		assert.Equal(t, tc.want, venue.TranslationStale(b, nb, venue.UnitDecision{}, now))
	}

	b = &model.Block{ID: "b", SourceLocale: "en"}
	b.SetSourceText("Done")
	assert.False(t, venue.TranslationStale(b, nb, venue.UnitDecision{}, now), "a block without the translation")
	assert.False(t, venue.TranslationStale(b, model.EditionKey{}, venue.UnitDecision{}, now), "its source")
}
