//go:build integration

package terms_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms"

	storage "github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	pgterms "github.com/neokapi/neokapi/bowrain/terms"
)

// TestPostgresTerms_KeepsDoNotTranslate mirrors the framework store: a
// do-not-translate concept reads back with its flag from every read path, and
// the rule derived from it governs a language the concept has no term in.
func TestPostgresTerms_KeepsDoNotTranslate(t *testing.T) {
	tb := openTestPostgresTerms(t)
	ctx := context.Background()

	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{
		ID:             "kapi",
		DoNotTranslate: true,
		Terms:          []termtypes.Term{{Text: "kapi", Locale: model.LocaleEnglish, Status: model.TermPreferred}},
	}))
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{
		ID: "save",
		Terms: []termtypes.Term{
			{Text: "Save", Locale: model.LocaleEnglish, Status: model.TermPreferred},
			{Text: "Enregistrer", Locale: model.LocaleFrench, Status: model.TermPreferred},
		},
	}))

	c, ok, err := tb.GetConcept(ctx, "kapi")
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, c.DoNotTranslate, "GetConcept keeps the flag")

	all, err := tb.Concepts(ctx)
	require.NoError(t, err)
	flags := map[string]bool{}
	for _, concept := range all {
		flags[concept.ID] = concept.DoNotTranslate
	}
	assert.Equal(t, map[string]bool{"kapi": true, "save": false}, flags, "Concepts keeps the flag")

	matches, err := tb.LookupAll(ctx, "Open kapi", terms.LookupOptions{SourceLocale: model.LocaleEnglish})
	require.NoError(t, err)
	require.NotEmpty(t, matches)
	assert.True(t, matches[0].Concept.DoNotTranslate, "a lookup hydrates the flag")

	rule, ok := terms.RuleForConcept(c, model.LocaleEnglish, model.LocaleGerman)
	require.True(t, ok, "a stored do-not-translate concept yields a rule in a language it has no term in")
	assert.True(t, rule.DoNotTranslate)
}

// TestPostgresTerms_MigratesASchemaWithoutDoNotTranslate builds the schema a
// database carried before concepts stored the flag, with a concept in it, and
// opens a store over it. The concept survives and reads back without the flag,
// and the flag persists once set.
func TestPostgresTerms_MigratesASchemaWithoutDoNotTranslate(t *testing.T) {
	db := scratchTermsDatabase(t)
	ctx := context.Background()

	require.NoError(t, storage.MigratePostgresNS(db, "tb_schema_migrations", pgterms.Migrations[:2]))
	_, err := db.ExecContext(ctx, `ALTER TABLE tb_concepts DROP COLUMN IF EXISTS do_not_translate`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO tb_concepts (id, workspace_id) VALUES ('kapi', 'ws')`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO tb_terms (workspace_id, concept_id, text, text_lower, locale, status)
		VALUES ('ws', 'kapi', 'kapi', 'kapi', 'en', 'preferred')`)
	require.NoError(t, err)

	tb, err := pgterms.NewPostgresStoreFromDB(db, storekeytest.Key(t, "ws"))
	require.NoError(t, err)

	c, rev, ok, err := tb.GetConceptAt(ctx, "kapi")
	require.NoError(t, err)
	require.True(t, ok, "the existing concept survives the migration")
	require.NotEmpty(t, rev, "and has a revision to be changed at")
	require.Len(t, c.Terms, 1)
	assert.False(t, c.DoNotTranslate, "an existing concept reads back without the flag")

	c.DoNotTranslate = true
	_, err = tb.UpdateConcept(ctx, c, "", rev)
	require.NoError(t, err)
	got, _, err := tb.GetConcept(ctx, "kapi")
	require.NoError(t, err)
	assert.True(t, got.DoNotTranslate, "the flag persists once the column exists")
}

func TestPostgresTerms_NormalizedLookupAcrossMigration(t *testing.T) {
	ctx := t.Context()
	db := scratchTermsDatabase(t)
	require.NoError(t, storage.MigratePostgresNS(db, "tb_schema_migrations", pgterms.Migrations[:5]))
	const legacy = "  Cafe\u0301\t\tAu  Lait "
	for _, row := range []struct{ id, text string }{{"old", legacy}, {"other", "milk"}} {
		_, err := db.ExecContext(ctx, `INSERT INTO tb_concepts (workspace_id, id) VALUES ('ws', $1)`, row.id)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO tb_terms (workspace_id, concept_id, text, text_lower, locale) VALUES ('ws', $1, $2, $3, 'en')`, row.id, row.text, strings.ToLower(row.text))
		require.NoError(t, err)
	}

	tb, err := pgterms.NewPostgresStoreFromDB(db, storekeytest.Key(t, "ws"))
	require.NoError(t, err)
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{ID: "new", Terms: []termtypes.Term{{Text: "Café Au Lait", Locale: "en"}}}))
	var key string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT text_normalized FROM tb_terms WHERE workspace_id = 'ws' AND concept_id = 'new'`).Scan(&key))
	require.Equal(t, "café au lait", key)
	opts := terms.LookupOptions{SourceLocale: "en", MatchModes: []model.MatchStrategy{model.MatchStrategyNormalized}}
	matches, err := tb.Lookup(ctx, "CAFÉ AU LAIT", opts)
	require.NoError(t, err)
	assert.Equal(t, []string{"new", "old"}, terms.MatchedConceptIDs(matches))
}

// scratchTermsDatabase creates a database of its own on the test server, so a
// test can build an older schema without altering the one other tests share.
func scratchTermsDatabase(t *testing.T) *storage.PgDB {
	t.Helper()
	connStr := os.Getenv("BOWRAIN_TEST_POSTGRES_URL")
	if connStr == "" {
		connStr = "postgres://bowrain:bowrain@localhost:5432/bowrain_test?sslmode=disable"
	}
	admin, err := storage.OpenPostgres(connStr)
	if err != nil {
		t.Skipf("PostgreSQL not available: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close() })

	name := fmt.Sprintf("terms_dnt_%d_%d", os.Getpid(), time.Now().UnixNano())
	_, err = admin.Exec(`CREATE DATABASE "` + name + `"`)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = admin.Exec(`DROP DATABASE IF EXISTS "` + name + `" WITH (FORCE)`) })

	u, err := url.Parse(connStr)
	require.NoError(t, err)
	u.Path = "/" + name
	db, err := storage.OpenPostgres(u.String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// ConceptsWith finds the concepts with a term of the status and the ones
// named, and no others.
func TestPostgresTerms_ConceptsWith(t *testing.T) {
	tb := openTestPostgresTerms(t)
	ctx := context.Background()
	add := func(id string, status model.TermStatus) {
		t.Helper()
		require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{
			ID: id, Terms: []termtypes.Term{{Text: id, Locale: model.LocaleEnglish, Status: status}},
		}))
	}
	add("kept", model.TermPreferred)
	add("proposed", model.TermProposed)
	add("translated", model.TermPreferred)

	found := func(named ...string) []string {
		t.Helper()
		concepts, err := tb.ConceptsWith(ctx, model.TermProposed, named)
		require.NoError(t, err)
		var ids []string
		for _, c := range concepts {
			ids = append(ids, c.ID)
			assert.Len(t, c.Terms, 1)
		}
		return ids
	}
	assert.Equal(t, []string{"proposed", "translated"}, found("translated", "gone"))
	assert.Equal(t, []string{"proposed"}, found())
}

// ConceptsSpelled finds the concepts with a word as a term or a listed form, in any
// case, and returns each of them whole.
func TestPostgresTerms_ConceptsSpelled(t *testing.T) {
	tb := openTestPostgresTerms(t)
	ctx := context.Background()
	for id, terms := range map[string][]termtypes.Term{
		"c-term":   {{Text: "Clients", Locale: "en"}, {Text: "gjester", Locale: "nb"}},
		"c-form":   {{Text: "guest", Locale: "en", Forms: []string{"Guests", "guest's"}}},
		"c-other":  {{Text: "clients portal", Locale: "en", Forms: []string{"clients portals"}}},
		"c-french": {{Text: "clients", Locale: "fr"}},
		"c-quote":  {{Text: "note", Locale: "en", Forms: []string{`say "notes"`}}},
	} {
		require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{ID: id, Terms: terms}))
	}
	found := func(words ...string) []string {
		t.Helper()
		concepts, err := tb.ConceptsSpelled(ctx, words)
		require.NoError(t, err)
		ids := []string{}
		for _, c := range concepts {
			ids = append(ids, c.ID)
			if c.ID == "c-term" {
				assert.Len(t, c.Terms, 2)
			}
		}
		return ids
	}
	assert.Equal(t, []string{"c-form", "c-french", "c-term"}, found("clients", "guests"))
	assert.Equal(t, []string{"c-quote"}, found(`say "notes"`))
	assert.Empty(t, found("notes", "client"), "a part of a word or of a form is no match")
	assert.Empty(t, found())
}
