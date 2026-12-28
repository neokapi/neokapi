package store

import (
	"context"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
)

// The ship gate's verdicts, counted in SQL.
//
// See core/store/shipgate.go for why they are stored at all. What lives here is
// the half that keeps a dashboard load's cost proportional to what changed: one
// grouped query that never leaves the database, a listing of the pairs left to
// judge that is read a page at a time, and an upsert that records them.
//
// pgShipBasis is the token that decides whether a stored verdict still holds.
// It names the two things a verdict was computed from and neither the caller
// nor the store may forget: the revision of the block's source, inline codes
// included, so a check that compares a translation's codes with the source's
// is judged again when a link in the source moves, and the exact revision of
// the target row. The timestamp is rendered as microseconds since the epoch
// rather than as text, so the token does not depend on the session's DateStyle
// or TimeZone — a basis that compared equal on one connection and not on
// another would silently recompute the whole corpus on every load.
const pgShipBasis = `(b.source_revision || '|' || ((extract(epoch from t.updated_at) * 1000000)::bigint)::text)`

// pgShipVoiceHeld decides whether a verdict's voice standing was judged with
// the rest of the verdict, by the present scoring. A server of the release
// before the standing existed renews updated_at alone, so a verdict it writes
// over a newer one drops the standing with it.
const pgShipVoiceHeld = `COALESCE(v.voice_scoring = $5 AND v.voice_at = v.updated_at, false)`

// shipGatePairs are the pairs the ship gate judges, each with its verdict where
// it holds one under the gate of the block's collection ($6 and $7 pair the
// collections that have one of their own) or $4: the translatable blocks whose
// target is a locale the pass rates, which is exactly the set the in-process
// derivation visits. A variant carrying a tone or channel is neither counted nor
// reported, matching the dashboard, whose locale scopes are locale-only. Neither
// is a translation somebody emptied (pgUnwritten), which the dashboard counts as
// not translated.
const shipGatePairs = `
	FROM translations t
	JOIN blocks b ON b.project_id = t.project_id AND b.stream = t.stream AND b.id = t.block_id
	LEFT JOIN items i ON i.project_id = b.project_id AND i.stream = t.stream AND i.name = b.item_name
	LEFT JOIN unnest($6::text[], $7::text[]) AS g(collection_id, gate) ON g.collection_id = i.collection_id
	LEFT JOIN ship_verdicts v ON v.project_id = t.project_id AND v.stream = t.stream
		AND v.block_id = t.block_id AND v.locale = t.locale
		AND v.gate = COALESCE(g.gate, $4) AND v.basis = ` + pgShipBasis

const shipGateScope = `
	WHERE t.project_id = $1 AND t.stream = $2 AND b.translatable AND t.locale = ANY($3)
		AND (t.text <> '' OR NOT (` + pgUnwritten + `))`

// shipGateArgs are the arguments shipGatePairs and shipGateScope read, $1 to $7.
func shipGateArgs(q platstore.ShipGateQuery) []any {
	collections := make([]string, 0, len(q.CollectionGates))
	gates := make([]string, 0, len(q.CollectionGates))
	for id, gate := range q.CollectionGates {
		collections, gates = append(collections, id), append(gates, gate)
	}
	return []any{q.ProjectID, storeutil.DefaultStream(q.Stream), q.Locales, q.Gate, platstore.ShipVoiceScoring, collections, gates}
}

// ShipGateRollup implements platstore.ShipVerdictStore: what the verdicts that
// hold add up to in each collection and locale, and how many pairs have none.
// Everything it touches is a flag or an id: no source runs, no target payloads,
// nothing that grows with how much a block says.
func (s *PostgresStore) ShipGateRollup(ctx context.Context, q platstore.ShipGateQuery) (platstore.ShipGateRollup, error) {
	out := platstore.ShipGateRollup{Scopes: map[string]map[string]platstore.ShipGateCounts{}}
	if len(q.Locales) == 0 {
		return out, nil
	}
	const rollupSQL = `
		WITH held AS (
			SELECT t.locale, COALESCE(i.collection_id, '') AS collection_id,
				v.block_id IS NOT NULL AS judged,
				NOT v.fails AS clean,
				v.same_text, v.found_by_new_checks,
				v.terms = $8 AS terms_unchecked,
				` + pgShipVoiceHeld + ` AS voice_held,
				v.voice` + shipGatePairs + shipGateScope + `
		)
		SELECT collection_id, locale,
			count(*) FILTER (WHERE judged AND NOT clean),
			count(*) FILTER (WHERE judged AND NOT clean AND same_text),
			count(*) FILTER (WHERE judged AND NOT clean AND found_by_new_checks),
			count(*) FILTER (WHERE clean),
			count(*) FILTER (WHERE clean AND voice_held AND voice = $9),
			count(*) FILTER (WHERE clean AND terms_unchecked),
			count(*) FILTER (WHERE clean AND NOT (voice_held AND voice = $9)
				AND (terms_unchecked OR (voice_held AND voice = $10))),
			count(*) FILTER (WHERE clean AND NOT terms_unchecked AND NOT voice_held),
			count(*) FILTER (WHERE judged AND NOT clean AND NOT voice_held),
			count(*) FILTER (WHERE NOT judged)
		FROM held
		GROUP BY collection_id, locale`
	rows, err := s.db.QueryContext(ctx, rollupSQL, append(shipGateArgs(q),
		string(platstore.TermComplianceUnchecked),
		string(platstore.VoiceComplianceBelowBar), string(platstore.VoiceComplianceUnchecked))...)
	if err != nil {
		return out, fmt.Errorf("roll up ship verdicts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var cid, loc string
		var c platstore.ShipGateCounts
		if err := rows.Scan(&cid, &loc, &c.Failing, &c.SameText, &c.FoundByNewChecks, &c.Clean, &c.CleanBelowBar, &c.TermsNotChecked, &c.NotChecked, &c.VoicePending, &c.FailingUnscored, &c.NotJudged); err != nil {
			return out, fmt.Errorf("scan ship verdict rollup: %w", err)
		}
		out.Put(cid, loc, c)
	}
	return out, rows.Err()
}

// StaleShipGate implements platstore.ShipVerdictStore: the pairs with no
// verdict that holds, or whose verdict has no voice standing yet. The last
// verdict of each, held or not, is read for the pairs of the page alone.
func (s *PostgresStore) StaleShipGate(ctx context.Context, q platstore.ShipGateQuery, after platstore.ShipGateRef, limit int) ([]platstore.ShipGateStale, error) {
	if len(q.Locales) == 0 || limit <= 0 {
		return nil, nil
	}
	const staleSQL = `
		SELECT s.block_id, s.locale, s.basis, COALESCE(l.checks, ''),
			CASE WHEN s.held THEN '` + string(platstore.ShipGateDueVoice) + `'
				WHEN l.block_id IS NULL THEN '` + string(platstore.ShipGateDueNew) + `'
				WHEN l.basis <> s.basis THEN '` + string(platstore.ShipGateDueText) + `'
				ELSE '` + string(platstore.ShipGateDueRules) + `' END
		FROM (
			SELECT t.block_id, t.locale, ` + pgShipBasis + ` AS basis, v.block_id IS NOT NULL AS held` + shipGatePairs + shipGateScope + `
				AND (v.block_id IS NULL OR NOT ` + pgShipVoiceHeld + `)
				AND (t.block_id, t.locale) > ($8, $9)
			ORDER BY t.block_id, t.locale
			LIMIT $10) s
		LEFT JOIN ship_verdicts l ON l.project_id = $1 AND l.stream = $2 AND l.block_id = s.block_id AND l.locale = s.locale
		ORDER BY s.block_id, s.locale`
	rows, err := s.db.QueryContext(ctx, staleSQL, append(shipGateArgs(q), after.BlockID, after.Locale, limit)...)
	if err != nil {
		return nil, fmt.Errorf("list stale ship verdicts: %w", err)
	}
	defer rows.Close()
	var stale []platstore.ShipGateStale
	for rows.Next() {
		var st platstore.ShipGateStale
		if err := rows.Scan(&st.BlockID, &st.Locale, &st.Basis, &st.LastChecks, &st.Due); err != nil {
			return nil, fmt.Errorf("scan stale ship verdict: %w", err)
		}
		stale = append(stale, st)
	}
	return stale, rows.Err()
}

// PutShipGateVerdicts implements platstore.ShipVerdictStore. A verdict is
// recorded only where the basis it was computed against is still the basis the
// project holds: the join re-reads the block and the target row and requires the
// same token the caller was handed. A pair whose content moved while the pass
// was computing is therefore not recorded at all, and the next pass recomputes
// it — the one outcome that cannot leave a verdict claiming to have judged
// content it never saw.
//
// The rows are locked in one order, so two passes over the same pairs never
// wait for each other.
func (s *PostgresStore) PutShipGateVerdicts(ctx context.Context, projectID, stream string, verdicts []platstore.ShipGateVerdict) (int, error) {
	if len(verdicts) == 0 {
		return 0, nil
	}
	stream = storeutil.DefaultStream(stream)

	blockIDs := make([]string, 0, len(verdicts))
	locales := make([]string, 0, len(verdicts))
	gates := make([]string, 0, len(verdicts))
	bases := make([]string, 0, len(verdicts))
	fails := make([]bool, 0, len(verdicts))
	sameText := make([]bool, 0, len(verdicts))
	checks := make([]string, 0, len(verdicts))
	termVerdicts := make([]string, 0, len(verdicts))
	voices := make([]string, 0, len(verdicts))
	scores := make([]*int, 0, len(verdicts))
	lost := make([]*string, 0, len(verdicts))
	for _, v := range verdicts {
		blockIDs = append(blockIDs, v.BlockID)
		locales = append(locales, v.Locale)
		gates = append(gates, v.Gate)
		bases = append(bases, v.Basis)
		fails = append(fails, v.Fails)
		sameText = append(sameText, v.Fails && v.SameText)
		checks = append(checks, v.Checks)
		termVerdicts = append(termVerdicts, string(v.Terms))
		voices = append(voices, string(v.Voice))
		score, l, err := voiceScoreColumns(v.VoiceScore)
		if err != nil {
			return 0, fmt.Errorf("store ship verdicts: %w", err)
		}
		scores, lost = append(scores, score), append(lost, l)
	}

	const upsertSQL = `
		INSERT INTO ship_verdicts (project_id, stream, block_id, locale, gate, basis, fails, same_text, checks, terms,
			voice, voice_score, voice_lost, voice_scoring, updated_at, voice_at)
		SELECT $1, $2, p.block_id, p.locale, p.gate, p.basis, p.fails, p.same_text, p.checks, p.terms, p.voice, p.voice_score, p.voice_lost::jsonb, $12, NOW(), NOW()
		FROM unnest($3::text[], $4::text[], $5::text[], $6::text[], $7::bool[], $8::text[], $9::text[], $10::int[], $11::text[], $13::bool[], $14::text[])
			AS p(block_id, locale, gate, basis, fails, terms, voice, voice_score, voice_lost, same_text, checks)
		JOIN blocks b ON b.project_id = $1 AND b.stream = $2 AND b.id = p.block_id
		JOIN translations t ON t.project_id = $1 AND t.stream = $2
			AND t.block_id = p.block_id AND t.locale = p.locale
		WHERE ` + pgShipBasis + ` = p.basis
		ORDER BY p.block_id, p.locale
		ON CONFLICT (project_id, stream, block_id, locale) DO UPDATE
		SET gate = EXCLUDED.gate, basis = EXCLUDED.basis,
			fails = EXCLUDED.fails, same_text = EXCLUDED.same_text, terms = EXCLUDED.terms,
			checks = EXCLUDED.checks,
			found_by_new_checks = EXCLUDED.fails AND EXCLUDED.terms <> $15
				AND (ship_verdicts.found_by_new_checks
					OR (NOT ship_verdicts.fails AND ship_verdicts.checks <> EXCLUDED.checks
						AND ship_verdicts.basis = EXCLUDED.basis)),
			voice = EXCLUDED.voice, voice_scoring = EXCLUDED.voice_scoring,
			voice_score = EXCLUDED.voice_score, voice_lost = EXCLUDED.voice_lost,
			updated_at = EXCLUDED.updated_at, voice_at = EXCLUDED.voice_at`

	res, err := s.db.ExecContext(ctx, upsertSQL,
		projectID, stream, blockIDs, locales, gates, bases, fails, termVerdicts, voices, scores, lost, platstore.ShipVoiceScoring,
		sameText, checks, string(platstore.TermComplianceViolation))
	if err != nil {
		return 0, fmt.Errorf("store ship verdicts: %w", err)
	}
	stored, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store ship verdicts: %w", err)
	}
	return int(stored), nil
}

// RatedLanguages implements platstore.ShipVerdictStore. It asks for one
// translation in each language, and stops there. The answer is the languages
// GetBlockStats finds a translation in.
func (s *PostgresStore) RatedLanguages(ctx context.Context, projectID, stream string, languages, sourceOnly []string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT l.locale FROM unnest($3::text[]) AS l(locale) WHERE EXISTS (
			SELECT 1 FROM translations t
			JOIN blocks b ON b.project_id = t.project_id AND b.stream = t.stream AND b.id = t.block_id
			JOIN items i ON i.project_id = b.project_id AND i.stream = b.stream AND i.name = b.item_name
			WHERE t.project_id = $1 AND t.stream = $2 AND t.locale = l.locale AND NOT (`+pgUnwritten+`)
				AND COALESCE(i.collection_id, '') <> ALL(COALESCE($4::text[], '{}')) AND `+storeutil.PgAsksForTranslation+`)
		 ORDER BY l.locale COLLATE "C"`, projectID, storeutil.DefaultStream(stream), languages, sourceOnly)
	if err != nil {
		return nil, fmt.Errorf("list the languages with a translation: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var locale string
		if err := rows.Scan(&locale); err != nil {
			return nil, fmt.Errorf("scan a language with a translation: %w", err)
		}
		out = append(out, locale)
	}
	return out, rows.Err()
}

// pgFailing joins v, the verdict that translation t of block b fails a check, to a
// query over the project ($1) and the stream ($2). locale is the expression of
// the language. pgFails says the verdict holds: it was judged for what the text
// and its translation say now, under gate.
func pgFailing(locale string) string {
	return ` LEFT JOIN ship_verdicts v ON v.project_id = $1 AND v.stream = $2 AND v.locale = ` + locale + ` AND v.block_id = b.id AND v.fails`
}

func pgFails(gate string) string {
	return `(v.gate = ` + gate + ` AND v.basis = ` + pgShipBasis + `)`
}

// ItemCollections implements platstore.ShipVerdictStore.
func (s *PostgresStore) ItemCollections(ctx context.Context, projectID, stream string, collectionIDs []string) (map[string]string, error) {
	out := map[string]string{}
	if len(collectionIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT name, collection_id FROM items WHERE project_id=$1 AND stream=$2 AND collection_id = ANY($3)`,
		projectID, storeutil.DefaultStream(stream), collectionIDs)
	if err != nil {
		return nil, fmt.Errorf("list the items of collections: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, collectionID string
		if err := rows.Scan(&name, &collectionID); err != nil {
			return nil, fmt.Errorf("scan an item of a collection: %w", err)
		}
		out[name] = collectionID
	}
	return out, rows.Err()
}
