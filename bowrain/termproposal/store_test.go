package termproposal_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/migrations"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/termproposal"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

func TestMain(m *testing.M) {
	pgtest.UseTemplate(func(db *storage.PgDB) error { return migrations.Apply(db, nil) })
	m.Run()
}

// openStore opens the store with two workspaces to hold proposals for.
func openStore(t *testing.T) (*termproposal.Store, *storage.PgDB) {
	t.Helper()
	db := pgtest.NewTestDB(t)
	for _, ws := range []string{"ws-a", "ws-b"} {
		_, err := db.ExecContext(t.Context(), `INSERT INTO workspaces (id, name, slug) VALUES ($1, $1, $1 || '-slug')`, ws)
		require.NoError(t, err)
	}
	s, err := termproposal.NewStore(t.Context(), db)
	require.NoError(t, err)
	return s, db
}

func workspaceConcept(id string) termtypes.Concept {
	return termtypes.Concept{
		ID: id, Definition: "Where files live.",
		Terms: []termtypes.Term{{Text: "workspace", Locale: "en", Status: model.TermPreferred}},
	}
}

// propose asks and files one term, as the job does.
func propose(t *testing.T, s *termproposal.Store, ws, job string, cp termtypes.Concept, loc model.LocaleID, text string, forms ...string) int {
	t.Helper()
	held, err := s.In(t.Context(), ws)
	require.NoError(t, err)
	q, ok := held.Question(cp, "en", loc)
	require.True(t, ok)
	require.NoError(t, s.Ask(t.Context(), ws, job, []termproposal.Question{q}))
	n, err := s.File(t.Context(), ws, job, []termproposal.Answer{{Pair: q.Pair, Text: text, Forms: forms}})
	require.NoError(t, err)
	return n
}

// A filed proposal waits for a person on its concept, in its workspace alone,
// and no second question is asked while it does.
func TestStore_AProposalWaitsUntilAPersonAnswers(t *testing.T) {
	s, db := openStore(t)
	cp := workspaceConcept("c1")
	require.Equal(t, 1, propose(t, s, "ws-a", "job-1", cp, "nb", " arbeidsområde ", "arbeidsområder", "arbeidsområdet"))

	held, err := s.In(t.Context(), "ws-a")
	require.NoError(t, err)
	waiting := held.Waiting(cp, "en")
	require.Len(t, waiting, 1)
	assert.Equal(t, termproposal.Pair{Concept: "c1", Locale: "nb"}, waiting[0].Pair)
	assert.Equal(t, "arbeidsområde", waiting[0].Text)
	assert.Equal(t, []string{"arbeidsområder", "arbeidsområdet"}, waiting[0].Forms)
	_, ok := held.Question(cp, "en", "nb")
	assert.False(t, ok, "nothing is asked while a proposal waits")
	_, ok = held.Question(cp, "en", "de")
	assert.True(t, ok, "another language is")

	other, err := s.In(t.Context(), "ws-b")
	require.NoError(t, err)
	assert.Empty(t, other, "another workspace holds none of it")

	translated := cp
	translated.Terms = append(translated.Terms, termtypes.Term{Text: "område", Locale: "nb", Status: model.TermPreferred})
	assert.Empty(t, held.Waiting(translated, "en"), "a concept that has its term asks nothing")

	pair := waiting[0].Pair
	taken, err := termproposal.Take(t.Context(), db, "ws-a", pair, "another word")
	require.NoError(t, err)
	assert.False(t, taken, "an answer to another proposal takes nothing")
	taken, err = termproposal.Take(t.Context(), db, "ws-b", pair, "arbeidsområde")
	require.NoError(t, err)
	assert.False(t, taken, "nor does one from another workspace")
	taken, err = termproposal.Take(t.Context(), db, "ws-a", pair, "arbeidsområde")
	require.NoError(t, err)
	assert.True(t, taken)
	taken, err = termproposal.Take(t.Context(), db, "ws-a", pair, "arbeidsområde")
	require.NoError(t, err)
	assert.False(t, taken, "a proposal is answered once")
}

// A term turned down is asked about once more, with what was turned down, and
// is not filed again however it is cased.
func TestStore_ATermTurnedDownIsNotFiledAgain(t *testing.T) {
	s, _ := openStore(t)
	cp := workspaceConcept("c1")
	propose(t, s, "ws-a", "job-1", cp, "nb", "Arbeidsflate", "Arbeidsflater")
	pair := termproposal.Pair{Concept: "c1", Locale: "nb"}

	down, err := s.TurnDown(t.Context(), "ws-a", pair, "Arbeidsflate")
	require.NoError(t, err)
	require.True(t, down)
	down, err = s.TurnDown(t.Context(), "ws-a", pair, "Arbeidsflate")
	require.NoError(t, err)
	assert.False(t, down, "it no longer waits")

	held, err := s.In(t.Context(), "ws-a")
	require.NoError(t, err)
	assert.Empty(t, held.Waiting(cp, "en"))
	q, ok := held.Question(cp, "en", "nb")
	require.True(t, ok)
	assert.Equal(t, []string{"arbeidsflate"}, q.TurnedDown)
	assert.False(t, held.Asked(q, ""), "what was turned down makes it a new question")

	assert.Zero(t, propose(t, s, "ws-a", "job-2", cp, "nb", "ARBEIDSFLATE"))
	held, err = s.In(t.Context(), "ws-a")
	require.NoError(t, err)
	q, ok = held.Question(cp, "en", "nb")
	require.True(t, ok)
	assert.True(t, held.Asked(q, ""), "the same question is not put again")
	assert.False(t, held.Asked(q, "job-2"), "but the job that put it may start over")

	changed := cp
	changed.Definition = "Where a team works."
	q, _ = held.Question(changed, "en", "nb")
	assert.False(t, held.Asked(q, ""), "a changed concept is a new question")
}

// A member suggests one wording for a waiting proposal, the last they gave.
// What was suggested goes when the proposal is turned down or taken.
func TestStore_SuggestionsWaitWithTheirProposal(t *testing.T) {
	s, db := openStore(t)
	cp := workspaceConcept("c1")
	propose(t, s, "ws-a", "job-1", cp, "nb", "arbeidsflate")
	pair := termproposal.Pair{Concept: "c1", Locale: "nb"}
	at := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	suggest := func(ws, proposed, user, text string, forms ...string) bool {
		ok, err := s.Suggest(t.Context(), ws, pair, proposed, termproposal.Suggestion{User: user, Text: text, Forms: forms, At: at})
		require.NoError(t, err)
		return ok
	}
	suggested := func() []termproposal.Suggestion {
		held, err := s.In(t.Context(), "ws-a")
		require.NoError(t, err)
		return held["c1"]["nb"].Suggested
	}
	assert.False(t, suggest("ws-a", "another word", "ada", "arbeidsrom"), "that proposal does not wait")
	assert.False(t, suggest("ws-b", "arbeidsflate", "ada", "arbeidsrom"))
	require.True(t, suggest("ws-a", "arbeidsflate", "ada", "rom"))
	require.True(t, suggest("ws-a", "arbeidsflate", "bea", "arbeidsflate"))
	require.True(t, suggest("ws-a", "arbeidsflate", "ada", "arbeidsrom", "arbeidsrommet"))
	assert.Equal(t, []termproposal.Suggestion{
		{User: "bea", Text: "arbeidsflate", At: at}, {User: "ada", Text: "arbeidsrom", Forms: []string{"arbeidsrommet"}, At: at},
	}, suggested())
	held, err := s.In(t.Context(), "ws-a")
	require.NoError(t, err)
	assert.True(t, held["c1"]["nb"].SuggestedBy("ada"))
	assert.False(t, held["c1"]["nb"].SuggestedBy("cam"))

	down, err := s.TurnDown(t.Context(), "ws-a", pair, "arbeidsflate")
	require.NoError(t, err)
	require.True(t, down)
	assert.Empty(t, suggested())
	require.Equal(t, 1, propose(t, s, "ws-a", "job-2", cp, "nb", "arbeidsrom"))
	assert.Empty(t, suggested(), "a new proposal starts with none")
	require.True(t, suggest("ws-a", "arbeidsrom", "ada", "rom"))
	taken, err := termproposal.Take(t.Context(), db, "ws-a", pair, "arbeidsrom")
	require.NoError(t, err)
	require.True(t, taken)
	assert.Empty(t, suggested())
}

// An answer is filed only for the question its own job recorded, and a
// question withdrawn is asked again.
func TestStore_AnAnswerNeedsItsQuestion(t *testing.T) {
	s, db := openStore(t)
	cp := workspaceConcept("c1")
	pair := termproposal.Pair{Concept: "c1", Locale: "nb"}
	file := func(job string) int {
		n, err := s.File(t.Context(), "ws-a", job, []termproposal.Answer{{Pair: pair, Text: "arbeidsområde"}, {Pair: pair, Text: "  "}})
		require.NoError(t, err)
		return n
	}
	assert.Zero(t, file("job-1"), "no question was put")

	q, ok := termproposal.Held{}.Question(cp, "en", "nb")
	require.True(t, ok)
	require.NoError(t, s.Ask(t.Context(), "ws-a", "job-1", []termproposal.Question{q}))
	assert.Zero(t, file("job-2"), "another job put it")

	require.NoError(t, s.Withdraw(t.Context(), "ws-a", "job-1", []termproposal.Question{q}))
	assert.Zero(t, file("job-1"), "the question was withdrawn")
	held, err := s.In(t.Context(), "ws-a")
	require.NoError(t, err)
	assert.False(t, held.Asked(q, ""))

	require.NoError(t, s.Ask(t.Context(), "ws-a", "job-1", []termproposal.Question{q}))
	require.NoError(t, termproposal.Forget(t.Context(), db, "ws-a", []string{"c1"}))
	assert.Zero(t, file("job-1"), "the concept was deleted meanwhile")
	require.Error(t, s.Ask(t.Context(), "ws-gone", "job-1", []termproposal.Question{q}), "a workspace that is gone keeps nothing")
}

// Deleting a concept removes its rows in its workspace, and deleting a
// workspace removes all of its own.
func TestStore_RowsGoWithTheirConceptAndWorkspace(t *testing.T) {
	s, db := openStore(t)
	for _, ws := range []string{"ws-a", "ws-b"} {
		for _, id := range []string{"c1", "c2"} {
			propose(t, s, ws, "job-1", workspaceConcept(id), "nb", "arbeidsområde")
		}
	}
	concepts := func(ws string) []string {
		held, err := s.In(t.Context(), ws)
		require.NoError(t, err)
		var out []string
		for _, id := range []string{"c1", "c2"} {
			if len(held[id]) > 0 {
				out = append(out, id)
			}
		}
		return out
	}
	require.NoError(t, termproposal.Forget(t.Context(), db, "ws-a", []string{"c1"}))
	assert.Equal(t, []string{"c2"}, concepts("ws-a"))
	assert.Equal(t, []string{"c1", "c2"}, concepts("ws-b"))
	_, err := db.ExecContext(t.Context(), `DELETE FROM workspaces WHERE id = 'ws-b'`)
	require.NoError(t, err)
	assert.Empty(t, concepts("ws-b"))
	assert.Equal(t, []string{"c2"}, concepts("ws-a"))
}

// A server with no database holds no proposals and asks for none.
func TestStore_NilHoldsNothing(t *testing.T) {
	var s *termproposal.Store
	held, err := s.In(t.Context(), "ws-a")
	require.NoError(t, err)
	assert.Empty(t, held)
	assert.Error(t, s.Ask(t.Context(), "ws-a", "job-1", nil))
}

// The migration reads over what 1.4 kept in the properties of a concept, for
// a workspace named by its slug and for one named by its id, and leaves the
// properties as they are. A database with no terms table is left empty.
func TestMigration_ReadsOverTheProperties(t *testing.T) {
	_, db := openStore(t)
	ctx := t.Context()
	run := func() {
		t.Helper()
		_, err := db.ExecContext(ctx, `DROP TABLE term_proposals; DROP TABLE `+termproposal.LedgerTable)
		require.NoError(t, err)
		_, err = termproposal.NewStore(ctx, db)
		require.NoError(t, err)
	}
	insert := func(ws, id string, props sql.NullString) {
		_, err := db.ExecContext(ctx, `INSERT INTO tb_concepts (workspace_id, id, properties) VALUES ($1, $2, $3)`, ws, id, props)
		require.NoError(t, err)
	}
	text := func(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }
	insert("ws-a-slug", "c1", text(`{"term_proposal.nb":" arbeidsområde ","term_proposal_rejected.nb":"arbeidsflate\nlokale\n\narbeidsflate","term_proposal_rejected.de":"Raum","project_ids":"p"}`))
	insert("ws-b-slug", "c1", text(`{"term_proposal.pt-BR":"espaço de trabalho"}`))
	// ws-c has a new address, and its rows stay under the first one. ws-d
	// took that address since, and its rows are under its id.
	for _, w := range [][3]string{{"ws-c", "ws-c-new", "ws-c-first"}, {"ws-d", "ws-c-first", "ws-d"}} {
		_, err := db.ExecContext(ctx, `INSERT INTO workspaces (id, name, slug, store_key) VALUES ($1, $1, $2, $3)`, w[0], w[1], w[2])
		require.NoError(t, err)
	}
	insert("ws-c-first", "c1", text(`{"term_proposal.nb":"mappe","term_proposal_rejected.nb":"perm"}`))
	insert("ws-d", "c1", text(`{"term_proposal.nb":"skuff"}`))
	insert("ws-a-slug", "c2", text(`{"term_proposal.nb": broken`))
	insert("ws-a-slug", "c3", text(`["term_proposal.nb"]`))
	insert("ws-a-slug", "c4", sql.NullString{})
	insert("ws-a-slug", "c5", text(`{"definition_note":"see term_proposal"}`))
	insert("ws-unknown", "c1", text(`{"term_proposal.nb":"ingen"}`))
	run()

	s, err := termproposal.NewStore(ctx, db)
	require.NoError(t, err)
	a, err := s.In(ctx, "ws-a")
	require.NoError(t, err)
	require.Len(t, a, 1)
	require.Len(t, a["c1"], 2)
	assert.Equal(t, "arbeidsområde", a["c1"]["nb"].Text)
	assert.Equal(t, []string{"arbeidsflate", "lokale"}, a["c1"]["nb"].TurnedDown)
	assert.Empty(t, a["c1"]["de"].Text)
	assert.Equal(t, []string{"raum"}, a["c1"]["de"].TurnedDown)
	b, err := s.In(ctx, "ws-b")
	require.NoError(t, err)
	assert.Equal(t, "espaço de trabalho", b["c1"]["pt-BR"].Text)
	c, err := s.In(ctx, "ws-c")
	require.NoError(t, err)
	require.Len(t, c, 1)
	assert.Equal(t, "mappe", c["c1"]["nb"].Text)
	assert.Equal(t, []string{"perm"}, c["c1"]["nb"].TurnedDown)
	d, err := s.In(ctx, "ws-d")
	require.NoError(t, err)
	require.Len(t, d, 1)
	assert.Equal(t, "skuff", d["c1"]["nb"].Text)
	assert.Empty(t, d["c1"]["nb"].TurnedDown)
	var left string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT properties FROM tb_concepts WHERE workspace_id = 'ws-b-slug'`).Scan(&left))
	assert.Contains(t, left, "term_proposal.pt-BR", "the concept is left as it was")

	_, err = db.ExecContext(ctx, `DROP TABLE tb_concepts CASCADE`)
	require.NoError(t, err)
	run()
	a, err = s.In(ctx, "ws-a")
	require.NoError(t, err)
	assert.Empty(t, a)
}

// A proposal for a region stops waiting once the language has a word, unless a
// member has suggested a wording for the region. What a person turned down stays
// turned down.
func TestStore_AProposalForARegionTheLanguageHasAWordFor(t *testing.T) {
	s, _ := openStore(t)
	cp := workspaceConcept("c1")
	require.Equal(t, 1, propose(t, s, "ws-a", "job-1", cp, "fr-CA", "espace de travail"))
	require.Equal(t, 1, propose(t, s, "ws-a", "job-1", cp, "pt-BR", "espaço de trabalho"))
	require.Equal(t, 1, propose(t, s, "ws-a", "job-1", cp, "de-AT", "Arbeitsbereich"))
	suggested, err := s.Suggest(t.Context(), "ws-a", termproposal.Pair{Concept: "c1", Locale: "pt-BR"}, "espaço de trabalho",
		termproposal.Suggestion{User: "ana", Text: "ambiente de trabalho"})
	require.NoError(t, err)
	require.True(t, suggested)
	_, err = s.TurnDown(t.Context(), "ws-a", termproposal.Pair{Concept: "c1", Locale: "de-AT"}, "Arbeitsbereich")
	require.NoError(t, err)

	waiting := func(cp termtypes.Concept) (out []model.LocaleID) {
		held, err := s.In(t.Context(), "ws-a")
		require.NoError(t, err)
		for _, p := range held.Waiting(cp, "en") {
			out = append(out, p.Locale)
		}
		return out
	}
	assert.Equal(t, []model.LocaleID{"fr-CA", "pt-BR"}, waiting(cp))

	for _, loc := range []model.LocaleID{"fr", "pt", "de"} {
		cp.Terms = append(cp.Terms, termtypes.Term{Text: "w-" + string(loc), Locale: loc, Status: model.TermPreferred})
	}
	assert.Equal(t, []model.LocaleID{"pt-BR"}, waiting(cp), "a wording that a member suggested still waits")
	held, err := s.In(t.Context(), "ws-a")
	require.NoError(t, err)
	assert.Equal(t, []string{"arbeitsbereich"}, held["c1"]["de-AT"].TurnedDown)
	for _, loc := range []model.LocaleID{"fr-CA", "pt-BR", "de-AT"} {
		_, asks := held.Question(cp, "en", loc)
		assert.False(t, asks, "%s: the AI is asked for no word that applies already", loc)
	}
}
