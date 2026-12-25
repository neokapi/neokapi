package memory

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/storage"
)

// A store written by the version before origins named their language, opened by
// this one. An origin speaks for a language when the entry holds no other. On
// an entry of several nothing says whose it is, so its texts read as approved
// under older rules. The next approval of a language names it, and the other
// one gains nothing from it.
func TestOriginsOfAnEarlierVersionSpeakForOneLanguageOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memory.db")
	db, err := storage.Open(path)
	require.NoError(t, err)
	before := memoryMigrations[:len(memoryMigrations)-1]
	require.Equal(t, 10, before[len(before)-1].Version, "the version before the columns")
	require.NoError(t, storage.Migrate(db, migrationsTable, before))
	entry := func(id, unit string, locales ...string) {
		t.Helper()
		_, err := db.ExecContext(t.Context(), `INSERT INTO tm_entries (id, unit, hint_src_lang, created_at, updated_at)
			VALUES (?, ?, 'en', '2026-12-01T10:00:00Z', '2026-12-01T10:00:00Z')`, id, unit)
		require.NoError(t, err)
		for _, l := range append(locales, "en") {
			_, err := db.ExecContext(t.Context(), `INSERT INTO tm_variants (entry_id, locale, coded, plain, struct_key, general_key)
				VALUES (?, ?, ?, ?, ?, ?)`, id, l, `[{"text":"`+l+` text"}]`, l+" text", l+" text", l+" text")
			require.NoError(t, err)
		}
		// The previous version wrote one origin when it learned several
		// languages of a source at once.
		_, err = db.ExecContext(t.Context(), `INSERT INTO tm_entry_origins (entry_id, ordinal, source, key, reference, added_at, added_by, context_fp)
			VALUES (?, 0, 'record', 'fr.json', 'en.json', '2026-12-01T10:00:00Z', 'kapi-up', 'fp-now')`, id)
		require.NoError(t, err)
	}
	entry("one", "u-one", "fr")
	entry("two", "u-two", "de", "fr")
	require.NoError(t, db.Close())

	tm, err := NewSQLiteStore(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tm.Close() })
	governed := func(unit string, locale model.LocaleID) string {
		t.Helper()
		vs, err := tm.Versions(t.Context(), VersionQuery{Unit: unit, Locale: locale}, "")
		require.NoError(t, err)
		require.Len(t, vs, 1, "the text is found all the same")
		return vs[0].ContextFingerprint
	}
	assert.Equal(t, "fp-now", governed("u-one", "fr"))
	assert.Empty(t, governed("u-two", "fr"))
	assert.Empty(t, governed("u-two", "de"))

	ok, err := tm.AddOrigin(t.Context(), "two", Origin{Source: "record", Key: "de.json", Locale: "de",
		AddedAt: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC), ContextFingerprint: "fp-next"}, nil)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "fp-next", governed("u-two", "de"))
	assert.Empty(t, governed("u-two", "fr"))
}

// A writer that comes back replaces its own record: another language or project
// is another one, and a new point, rules or person is news about the same one.
func TestOriginRecordsIsOneLanguageOfOneProject(t *testing.T) {
	o := Origin{Source: "approval", Key: "save|nb", Locale: "nb-NO", ProjectID: "docs", Point: "web"}
	for name, change := range map[string]struct {
		to   func(*Origin)
		same bool
	}{
		"nothing":             {func(*Origin) {}, true},
		"the point":           {func(p *Origin) { p.Point = "app" }, true},
		"who and what rules":  {func(p *Origin) { p.AddedBy, p.ContextFingerprint = "ana", "fp" }, true},
		"a spelling":          {func(p *Origin) { p.Locale = "nb_no" }, true},
		"the language":        {func(p *Origin) { p.Locale = "de" }, false},
		"the project":         {func(p *Origin) { p.ProjectID = "app" }, false},
		"the text":            {func(p *Origin) { p.Unit = "u-2" }, true},
		"the key":             {func(p *Origin) { p.Key = "open|nb" }, false},
		"the kind of writer":  {func(p *Origin) { p.Source = "record" }, false},
		"no language, no one": {func(p *Origin) { p.Locale, p.ProjectID = "", "" }, false},
	} {
		p := o
		change.to(&p)
		assert.Equal(t, change.same, o.Records(p), name)
		assert.Equal(t, change.same, p.Records(o), name)
	}
}

// An entry that two texts share, "u1" first, and what the review history says
// about each. An approval written before origins named their project stands for
// every project that approved the pair on that text, and nothing else is told
// from the project the entry names.
func TestApprovedElsewhereIsAboutOneText(t *testing.T) {
	const docs, app = "docs", "app"
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	verdict := func(project, unit, action string, hour int) Decision {
		return Decision{Locale: "fr", Action: action, DecidedBy: "ana", DecidedAt: t0.Add(time.Duration(hour) * time.Hour), Unit: unit, ProjectID: project}
	}
	for name, tc := range map[string]struct {
		unit      string // the text the entry names
		history   []Decision
		project   string // the one that rejects
		on        string
		elsewhere bool
	}{
		"docs approved u1, app rejects u2": {"u1", []Decision{
			verdict(docs, "u1", DecisionApproved, 0), verdict(app, "u2", DecisionApproved, 1), verdict(app, "u2", DecisionRejected, 2),
		}, app, "u2", false},
		"docs approved u1 before the history, app rejects u2": {"u1", []Decision{verdict(app, "u2", DecisionRejected, 2)}, app, "u2", false},
		"both hold u1, app rejects it":                        {"u1", []Decision{verdict(docs, "u1", DecisionApproved, 0), verdict(app, "u1", DecisionRejected, 2)}, app, "u1", true},
		"both hold u1, docs approved it before the history":   {"u1", []Decision{verdict(app, "u1", DecisionRejected, 2)}, app, "u1", true},
		"both hold u1, and docs rejected it too":              {"u1", []Decision{verdict(docs, "u1", DecisionRejected, 1), verdict(app, "u1", DecisionRejected, 2)}, app, "u1", false},
		"both hold u2, which the entry does not name":         {"u1", []Decision{verdict(docs, "u2", DecisionApproved, 1), verdict(app, "u2", DecisionRejected, 2)}, app, "u2", true},
		"the entry names no text":                             {"", []Decision{verdict(app, "u1", DecisionRejected, 2)}, app, "u1", false},
		"its own rejection":                                   {"u1", []Decision{verdict(docs, "u1", DecisionRejected, 1)}, docs, "u1", false},
	} {
		e := Entry{ID: "e", ProjectID: docs, Unit: tc.unit, Decisions: tc.history}
		assert.Equal(t, tc.elsewhere, e.ApprovedElsewhere(tc.project, tc.on, "fr"), name)
	}
}

// Without a project the answer is the entry's own text, under the rules of an
// approval of that text. An origin that names no text speaks for the entry's.
func TestAnOriginOfAnotherTextDoesNotGovernThisOne(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	e := Entry{ID: "e", Unit: "u1", HintSrcLang: "en", UpdatedAt: t0, Variants: map[model.LocaleID][]model.Run{
		"en": {model.TextR("Hello")}, "fr": {model.TextR("Bonjour")},
	}, Origins: []Origin{
		{Source: "record", Key: "fr.json", Locale: "fr", ContextFingerprint: "fp-record", AddedAt: t0},
		{Source: "approval", Key: "u2|fr", Locale: "fr", Unit: "u2", ContextFingerprint: "fp-other", AddedAt: t0.Add(time.Hour)},
	}}
	got := VersionsFrom([]Entry{e}, VersionQuery{Unit: "u1", Locale: "fr"}, "")
	require.Len(t, got, 1)
	assert.Equal(t, "fp-record", got[0].ContextFingerprint)
	assert.Equal(t, "fp-record", e.FingerprintIn("fr"))
	assert.Empty(t, VersionsFrom([]Entry{e}, VersionQuery{Unit: "u2", Locale: "fr"}, ""), "nothing says who approved it there")
}
