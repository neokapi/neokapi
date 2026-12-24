package voice

// Real Postgres-backed coverage for PostgresVoiceStore. These exercise the
// store against a throwaway postgres:16-alpine testcontainer (pgtest), applying
// the brand migrations via NewPostgresVoiceStore, and pin four behaviours the
// thin marshaling tests never touched: profile version archiving, the
// rule-decision promotion round-trip, profile tags, and GetScores' empty-locale
// contract. Skipped in -short unless BOWRAIN_TEST_POSTGRES_URL is set.

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// newVoiceStore returns a PostgresVoiceStore on a fresh, isolated schema with
// the brand migrations already applied (NewPostgresVoiceStore runs them).
func newVoiceStore(t *testing.T) *PostgresVoiceStore {
	t.Helper()
	db := pgtest.NewTestDB(t) // skips under -short without BOWRAIN_TEST_POSTGRES_URL
	store, err := NewPostgresVoiceStore(db)
	require.NoError(t, err)
	return store
}

// newTestProfile builds a minimal but valid VoiceProfile. CreateProfile fills
// ID, Version, and timestamps.
func newTestProfile(ws, name string) *coreprofile.VoiceProfile {
	return &coreprofile.VoiceProfile{
		Scope:       ws,
		Name:        name,
		Description: "desc",
		Tone:        coreprofile.ToneProfile{Personality: []string{"friendly"}, Formality: "neutral"},
		Style:       coreprofile.StyleRules{ActiveVoice: true, SentenceLength: "medium"},
		Examples:    []coreprofile.VoiceExample{},
		CreatedBy:   "tester",
	}
}

// TestPostgresVoiceStore_ProfileVersioning pins that UpdateProfile archives the
// pre-edit state as an immutable ProfileVersion and bumps the live version, and
// that the archived row carries the note describing the edit that superseded it.
func TestPostgresVoiceStore_ProfileVersioning(t *testing.T) {
	store := newVoiceStore(t)
	ctx := t.Context()

	p := newTestProfile("ws-ver", "Acme")
	store = store.InWorkspace(p.Scope)
	require.NoError(t, store.CreateProfile(ctx, p))
	require.NotEmpty(t, p.ID)
	require.Equal(t, 1, p.Version, "CreateProfile pins the baseline at version 1")

	got, err := store.GetProfile(ctx, p.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, got.Version)
	assert.Equal(t, "Acme", got.Name)

	// No versions archived until the first edit.
	versions, err := store.ListProfileVersions(ctx, p.ID)
	require.NoError(t, err)
	assert.Empty(t, versions)

	// First edit: rename and bump. The prior state (name "Acme", version 1) is
	// archived; the live profile becomes version 2.
	p.Name = "Acme Renamed"
	p.VersionNote = "first edit"
	require.NoError(t, store.UpdateProfileAt(ctx, p, revisionOf(t, store, p.ID)))
	assert.Equal(t, 2, p.Version, "UpdateProfile bumps the in-memory version to 2")

	got, err = store.GetProfile(ctx, p.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, got.Version)
	assert.Equal(t, "Acme Renamed", got.Name)

	versions, err = store.ListProfileVersions(ctx, p.ID)
	require.NoError(t, err)
	require.Len(t, versions, 1)
	v1 := versions[0]
	assert.Equal(t, 1, v1.Version)
	assert.Equal(t, "Acme", v1.Snapshot.Name, "archive holds the PRE-edit snapshot")
	assert.Equal(t, 1, v1.Snapshot.Version)
	// The note on the archived version is the note describing the edit that
	// replaced it (UpdateProfile records profile.VersionNote against the row it
	// is archiving), not a note authored when version 1 was created.
	assert.Equal(t, "first edit", v1.Note)

	// GetProfileVersion returns the same archived snapshot by number.
	pv1, err := store.GetProfileVersion(ctx, p.ID, 1)
	require.NoError(t, err)
	assert.Equal(t, "Acme", pv1.Snapshot.Name)

	// Second edit: version 2's state is archived, live becomes version 3.
	p.Name = "Acme Rebrand"
	p.VersionNote = "second edit"
	require.NoError(t, store.UpdateProfileAt(ctx, p, revisionOf(t, store, p.ID)))
	assert.Equal(t, 3, p.Version)

	versions, err = store.ListProfileVersions(ctx, p.ID)
	require.NoError(t, err)
	require.Len(t, versions, 2)
	assert.Equal(t, 2, versions[0].Version, "ListProfileVersions is newest-version-first")
	assert.Equal(t, 1, versions[1].Version)
	assert.Equal(t, "Acme Renamed", versions[0].Snapshot.Name)
	assert.Equal(t, "second edit", versions[0].Note)

	// Missing version and missing profile are surfaced as errors.
	_, err = store.GetProfileVersion(ctx, p.ID, 99)
	require.Error(t, err)

	orphan := newTestProfile("ws-ver", "Ghost")
	orphan.ID = "does-not-exist"
	err = store.UpdateProfileAt(ctx, orphan, "any")
	require.ErrorIs(t, err, ErrProfileNotFound, "an update never creates a profile")
}

// TestPostgresVoiceStore_VersionsCarryNoAuthor pins that a version row records
// what the profile said and never who wrote it: the column is gone from a
// fresh database and from one migrated from a schema that had it. The context
// ledger is the record of who wrote each version.
func TestPostgresVoiceStore_VersionsCarryNoAuthor(t *testing.T) {
	tests := []struct {
		name  string
		setup string
	}{
		{name: "fresh database"},
		{name: "database that had the column", setup: `
			CREATE TABLE voice_profile_versions (
				profile_id TEXT NOT NULL,
				version    INTEGER NOT NULL,
				snapshot   JSONB NOT NULL,
				note       TEXT NOT NULL DEFAULT '',
				created_by TEXT NOT NULL DEFAULT '',
				created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
				PRIMARY KEY (profile_id, version)
			)`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := pgtest.NewTestDB(t)
			ctx := t.Context()
			if tt.setup != "" {
				_, err := db.ExecContext(ctx, tt.setup)
				require.NoError(t, err)
			}
			store, err := NewPostgresVoiceStore(db)
			require.NoError(t, err)

			var columns int
			require.NoError(t, db.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM information_schema.columns
				 WHERE table_schema = current_schema() AND table_name = 'voice_profile_versions' AND column_name = 'created_by'`).
				Scan(&columns))
			assert.Zero(t, columns, "a version row carries no author")

			p := newTestProfile("ws-noauthor", "Acme")
			store = store.InWorkspace(p.Scope)
			require.NoError(t, store.CreateProfile(ctx, p))
			p.Name = "Acme Edited"
			require.NoError(t, store.UpdateProfileAt(ctx, p, revisionOf(t, store, p.ID)))
			versions, err := store.ListProfileVersions(ctx, p.ID)
			require.NoError(t, err)
			require.Len(t, versions, 1)
			assert.Equal(t, "Acme", versions[0].Snapshot.Name)
		})
	}
}

// TestPostgresVoiceStore_MinScoreRoundTrips pins the profile's own compliance bar
// onto every read the store answers. A column missing from the store's column
// list fails no scan; the field comes back zero. ComplianceBar then answers the
// default 80 whatever was authored, and the ship gate judges a min_score-90
// profile at 80. Only a round trip catches it.
func TestPostgresVoiceStore_MinScoreRoundTrips(t *testing.T) {
	store := newVoiceStore(t)
	ctx := t.Context()

	p := newTestProfile("ws-bar", "Strict")
	store = store.InWorkspace(p.Scope)
	p.MinScore = 90
	require.NoError(t, store.CreateProfile(ctx, p))

	got, err := store.GetProfile(ctx, p.ID)
	require.NoError(t, err)
	assert.Equal(t, 90, got.MinScore, "GetProfile must carry the authored bar")
	assert.Equal(t, 90, got.ComplianceBar())

	listed, err := store.ListProfiles(ctx, "ws-bar")
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, 90, listed[0].MinScore, "ListProfiles reads the same columns as GetProfile")

	// An update moves the bar, and clearing it returns the profile to the
	// default rung rather than freezing the last non-zero value.
	p.MinScore = 60
	require.NoError(t, store.UpdateProfileAt(ctx, p, revisionOf(t, store, p.ID)))
	got, err = store.GetProfile(ctx, p.ID)
	require.NoError(t, err)
	assert.Equal(t, 60, got.MinScore)

	p.MinScore = 0
	require.NoError(t, store.UpdateProfileAt(ctx, p, revisionOf(t, store, p.ID)))
	got, err = store.GetProfile(ctx, p.ID)
	require.NoError(t, err)
	assert.Zero(t, got.MinScore)
	assert.Equal(t, coreprofile.DefaultMinScore, got.ComplianceBar())

	// A profile that never set a bar reads back as unset, not as the default
	// baked into the column, the two are different states on the wire.
	plain := newTestProfile("ws-bar", "Default")
	require.NoError(t, store.CreateProfile(ctx, plain))
	got, err = store.GetProfile(ctx, plain.ID)
	require.NoError(t, err)
	assert.Zero(t, got.MinScore)
}

// TestPostgresVoiceStore_RuleDecisions pins the rule-decision persistence
// contract: RecordRuleDecision upserts on (profile_id, term), GetRuleDecision
// matches the term case-insensitively and returns (nil, nil) when absent, and
// ListRuleDecisions is ordered newest-decision-first.
func TestPostgresVoiceStore_RuleDecisions(t *testing.T) {
	store := newVoiceStore(t)
	ctx := t.Context()

	p := newTestProfile("ws-dec", "Acme")
	store = store.InWorkspace(p.Scope)
	require.NoError(t, store.CreateProfile(ctx, p))

	t0 := time.Now().UTC().Truncate(time.Second)

	// Record an approved-but-not-yet-promoted decision.
	require.NoError(t, store.RecordRuleDecision(ctx, &coreprofile.RuleDecision{
		ProfileID:       p.ID,
		Term:            "Utilize",
		Replacement:     "use",
		Dimension:       coreprofile.DimensionVocabulary,
		Status:          coreprofile.RuleDecisionApproved,
		CorrectionCount: 3,
		DecidedBy:       "reviewer",
		DecidedAt:       t0.Add(-time.Minute),
	}))

	// GetRuleDecision matches term case-insensitively (stored "Utilize", queried "utilize").
	got, err := store.GetRuleDecision(ctx, p.ID, "utilize")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, coreprofile.RuleDecisionApproved, got.Status)
	assert.Equal(t, coreprofile.DimensionVocabulary, got.Dimension)
	assert.Equal(t, 3, got.CorrectionCount)

	// Promote the same term: the upsert on (profile_id, term) overwrites in place
	// rather than inserting a second row.
	require.NoError(t, store.RecordRuleDecision(ctx, &coreprofile.RuleDecision{
		ProfileID:       p.ID,
		Term:            "Utilize",
		Replacement:     "use",
		Dimension:       coreprofile.DimensionVocabulary,
		Status:          coreprofile.RuleDecisionPromoted,
		CorrectionCount: 5,
		PromotedVersion: 2,
		ConceptID:       "concept-1",
		DecidedBy:       "reviewer",
		DecidedAt:       t0,
	}))

	got, err = store.GetRuleDecision(ctx, p.ID, "Utilize")
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, coreprofile.RuleDecisionPromoted, got.Status, "upsert overwrote the earlier decision")
	assert.Equal(t, 2, got.PromotedVersion)
	assert.Equal(t, 5, got.CorrectionCount)
	assert.Equal(t, "concept-1", got.ConceptID)

	// A second, distinct term coexists; unknown term returns (nil, nil).
	require.NoError(t, store.RecordRuleDecision(ctx, &coreprofile.RuleDecision{
		ProfileID: p.ID,
		Term:      "leverage",
		Status:    coreprofile.RuleDecisionRejected,
		DecidedBy: "reviewer",
		DecidedAt: t0.Add(time.Minute),
	}))

	missing, err := store.GetRuleDecision(ctx, p.ID, "nonexistent")
	require.NoError(t, err)
	assert.Nil(t, missing, "absent decision is (nil, nil), not an error")

	list, err := store.ListRuleDecisions(ctx, p.ID)
	require.NoError(t, err)
	require.Len(t, list, 2, "one row per (profile, term); the upsert did not add a duplicate")
	// Ordered by decided_at DESC: "leverage" (t0+1m) before "Utilize" (t0).
	assert.Equal(t, "leverage", list[0].Term)
	assert.Equal(t, "Utilize", list[1].Term)
}

// TestPostgresVoiceStore_PromotionClosedLoop drives the correction→decision
// round-trip through the real store: corrections aggregate into a suggested
// rule, the promotion decision is recorded, and GetSuggestedRules back-fills
// the concept the decided term denotes. The promoted rule itself lands in the
// workspace's terms store, which this store does not hold.
func TestPostgresVoiceStore_PromotionClosedLoop(t *testing.T) {
	store := newVoiceStore(t)
	ctx := t.Context()

	p := newTestProfile("ws-loop", "Acme")
	store = store.InWorkspace(p.Scope)
	require.NoError(t, store.CreateProfile(ctx, p))

	// Three corrections of the same utilize→use edit.
	for i := range 3 {
		require.NoError(t, store.StoreCorrection(ctx, &coreprofile.Correction{
			ProfileID:     p.ID,
			BlockID:       "block-1",
			Dimension:     coreprofile.DimensionVocabulary,
			OriginalText:  "utilize",
			CorrectedText: "use",
			CorrectedBy:   []string{"editor", "writer", "editor"}[i],
		}))
	}

	suggestions, err := store.GetSuggestedRules(ctx, "ws-loop", 2)
	require.NoError(t, err)
	require.Len(t, suggestions, 1)
	assert.Equal(t, []string{"editor", "writer"}, suggestions[0].CorrectedBy, "each member who made the correction, once")
	assert.Equal(t, "utilize", suggestions[0].Term)
	assert.Equal(t, "use", suggestions[0].Replacement)
	assert.Equal(t, 3, suggestions[0].CorrectionCount)

	// Record the governance decision.
	require.NoError(t, store.RecordRuleDecision(ctx, &coreprofile.RuleDecision{
		ProfileID:       p.ID,
		Term:            "utilize",
		Replacement:     "use",
		Dimension:       coreprofile.DimensionVocabulary,
		Status:          coreprofile.RuleDecisionPromoted,
		CorrectionCount: 3,
		ConceptID:       "concept-42",
		DecidedBy:       "reviewer",
	}))
	decision, err := store.GetRuleDecision(ctx, p.ID, "utilize")
	require.NoError(t, err)
	require.NotNil(t, decision)
	assert.Equal(t, coreprofile.RuleDecisionPromoted, decision.Status)
	assert.Equal(t, "concept-42", decision.ConceptID)

	// The candidate still surfaces (corrections remain), now with its concept
	// back-filled from the durable decision (AD-021).
	suggestions, err = store.GetSuggestedRules(ctx, "ws-loop", 2)
	require.NoError(t, err)
	require.Len(t, suggestions, 1)
	assert.Equal(t, "concept-42", suggestions[0].ConceptID, "GetSuggestedRules back-fills the term's concept")
}

// TestPostgresVoiceStore_Tags pins the profile-tag CRUD and its dependency on an
// archived version: a tag names a specific ProfileVersion, GetProfileAtTag
// resolves it to that snapshot, duplicate/missing tags error, and a tag pointing
// at a version that was never archived surfaces "profile version not found".
func TestPostgresVoiceStore_Tags(t *testing.T) {
	store := newVoiceStore(t)
	ctx := t.Context()

	p := newTestProfile("ws-tag", "Acme")
	store = store.InWorkspace(p.Scope)
	require.NoError(t, store.CreateProfile(ctx, p))

	// Edit once so version 1 gets archived (tags can only resolve archived versions).
	p.Name = "Acme v2"
	p.VersionNote = "edit"
	require.NoError(t, store.UpdateProfileAt(ctx, p, revisionOf(t, store, p.ID))) // live is now version 2, version 1 archived

	require.NoError(t, store.CreateProfileTag(ctx, &coreprofile.ProfileTag{
		ProfileID: p.ID, Name: "launch", Version: 1, CreatedBy: "tester",
	}))

	tags, err := store.ListProfileTags(ctx, p.ID)
	require.NoError(t, err)
	require.Len(t, tags, 1)
	assert.Equal(t, "launch", tags[0].Name)
	assert.Equal(t, 1, tags[0].Version)

	// GetProfileAtTag resolves the tag to the archived version-1 snapshot.
	atTag, err := store.GetProfileAtTag(ctx, p.ID, "launch")
	require.NoError(t, err)
	assert.Equal(t, "Acme", atTag.Name, "tag resolves to the archived snapshot, not the live profile")

	// Duplicate tag name is rejected (composite PK on profile_id, name).
	err = store.CreateProfileTag(ctx, &coreprofile.ProfileTag{ProfileID: p.ID, Name: "launch", Version: 1})
	require.Error(t, err)

	// Unknown tag and a tag pointing at a never-archived version both error.
	_, err = store.GetProfileAtTag(ctx, p.ID, "missing")
	require.Error(t, err)

	require.NoError(t, store.CreateProfileTag(ctx, &coreprofile.ProfileTag{
		ProfileID: p.ID, Name: "tip", Version: 2, CreatedBy: "tester",
	}))
	_, err = store.GetProfileAtTag(ctx, p.ID, "tip")
	require.Error(t, err, "the live version is not archived yet, so the tag cannot resolve a snapshot")

	// Delete is idempotent-checked: first delete succeeds, second reports missing.
	require.NoError(t, store.DeleteProfileTag(ctx, p.ID, "launch"))
	tags, err = store.ListProfileTags(ctx, p.ID)
	require.NoError(t, err)
	require.Len(t, tags, 1)
	assert.Equal(t, "tip", tags[0].Name)

	err = store.DeleteProfileTag(ctx, p.ID, "launch")
	require.Error(t, err, "deleting an already-removed tag reports not found")
}

// storeScore is a small helper that persists one StoredScore with explicit id,
// locale, and checked_at so ordering and locale filtering are deterministic.
func storeScore(t *testing.T, store *PostgresVoiceStore, project, id, locale string, checkedAt time.Time) {
	t.Helper()
	require.NoError(t, store.StoreScore(t.Context(), &coreprofile.StoredScore{
		ID:        id,
		ProjectID: project,
		BlockID:   "block-" + id,
		ProfileID: "profile-1",
		Locale:    model.LocaleID(locale),
		Score:     90,
		Dimensions: []coreprofile.DimensionScore{
			{Dimension: coreprofile.DimensionVocabulary, Score: 90},
		},
		Findings:  []coreprofile.VoiceFinding{},
		CheckedAt: checkedAt,
	}))
}

// TestPostgresVoiceStore_GetScoresEmptyLocale pins the recently-fixed empty-locale
// contract: GetScores with an empty locale means ALL locales (the project-wide
// read), newest-first: including a row that happens to be stored with an empty
// locale: and is NOT "only rows stored with an empty locale". A non-empty locale
// filters (case-insensitively, at the normalized boundary), and results are
// scoped to the project.
func TestPostgresVoiceStore_GetScoresEmptyLocale(t *testing.T) {
	store := newVoiceStore(t)
	ctx := t.Context()

	base := time.Now().UTC().Truncate(time.Second)
	const proj = "proj-A"

	// Five scores in one project across distinct locales (including an
	// empty-locale row) and one score in a second project.
	storeScore(t, store, proj, "s1", "fr-FR", base.Add(-3*time.Minute))
	storeScore(t, store, proj, "s2", "fr-FR", base.Add(-2*time.Minute))
	storeScore(t, store, proj, "s3", "de-DE", base.Add(-1*time.Minute))
	storeScore(t, store, proj, "s4", "", base) // stored with an empty locale
	storeScore(t, store, proj, "s5", "en-US", base.Add(time.Minute))
	storeScore(t, store, "proj-B", "b1", "fr-FR", base.Add(time.Hour))

	// Empty locale => ALL locales in the project, newest checked_at first.
	all, err := store.GetScores(ctx, proj, "")
	require.NoError(t, err)
	require.Len(t, all, 5, "empty locale returns every locale in the project, including the empty-locale row")
	gotOrder := []string{all[0].ID, all[1].ID, all[2].ID, all[3].ID, all[4].ID}
	assert.Equal(t, []string{"s5", "s4", "s3", "s2", "s1"}, gotOrder, "newest checked_at first")

	// A concrete locale filters to just that locale's rows.
	fr, err := store.GetScores(ctx, proj, "fr-FR")
	require.NoError(t, err)
	require.Len(t, fr, 2)
	assert.Equal(t, []string{"s2", "s1"}, []string{fr[0].ID, fr[1].ID})

	de, err := store.GetScores(ctx, proj, "de-DE")
	require.NoError(t, err)
	require.Len(t, de, 1)
	assert.Equal(t, "s3", de[0].ID)

	// Locale lookup normalizes: querying "en-us" matches the stored "en-US".
	en, err := store.GetScores(ctx, proj, "en-us")
	require.NoError(t, err)
	require.Len(t, en, 1)
	assert.Equal(t, "s5", en[0].ID)

	// A locale with no rows returns empty (not the project-wide set).
	none, err := store.GetScores(ctx, proj, "nb-NO")
	require.NoError(t, err)
	assert.Empty(t, none)

	// The empty-locale, project-wide read does not leak across projects.
	other, err := store.GetScores(ctx, "proj-B", "")
	require.NoError(t, err)
	require.Len(t, other, 1)
	assert.Equal(t, "b1", other[0].ID)
}

// TestPostgresVoiceStore_ScoresByStreamAndTrends exercises the stream default and
// the trend aggregation on real rows: StoreScore defaults an empty stream to
// "main", GetScoresByStream filters by stream, and GetScoreTrends buckets by day.
func TestPostgresVoiceStore_ScoresByStreamAndTrends(t *testing.T) {
	store := newVoiceStore(t)
	ctx := t.Context()

	now := time.Now().UTC()
	const proj = "proj-stream"

	// Two "main" scores (empty stream defaults to "main") and one "draft" score.
	storeScore(t, store, proj, "m1", "fr-FR", now.Add(-2*time.Minute))
	storeScore(t, store, proj, "m2", "fr-FR", now.Add(-time.Minute))
	require.NoError(t, store.StoreScore(ctx, &coreprofile.StoredScore{
		ID: "d1", ProjectID: proj, Stream: "draft", BlockID: "b", ProfileID: "profile-1",
		Locale: "fr-FR", Score: 70,
		Dimensions: []coreprofile.DimensionScore{}, Findings: []coreprofile.VoiceFinding{},
		CheckedAt: now,
	}))

	main, err := store.GetScoresByStream(ctx, proj, "main")
	require.NoError(t, err)
	require.Len(t, main, 2, "empty stream is stored as 'main'")
	assert.Equal(t, "main", main[0].Stream)

	draft, err := store.GetScoresByStream(ctx, proj, "draft")
	require.NoError(t, err)
	require.Len(t, draft, 1)
	assert.Equal(t, "d1", draft[0].ID)

	// Trends aggregate all three of today's scores into day buckets.
	trends, err := store.GetScoreTrends(ctx, proj, 7)
	require.NoError(t, err)
	require.NotEmpty(t, trends)
	total := 0
	for _, tr := range trends {
		total += tr.Count
	}
	assert.Equal(t, 3, total, "every score within the window is counted in a day bucket")
}

func TestPostgresVoiceStore_ConstraintsPersist(t *testing.T) {
	store := newVoiceStore(t)
	p := newTestProfile("ws-constraints", "Constraints")
	store = store.InWorkspace(p.Scope)
	p.Constraints = []coreprofile.Constraint{{ID: "assurance", Version: 1, Source: "facts.md", Statement: "No risk-free promises", Kind: coreprofile.ConstraintProhibitedPattern, Regex: "risk-free"}}
	require.NoError(t, store.CreateProfile(t.Context(), p))
	got, err := store.GetProfile(t.Context(), p.ID)
	require.NoError(t, err)
	assert.Equal(t, p.Constraints, got.Constraints)
	got.Constraints = nil
	got.Description = "Older client edit"
	require.NoError(t, store.UpdateProfileAt(t.Context(), got, revisionOf(t, store, got.ID)))
	got, err = store.GetProfile(t.Context(), p.ID)
	require.NoError(t, err)
	assert.Equal(t, p.Constraints, got.Constraints)
	versions, err := store.ListProfileVersions(t.Context(), p.ID)
	require.NoError(t, err)
	require.Len(t, versions, 1)
	assert.Equal(t, p.Constraints, versions[0].Snapshot.Constraints)
	got.Constraints = []coreprofile.Constraint{}
	require.NoError(t, store.UpdateProfileAt(t.Context(), got, revisionOf(t, store, got.ID)))
	got, err = store.GetProfile(t.Context(), p.ID)
	require.NoError(t, err)
	assert.Empty(t, got.Constraints)
}

// revisionOf is a profile's current revision, the base an update names.
func revisionOf(t *testing.T, store *PostgresVoiceStore, id string) string {
	t.Helper()
	revs, err := store.Revisions(t.Context(), []string{id})
	require.NoError(t, err)
	require.NotEmpty(t, revs[id])
	return revs[id]
}

// ListWaitingRules lists a rule the same correction was made often enough to
// suggest, once, under the profile most of the corrections were made against,
// until that profile keeps or drops it.
func TestPostgresVoiceStore_ListWaitingRules(t *testing.T) {
	root := newVoiceStore(t)
	ctx := t.Context()
	store := root.InWorkspace("ws-wait")
	docs, app := newTestProfile("ws-wait", "Docs"), newTestProfile("ws-wait", "App")
	require.NoError(t, store.CreateProfile(ctx, docs))
	require.NoError(t, store.CreateProfile(ctx, app))
	other := root.InWorkspace("ws-other")
	foreign := newTestProfile("ws-other", "Foreign")
	require.NoError(t, other.CreateProfile(ctx, foreign))

	correct := func(s *PostgresVoiceStore, profile, from, to string, times int) {
		t.Helper()
		for range times {
			require.NoError(t, s.StoreCorrection(ctx, &coreprofile.Correction{
				ProfileID: profile, BlockID: "b1", Dimension: coreprofile.DimensionVocabulary,
				OriginalText: from, CorrectedText: to, CorrectedBy: "ada",
			}))
		}
	}
	correct(store, docs.ID, "utilise", "use", 2)
	correct(store, app.ID, "utilise", "use", 1)
	correct(store, app.ID, "leverage", "use", 2)
	correct(other, foreign.ID, "synergy", "work", 5)

	waiting, err := store.ListWaitingRules(ctx, "ws-wait", 3)
	require.NoError(t, err)
	require.Len(t, waiting, 1, "a rule below the count and one of another workspace are left out")
	assert.Equal(t, "utilise", waiting[0].Term)
	assert.Equal(t, "use", waiting[0].Replacement)
	assert.Equal(t, 3, waiting[0].Corrections)
	assert.Equal(t, docs.ID, waiting[0].ProfileID)
	assert.False(t, waiting[0].Since.IsZero())

	require.NoError(t, store.RecordRuleDecision(ctx, &coreprofile.RuleDecision{
		ProfileID: docs.ID, Term: " Utilise ", Status: coreprofile.RuleDecisionRejected, DecidedBy: "ada",
	}))
	waiting, err = store.ListWaitingRules(ctx, "ws-wait", 3)
	require.NoError(t, err)
	assert.Empty(t, waiting)
}
