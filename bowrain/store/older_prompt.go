package store

import (
	"context"
	"errors"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// OlderPrompt counts the AI translations of a project, in every stream, made
// with a prompt contract older than the venue's: those a model wrote that no
// person has decided yet (venue.EditionPromptContract). Chars is the length of
// their text, the basis of the estimate of what translating them again costs.
type OlderPrompt struct {
	Count int `json:"count"`
	Chars int `json:"chars"`
}

// errOlderPromptNeedsPostgres says the query reads target_json with
// PostgreSQL's JSON operators, and the server keeps translations only there.
var errOlderPromptNeedsPostgres = errors.New("counting AI translations by prompt contract needs PostgreSQL")

// olderPromptWhere selects the rows of one project that are AI translations a
// model wrote, not yet decided, made under a contract older than $2. A row
// recorded before contracts were stamped carries none, and counts as 1. A
// contract that is not a whole number counts as 1 too, so one malformed row
// cannot fail the query for the project. The
// translations of a retired item are left out: nobody can ask for them again.
const olderPromptWhere = `
	project_id = $1
	AND stream <> '` + platstore.StreamRetired + `'
	AND target_json->'origin'->>'kind' = 'ai'
	AND target_json->>'status' = 'draft'
	AND COALESCE(CASE WHEN target_json->'origin'->>'prompt_contract' ~ '^[0-9]{1,9}$'
		THEN (target_json->'origin'->>'prompt_contract')::int END, 1) < $2`

// OlderPromptTranslations counts the project's AI translations made with a
// prompt contract older than contract.
func (s *ConvergenceRunStore) OlderPromptTranslations(ctx context.Context, projectID string, contract int) (OlderPrompt, error) {
	var out OlderPrompt
	if !s.pg {
		return out, errOlderPromptNeedsPostgres
	}
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(LENGTH(text)), 0) FROM translations WHERE`+olderPromptWhere,
		projectID, contract).Scan(&out.Count, &out.Chars)
	if err != nil {
		return OlderPrompt{}, fmt.Errorf("count AI translations made with an older prompt: %w", err)
	}
	return out, nil
}

// KeepOlderPromptTranslations stamps the project's AI translations made with
// a prompt contract older than contract with contract, so they are no longer
// offered for translating again. It returns how many it stamped. Stamping
// twice stamps nothing.
func (s *ConvergenceRunStore) KeepOlderPromptTranslations(ctx context.Context, projectID string, contract int) (int, error) {
	if !s.pg {
		return 0, errOlderPromptNeedsPostgres
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE translations
		 SET target_json = jsonb_set(target_json, '{origin,prompt_contract}', to_jsonb($2::int), true)
		 WHERE`+olderPromptWhere,
		projectID, contract)
	if err != nil {
		return 0, fmt.Errorf("stamp AI translations made with an older prompt: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("stamp AI translations made with an older prompt: %w", err)
	}
	return int(n), nil
}
