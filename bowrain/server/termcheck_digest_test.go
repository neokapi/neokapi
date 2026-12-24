package server

import (
	"slices"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/terms"
)

// digestOf snapshots concepts the way a ship pass does and returns the digest
// the gate fingerprint carries.
func digestOf(t *testing.T, concepts ...termtypes.Concept) string {
	t.Helper()
	tb := &testTermStore{terms.NewInMemoryStore()}
	for _, c := range concepts {
		require.NoError(t, tb.AddConcept(t.Context(), c))
	}
	snap, err := readTermSnapshot(t.Context(), tb)
	require.NoError(t, err)
	require.NotEmpty(t, snap.fp, "a snapshot holding concepts digests to something")
	return snap.fp
}

// kapiConcept is one product name, with the do-not-translate flag under test.
func kapiConcept(doNotTranslate bool) termtypes.Concept {
	return termtypes.Concept{
		ID:             "c-kapi",
		Source:         termtypes.TermSourceTerminology,
		DoNotTranslate: doNotTranslate,
		Terms:          []termtypes.Term{{Text: "kapi", Locale: "en", Status: model.TermPreferred}},
	}
}

// Marking a concept do-not-translate changes the gate's result for
// unchanged content, so it must change the digest. Without this, merging the
// governed change-set that sets the flag left every stored verdict in place and
// the next pass counted answers computed under the old predicate.
func TestSnapshotDigestMovesWithDoNotTranslate(t *testing.T) {
	assert.NotEqual(t, digestOf(t, kapiConcept(false)), digestOf(t, kapiConcept(true)),
		"the flag determines whether a target must keep the term, so it is governance the digest covers")
}

// Declared forms widen what satisfies a rule, so a synced forms edit changes
// the gate's answer for content nobody touched.
func TestSnapshotDigestMovesWithForms(t *testing.T) {
	bare := termtypes.Concept{
		ID:     "c-alert",
		Source: termtypes.TermSourceTerminology,
		Terms: []termtypes.Term{
			{Text: "alert", Locale: "en", Status: model.TermPreferred},
			{Text: "varsel", Locale: "nb", Status: model.TermPreferred},
		},
	}
	withForms := termtypes.Concept{
		ID:     "c-alert",
		Source: termtypes.TermSourceTerminology,
		Terms: []termtypes.Term{
			{Text: "alert", Locale: "en", Status: model.TermPreferred},
			{Text: "varsel", Locale: "nb", Status: model.TermPreferred, Forms: []string{"varsler"}},
		},
	}

	assert.NotEqual(t, digestOf(t, bare), digestOf(t, withForms),
		"a declared form changes which targets pass, so it is governance the digest covers")
}

// A concept that only advises costs a voice score less than one that fails, and
// one held to a part of a text applies to other words, so both reach the digest.
func TestSnapshotDigestMovesWithHowAWordRuleWeighs(t *testing.T) {
	advisory := kapiConcept(false)
	advisory.Advisory = true
	headings := kapiConcept(false)
	headings.SetTextScope("heading")

	fps := []string{digestOf(t, kapiConcept(false)), digestOf(t, advisory), digestOf(t, headings)}
	assert.Len(t, slices.Compact(slices.Sorted(slices.Values(fps))), len(fps))
}

// A channel or a persona selects the overrides a voice is resolved with, so
// binding one retires the verdicts of the content it applies to.
func TestGateFingerprintMovesWithTheVoiceScope(t *testing.T) {
	at := func(collection, channel string) string {
		bindings := map[string]string{coreprofile.PropertyProfileID: "house"}
		if channel != "" {
			bindings[coreprofile.PropertyChannel] = channel
		}
		house := gateVoice{profile: demanding("house", "ws")}
		g := testTermGate(t, nil, "")
		g.voices = &gateVoices{
			at:    map[voicePlace]gateVoice{{locale: "fr"}: house, {collection: "col-own", locale: "fr"}: house},
			bound: map[string]bool{"col-own": true},
			scope: map[string]string{"col-own": voiceScopeOf(voicescope.Rows{Collection: &platstore.Collection{ConnectorConfig: bindings}})},
		}
		return g.fingerprint(collection, []string{"fr"})
	}
	assert.NotEqual(t, at("col-own", ""), at("col-own", "email"))
	assert.Equal(t, at("", ""), at("", "email"), "the stream's own content is judged as before")
}

// The digest is not a free-standing value: it rides in the gate fingerprint,
// which is what decides whether a stored verdict may be counted instead of
// recomputed.
func TestGateFingerprintCarriesTheTermsDigest(t *testing.T) {
	plain := testTermGate(t, nil, digestOf(t, kapiConcept(false)))
	kept := testTermGate(t, nil, digestOf(t, kapiConcept(true)))

	assert.NotEqual(t,
		plain.fingerprint("", []string{"fr"}),
		kept.fingerprint("", []string{"fr"}),
		"a flag change reaches the fingerprint, so stored verdicts are recomputed")
}

// A digest that ignored the concepts entirely would still differ run to run if
// it folded in anything incidental. Two snapshots of the same concepts agree,
// which is what makes a stored verdict reusable at all.
func TestSnapshotDigestIsStableForUnchangedConcepts(t *testing.T) {
	first := digestOf(t, kapiConcept(true))
	second := digestOf(t, kapiConcept(true))

	assert.Equal(t, first, second,
		"two snapshots of the same concepts digest alike, so a verdict stays reusable")
}

// A place with no voice, one whose voice cannot be used and one whose voice can
// are three governances, for the stream and for a collection with a voice of
// its own. A verdict judged where nothing governed must not count where a voice
// is bound that nobody could read.
func TestGateFingerprintTellsAnUnusableVoiceFromNone(t *testing.T) {
	const loc = model.LocaleID("fr")
	voices := []struct {
		name string
		at   gateVoice
	}{
		{"no voice", gateVoice{}},
		{"an unusable voice", gateVoice{unusable: true, why: "the workspace does not hold it"}},
		{"a usable voice", gateVoice{profile: demanding("house", "ws")}},
	}
	for _, collection := range []string{"", "col-own"} {
		seen := map[string]string{}
		for _, v := range voices {
			g := testTermGate(t, nil, "")
			g.voices = &gateVoices{
				at:    map[voicePlace]gateVoice{{locale: loc}: {}, {collection: collection, locale: loc}: v.at},
				bound: map[string]bool{"col-own": true},
			}
			fp := g.fingerprint(collection, []string{string(loc)})
			assert.Empty(t, seen[fp], "collection %q: %s reads as %s", collection, v.name, seen[fp])
			seen[fp] = v.name
		}
	}
}
