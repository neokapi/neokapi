// Package termproposal keeps the target-language terms the server proposes
// for a workspace's concepts, each with its other forms, until a person keeps
// or turns down each of them.
//
// A proposal is not part of the concept. Nobody has written it into the terms,
// so no log records it and no checkout receives it: it becomes a term when a
// person keeps it. Only the server writes these rows.
//
// A member who may not decide a proposal, because the concept applies in
// projects where they do not manage terms, suggests a wording for it instead
// (Suggest). The suggestion waits with the proposal and goes with it.
//
// The store also remembers which question it last put to the AI for each
// concept and language (Ask). A row is written before the AI is asked, so a
// store that cannot be written costs no AI call, and a question that brought
// no usable term is not paid for again until the concept, or what a person
// turned down, has changed (Held.Asked).
package termproposal

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Pair names a concept and the target language it lacks a term in.
type Pair struct {
	Concept string
	Locale  model.LocaleID
}

// Proposal is what the store holds for a pair.
type Proposal struct {
	Pair
	// Text is the proposed term, empty when none waits for an answer.
	Text string
	// Forms are the other shapes proposed for Text.
	Forms []string
	// TurnedDown are the terms a person refused for the pair, lower case.
	TurnedDown []string
	// Suggested is what members who may not decide Text suggest for it, one
	// per member, oldest first.
	Suggested []Suggestion

	asked   string
	askedBy string
}

// Suggestion is the wording one member suggests for a waiting proposal.
type Suggestion struct {
	// User is the member's id.
	User  string    `json:"user"`
	Text  string    `json:"text"`
	Forms []string  `json:"forms,omitempty"`
	At    time.Time `json:"at"`
}

// SuggestedBy reports whether a member has suggested a wording for the
// proposal.
func (p Proposal) SuggestedBy(user string) bool {
	return slices.ContainsFunc(p.Suggested, func(s Suggestion) bool { return s.User == user })
}

// Question is a pair the AI is asked about: the concept as it stands and the
// terms already turned down for it.
type Question struct {
	Pair
	Term       string
	Definition string
	TurnedDown []string
}

// key names the question. It changes with the source term, its definition and
// the terms turned down, which are what an answer is made from.
func (q Question) key() string {
	sum := sha256.Sum256([]byte(partjoin.NUL(q.Term, q.Definition, strings.Join(slices.Sorted(slices.Values(q.TurnedDown)), "\n"))))
	return hex.EncodeToString(sum[:12])
}

// Answer is the term, with its other forms, that answers a question.
type Answer struct {
	Pair
	Text  string
	Forms []string
}

// Held is what a workspace holds, by concept id and target language.
type Held map[string]map[model.LocaleID]Proposal

// Pairs are the concepts and languages a term is proposed for, whether or not
// the concept still lacks one.
func (h Held) Pairs() map[Pair]bool {
	out := map[Pair]bool{}
	for _, in := range h {
		for _, p := range in {
			if p.Text != "" {
				out[p.Pair] = true
			}
		}
	}
	return out
}

// Waits reports whether the proposal waits for a person on a concept as it
// stands: the concept has no term that applies in its language
// (termcandidate.NeedsTranslation). A proposal for which a member has suggested
// a wording also waits while the term that applies comes from the language
// beneath, because that member asked for a word of the region.
func (p Proposal) Waits(cp termtypes.Concept, source model.LocaleID) bool {
	return p.Text != "" && (termcandidate.NeedsTranslation(cp, source, p.Locale) ||
		len(p.Suggested) > 0 && termcandidate.LacksOwnTerm(cp, source, p.Locale))
}

// Waiting are the proposals that wait for a person on a concept as it stands
// (Proposal.Waits), in language order.
func (h Held) Waiting(cp termtypes.Concept, source model.LocaleID) []Proposal {
	var out []Proposal
	for _, loc := range slices.Sorted(maps.Keys(h[cp.ID])) {
		if p := h[cp.ID][loc]; p.Waits(cp, source) {
			out = append(out, p)
		}
	}
	return out
}

// Question is what to ask the AI for a concept, and whether there is anything
// to ask: the concept lacks a term in target and no proposal waits for it.
func (h Held) Question(cp termtypes.Concept, source, target model.LocaleID) (Question, bool) {
	held := h[cp.ID][target]
	return Question{
		Pair: Pair{cp.ID, target}, Term: termcandidate.SourceText(cp, source), Definition: cp.Definition, TurnedDown: held.TurnedDown,
	}, held.Text == "" && termcandidate.NeedsTranslation(cp, source, target)
}

// Asked reports whether q was put to the AI before and brought no term. It
// was not for job, which starts over after it was interrupted.
func (h Held) Asked(q Question, job string) bool {
	held := h[q.Concept][q.Locale]
	return held.asked == q.key() && (job == "" || held.askedBy != job)
}

// Store holds the proposals of every workspace.
type Store struct{ db *storage.PgDB }

// NewStore opens the store, bringing its schema up to date. The schema names
// the workspaces table, so the auth store is opened first.
func NewStore(ctx context.Context, db *storage.PgDB) (*Store, error) {
	if err := storage.MigratePostgresNSContext(ctx, db, LedgerTable, Migrations); err != nil {
		return nil, fmt.Errorf("migrate the term proposals schema: %w", err)
	}
	return &Store{db: db}, nil
}

// In reads what a workspace, named by its id, holds. A nil store holds
// nothing, as on a server with no database.
func (s *Store) In(ctx context.Context, workspaceID string) (Held, error) {
	out := Held{}
	if s == nil || workspaceID == "" {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT concept_id, locale, text, forms, turned_down, suggested, asked, asked_by
		FROM term_proposals WHERE workspace_id = $1`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("read the proposed terms: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var p Proposal
		var forms, down, suggested []byte
		if err := rows.Scan(&p.Concept, &p.Locale, &p.Text, &forms, &down, &suggested, &p.asked, &p.askedBy); err != nil {
			return nil, fmt.Errorf("read the proposed terms: %w", err)
		}
		if err := errors.Join(json.Unmarshal(forms, &p.Forms), json.Unmarshal(down, &p.TurnedDown), json.Unmarshal(suggested, &p.Suggested)); err != nil {
			return nil, fmt.Errorf("read the proposed term of %s in %s: %w", p.Concept, p.Locale, err)
		}
		if out[p.Concept] == nil {
			out[p.Concept] = map[model.LocaleID]Proposal{}
		}
		out[p.Concept][p.Locale] = p
	}
	return out, rows.Err()
}

// Ask records that job is about to put questions to the AI. It comes before
// the call: when it fails, no answer could be kept either, and nothing has
// been paid.
func (s *Store) Ask(ctx context.Context, workspaceID, job string, questions []Question) error {
	if s == nil {
		return errors.New("the term proposals store is not configured")
	}
	concepts, locales, keys := make([]string, len(questions)), make([]string, len(questions)), make([]string, len(questions))
	for i, q := range questions {
		concepts[i], locales[i], keys[i] = q.Concept, string(q.Locale), q.key()
	}
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO term_proposals (workspace_id, concept_id, locale, asked, asked_by)
		SELECT $1, q.concept, q.locale, q.asked, $2 FROM unnest($3::text[], $4::text[], $5::text[]) AS q(concept, locale, asked)
		ON CONFLICT (workspace_id, concept_id, locale) DO UPDATE
			SET asked = EXCLUDED.asked, asked_by = EXCLUDED.asked_by, updated_at = NOW()`,
		workspaceID, job, concepts, locales, keys); err != nil {
		return fmt.Errorf("record the terms the AI is asked for: %w", err)
	}
	return nil
}

// Withdraw takes back what Ask recorded for job, after a call that failed and
// used nothing, so a later run asks again.
func (s *Store) Withdraw(ctx context.Context, workspaceID, job string, questions []Question) error {
	concepts, locales := make([]string, len(questions)), make([]string, len(questions))
	for i, q := range questions {
		concepts[i], locales[i] = q.Concept, string(q.Locale)
	}
	if _, err := s.db.ExecContext(ctx, `
		UPDATE term_proposals SET asked = '', asked_by = ''
		WHERE workspace_id = $1 AND asked_by = $2 AND text = ''
			AND (concept_id, locale) IN (SELECT * FROM unnest($3::text[], $4::text[]))`,
		workspaceID, job, concepts, locales); err != nil {
		return fmt.Errorf("withdraw the terms the AI was asked for: %w", err)
	}
	return nil
}

// File keeps the answers to the questions job asked, and returns how many it
// kept. An answer is dropped when its concept was removed since, when another
// job asked for the pair since, and when the term has been turned down.
func (s *Store) File(ctx context.Context, workspaceID, job string, answers []Answer) (int, error) {
	filed := 0
	for _, a := range answers {
		text := strings.TrimSpace(a.Text)
		if text == "" {
			continue
		}
		forms, err := list(a.Forms)
		if err != nil {
			return filed, err
		}
		res, err := s.db.ExecContext(ctx, `
			UPDATE term_proposals SET text = $5, forms = $6, updated_at = NOW()
			WHERE workspace_id = $1 AND concept_id = $2 AND locale = $3 AND asked_by = $4 AND text = ''
				AND NOT turned_down ? lower($5)`,
			workspaceID, a.Concept, string(a.Locale), job, text, forms)
		if err != nil {
			return filed, fmt.Errorf("file the proposed term of %s in %s: %w", a.Concept, a.Locale, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return filed, err
		}
		filed += int(n)
	}
	return filed, nil
}

// Suggest records what a member suggests for the proposed term text, in place
// of what they suggested before, and reports whether text still waited.
func (s *Store) Suggest(ctx context.Context, workspaceID string, pair Pair, text string, sg Suggestion) (bool, error) {
	raw, err := json.Marshal(sg)
	if err != nil {
		return false, err
	}
	return changed(s.db.ExecContext(ctx, `
		UPDATE term_proposals SET updated_at = NOW(), suggested = COALESCE(
				(SELECT jsonb_agg(held ORDER BY n) FROM jsonb_array_elements(suggested) WITH ORDINALITY AS e(held, n) WHERE held->>'user' <> $5),
				'[]') || $6::jsonb
		WHERE workspace_id = $1 AND concept_id = $2 AND locale = $3 AND text = $4`,
		workspaceID, pair.Concept, string(pair.Locale), text, sg.User, string(raw)))
}

// TurnDown records that a person refused the proposed term text, and reports
// whether it still waited. It is not proposed for the pair again, and what was
// suggested for it goes with it.
func (s *Store) TurnDown(ctx context.Context, workspaceID string, pair Pair, text string) (bool, error) {
	return changed(s.db.ExecContext(ctx, `
		UPDATE term_proposals SET text = '', forms = '[]', suggested = '[]', turned_down = turned_down || to_jsonb(lower(text)), updated_at = NOW()
		WHERE workspace_id = $1 AND concept_id = $2 AND locale = $3 AND text = $4`,
		workspaceID, pair.Concept, string(pair.Locale), text))
}

// Take removes the proposal of a pair on q, with what was suggested for it,
// and reports whether text still waited there. The write of the concept that keeps the term runs in the same
// transaction, so a person's answer lands whole or not at all.
func Take(ctx context.Context, q storage.Runner, workspaceID string, pair Pair, text string) (bool, error) {
	return changed(q.ExecContext(ctx, `
		DELETE FROM term_proposals WHERE workspace_id = $1 AND concept_id = $2 AND locale = $3 AND text = $4`,
		workspaceID, pair.Concept, string(pair.Locale), text))
}

// Forget removes what a workspace holds for concepts that are gone.
func Forget(ctx context.Context, q storage.Runner, workspaceID string, concepts []string) error {
	if len(concepts) == 0 {
		return nil
	}
	if _, err := q.ExecContext(ctx, `DELETE FROM term_proposals WHERE workspace_id = $1 AND concept_id = ANY($2)`,
		workspaceID, concepts); err != nil {
		return fmt.Errorf("remove the proposed terms of deleted concepts: %w", err)
	}
	return nil
}

// list is forms as the column holds them.
func list(forms []string) (string, error) {
	if len(forms) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(forms)
	return string(b), err
}

// changed reports whether a statement changed a row.
func changed(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, fmt.Errorf("answer a proposed term: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}
