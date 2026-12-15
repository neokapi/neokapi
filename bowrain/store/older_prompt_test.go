package store_test

import (
	"testing"

	"github.com/neokapi/neokapi/bowrain/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The AI translations a model wrote and nobody decided are counted by the
// prompt contract they were made under, a row without one counting as 1, in
// every stream of the project. Keeping them stamps them with the current
// contract, once.
func TestOlderPromptTranslations(t *testing.T) {
	be := pgConvergeBackend(t)
	ctx := t.Context()
	be.newProject(t, "p")
	be.newProject(t, "q")
	rs := store.NewConvergenceRunStore(be.db)
	put := func(project, block, stream, target string) {
		t.Helper()
		_, err := be.db.ExecContext(ctx,
			`INSERT INTO translations (project_id, stream, block_id, locale, text, target_json) VALUES ($1, $2, $3, 'fr', 'Bonjour', $4::jsonb)`,
			project, stream, block, target)
		require.NoError(t, err)
	}
	put("p", "unstamped", "main", `{"status":"draft","origin":{"kind":"ai"}}`)
	put("p", "one", "main", `{"status":"draft","origin":{"kind":"ai","prompt_contract":1}}`)
	put("p", "current", "main", `{"status":"draft","origin":{"kind":"ai","prompt_contract":2}}`)
	put("p", "decided", "main", `{"status":"established","origin":{"kind":"ai"}}`)
	put("p", "person", "main", `{"status":"draft","origin":{"kind":"human"}}`)
	put("p", "memory", "main", `{"status":"draft","origin":{"kind":"memory"}}`)
	put("p", "feature", "feature", `{"status":"draft","origin":{"kind":"ai"}}`)
	put("q", "other", "main", `{"status":"draft","origin":{"kind":"ai"}}`)
	put("q", "malformed", "main", `{"status":"draft","origin":{"kind":"ai","prompt_contract":"two"}}`)
	put("q", "fraction", "main", `{"status":"draft","origin":{"kind":"ai","prompt_contract":1.5}}`)
	put("q", "null", "main", `{"status":"draft","origin":{"kind":"ai","prompt_contract":null}}`)

	got, err := rs.OlderPromptTranslations(ctx, "p", 2)
	require.NoError(t, err)
	assert.Equal(t, store.OlderPrompt{Count: 3, Chars: 21}, got,
		"the unstamped and contract-1 rows, in every stream of the project")
	malformed, err := rs.OlderPromptTranslations(ctx, "q", 2)
	require.NoError(t, err)
	assert.Equal(t, 4, malformed.Count, "a contract that is not a whole number counts as 1")

	none, err := rs.OlderPromptTranslations(ctx, "p", 1)
	require.NoError(t, err)
	assert.Zero(t, none.Count, "nothing is older than contract 1")

	n, err := rs.KeepOlderPromptTranslations(ctx, "p", 2)
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	got, err = rs.OlderPromptTranslations(ctx, "p", 2)
	require.NoError(t, err)
	assert.Zero(t, got.Count, "kept translations are not offered again")
	n, err = rs.KeepOlderPromptTranslations(ctx, "p", 2)
	require.NoError(t, err)
	assert.Zero(t, n, "keeping twice stamps nothing")

	var contract int
	require.NoError(t, be.db.QueryRowContext(ctx,
		`SELECT (target_json->'origin'->>'prompt_contract')::int FROM translations WHERE project_id='p' AND block_id='unstamped'`).Scan(&contract))
	assert.Equal(t, 2, contract)

	other, err := rs.OlderPromptTranslations(ctx, "q", 2)
	require.NoError(t, err)
	assert.Equal(t, 4, other.Count, "another project is untouched")
}
