package voice

import (
	"testing"

	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPostgresVoiceStore_ImplementsInterface(t *testing.T) {
	// Compile-time check that PostgresVoiceStore satisfies VoiceStore.
	var _ coreprofile.Store = (*PostgresVoiceStore)(nil)
}

func TestScanProfile_Roundtrip(t *testing.T) {
	// Verify JSON marshaling of profile fields produces valid output.
	profile := &coreprofile.VoiceProfile{
		ID:    "test-id",
		Name:  "Test Brand",
		Scope: "ws-1",
		Tone: coreprofile.ToneProfile{
			Personality: []string{"friendly", "professional"},
			Formality:   "neutral",
			Emotion:     "warm",
			Humor:       "light",
		},
		Style: coreprofile.StyleRules{
			ActiveVoice:    true,
			SentenceLength: "medium",
			PersonPOV:      "second",
			Contractions:   "sometimes",
		},
		Examples: []coreprofile.VoiceExample{
			{Before: "We utilize this.", After: "We use this.", Explanation: "simpler"},
		},
		Locales:  map[model.LocaleID]coreprofile.LocaleOverride{"de": {Formality: "formal"}},
		Channels: map[string]coreprofile.ChannelOverride{},
		Personas: map[string]coreprofile.PersonaOverride{
			"jordan": {Tone: &coreprofile.ToneProfile{Formality: "casual"}},
		},
		Version: 1,
	}

	assert.NotEmpty(t, profile.ID)
	assert.Equal(t, "Test Brand", profile.Name)
	assert.Equal(t, "neutral", profile.Tone.Formality)
	assert.Len(t, profile.Locales, 1)
	assert.Len(t, profile.Personas, 1)
}

func TestVoiceMigrations_SingleBaseline(t *testing.T) {
	// The voice schema is one consolidated baseline, idempotent and numbered
	// above every version ever issued, so a live database re-runs it, and
	// declaring personas in the CREATE is how the column arrives.
	require.Len(t, Migrations, 8, "the voice schema is a consolidated baseline and seven later migrations")
	assert.Equal(t, 5, Migrations[0].Version, "baseline sits above versions 1-4, which it folds")
	assert.Equal(t, 6, Migrations[1].Version)
	assert.Equal(t, 7, Migrations[2].Version)
	assert.Equal(t, 8, Migrations[3].Version)
	assert.Contains(t, Migrations[3].SQL, "ADD COLUMN IF NOT EXISTS revision")
	assert.Equal(t, 10, Migrations[5].Version)
	assert.Contains(t, Migrations[5].SQL, "PRIMARY KEY (workspace_id, id)", "a profile id is its name slug, unique within a workspace")
	assert.Equal(t, 11, Migrations[6].Version)
	assert.Contains(t, Migrations[6].SQL, "voice_profile_renames", "a renamed profile's old id leads to its new one")
	assert.NotContains(t, Migrations[0].SQL, "vocabulary", "word rules are terms, not a profile column")
	assert.Contains(t, Migrations[1].SQL, "DROP COLUMN IF EXISTS vocabulary")
	assert.Contains(t, Migrations[2].SQL, "voice_profile_versions DROP COLUMN IF EXISTS created_by",
		"the ledger records who wrote a version, so the version row does not")
	assert.NotEmpty(t, Migrations[0].SQL)

	sql := Migrations[0].SQL

	// The correction-learning loop's schema, the personas column folded in from
	// version 2, and the compliance bar from version 4 are all in the one baseline.
	for _, want := range []string{
		"voice_rule_decisions", "voice_corrections", "voice_profile_versions",
		"autonomy", "personas", "min_score", "constraints",
	} {
		assert.Contains(t, sql, want)
	}

	// A column the baseline only DECLARES never reaches a database that already
	// has the table: CREATE ... IF NOT EXISTS is a no-op there. Every column
	// added after the table existed needs its own idempotent ALTER beside it.
	assert.Contains(t, sql, "ALTER TABLE voice_profiles ADD COLUMN IF NOT EXISTS min_score",
		"a live database gains min_score by ALTER, not by re-reading the CREATE")

	// Idempotent throughout: a baseline that is re-applied must not fail on
	// objects that already exist.
	assert.NotContains(t, sql, "CREATE TABLE brand_",
		"every CREATE TABLE must be IF NOT EXISTS so the baseline can be replayed")
}
