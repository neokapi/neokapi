package profile

import (
	"testing"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stampFor is the stamp of a producer into lang under the voice src.
func stampFor(t *testing.T, src string, lang model.LocaleID) Stamp {
	t.Helper()
	return StampOf(Governance{Profile: ResolveProfile(parsedVoice(t, src), lang, "", "")}, string(lang))
}

const plainVoice = `name: House
tone:
  formality: neutral
`

const norwegianVoice = plainVoice + `locales:
  nb:
    formality: casual
    cultural_notes: Address the reader as "du".
`

// A change of what a voice sets for one language makes the translations into
// that language outdated, and no others.
func TestStamp_ChangeForOneLanguage(t *testing.T) {
	changed := norwegianVoice + `    prohibited_patterns:
      - regex: '\bsynergi\b'
`
	was, now := stampFor(t, norwegianVoice, "nb"), stampFor(t, changed, "nb")
	require.Equal(t, model.LocaleID("nb"), was.VoiceLocale)
	assert.True(t, was.Governs(was.ContextFP, was.VoiceLocale, tool.UnitReviewFeedback{}))
	assert.False(t, now.Governs(was.ContextFP, was.VoiceLocale, tool.UnitReviewFeedback{}))

	wasFR, nowFR := stampFor(t, norwegianVoice, "fr"), stampFor(t, changed, "fr")
	assert.Equal(t, wasFR.ContextFP, nowFR.ContextFP)
	assert.Equal(t, model.LocaleID("fr"), wasFR.VoiceLocale, "a language with no part is recorded too")

	// A part that is added later applies to the translations made without it.
	before, after := stampFor(t, plainVoice, "nb"), stampFor(t, norwegianVoice, "nb")
	assert.False(t, after.Governs(before.ContextFP, before.VoiceLocale, tool.UnitReviewFeedback{}))
}

// A translation with no voice language was made by an earlier version of kapi,
// which left the part of the language out, or its cultural notes. It is current
// under either, and outdated when the rest of the voice changes.
func TestStamp_MadeByAnEarlierVersion(t *testing.T) {
	voice := parsedVoice(t, norwegianVoice)
	leftOut := StampOf(Governance{Profile: ResolveProfile(voice, "", "", "")}, "nb").ContextFP
	noNotes := voice.Clone()
	noNotes.Locales["nb"] = LocaleOverride{Formality: "casual"}
	withoutNotes := StampOf(Governance{Profile: ResolveProfile(noNotes, "nb", "", "")}, "nb").ContextFP

	now := stampFor(t, norwegianVoice, "nb")
	require.NotEqual(t, now.ContextFP, leftOut)
	require.NotEqual(t, now.ContextFP, withoutNotes)
	require.NotEqual(t, leftOut, withoutNotes)
	assert.Equal(t, []string{now.ContextFP, withoutNotes, leftOut}, now.Fingerprints(""))
	assert.Equal(t, []string{now.ContextFP}, now.Fingerprints("nb"))
	for _, fp := range []string{leftOut, withoutNotes} {
		assert.True(t, now.Governs(fp, "", tool.UnitReviewFeedback{}))
		assert.False(t, now.Governs(fp, "nb", tool.UnitReviewFeedback{}), "a translation made for the language has its part")

		// Served again, it keeps what it records.
		stored := blockstore.TargetOverlay{Origin: &model.Origin{ContextFingerprint: fp}}
		got := now.Served(model.Origin{ContextFingerprint: now.ContextFP, VoiceLocale: "nb"}, stored, tool.UnitReviewFeedback{})
		assert.Equal(t, fp, got.ContextFingerprint)
		assert.Empty(t, got.VoiceLocale)
	}

	changed := stampFor(t, `name: House
tone:
  formality: formal
locales:
  nb:
    cultural_notes: Address the reader as "du".
`, "nb")
	assert.False(t, changed.Governs(leftOut, "", tool.UnitReviewFeedback{}))
}

func TestStamp_NoVoice(t *testing.T) {
	s := StampOf(Governance{}, "nb")
	assert.Empty(t, s.VoiceLocale)
	assert.Equal(t, [2]EarlierStamp{}, s.Earlier)
}
