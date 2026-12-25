package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// The ledger holds verdicts that name no wording, from pushes that arrived
// before a push named what it judged. Version 118 names each of them once, where
// the store shows which wording was judged (judgedWording), and leaves the
// others as they are. An approval left so approves nothing. A rejection left so
// holds back the translation there is until somebody writes another
// (platstore.RejectsTranslation).

const (
	// nameVerdictsRead is how many verdicts one read takes, with their
	// translations.
	nameVerdictsRead = 500
	// nameVerdictsWrite is how many one statement names.
	nameVerdictsWrite = 1000
	// nameVerdictsTries is how often a row that another transaction holds is
	// tried, nameVerdictsPause apart. A row still held then is left as it is.
	nameVerdictsTries = 5
	nameVerdictsPause = time.Second
)

// verdictKey is the primary key of unit_decisions.
type verdictKey struct{ project, stream, item, unit, variant string }

// unnamedVerdict is a stored verdict on a translation that names no wording,
// and what the store holds for the translation now.
type unnamedVerdict struct {
	verdictKey
	review  string // the review state, which its history rows carry
	written string // the transaction that last wrote the row
	// block is the block of the unit, held under the stream value at. Both are
	// empty where the store has none.
	block, at string
	edition   model.EditionKey
	present   string // the revision of the translation now, "" for none
	// agrees says that the store itself has the verdict for the present
	// wording: the translation is approved, or it is rejected and carries no
	// current draft mark, so nobody has written it since.
	agrees  bool
	history verdictHistory
	judged  string // the revision the verdict is given
}

func (v *unnamedVerdict) rejects() bool { return v.review == venue.ReviewStateRejected }

// verdictHistory is what the history of a translation says about a verdict on
// it, taken a row at a time in the order the rows were written.
type verdictHistory struct {
	latest  *string // the wording so far, "" for none, or nil before the first row
	judged  *string // latest as the verdict found it
	decided bool    // the verdict is in the history
	changed bool    // the words changed after it
	unclear bool    // it was recorded again after they had
}

func (h *verdictHistory) take(changeType, coded, review, verdict string) {
	switch {
	case IsContentHistory(changeType):
		h.latest, h.changed = &coded, h.decided
	case changeType != "decision" || review != verdict:
		// Another decision was recorded or gave way (decision_superseded),
		// so an earlier row need not be the verdict the ledger holds.
		*h = verdictHistory{latest: h.latest}
	case !h.decided:
		h.decided, h.judged = true, h.latest
	case h.changed:
		// The row does not tell a note added to the verdict from a new
		// verdict on the new wording.
		h.unclear = true
	}
}

// judgedWording is the revision of the wording the verdict judged, or "" where
// the store does not show it.
//
// The history has the wording the translation had at the verdict. It records a
// change of the words and not one of the codes alone, so where the revision has
// changed since and the words have not, nothing says whether the verdict came
// before that or after. The verdict is given for the present wording only where
// the store agrees with it. So nobody's decision comes to stand for a wording
// that person is not known to have judged.
//
// The source a verdict was given for stays unknown where the record names none.
// A change of the source leaves no trace in the history of a translation that
// was not approved at the time.
func (v *unnamedVerdict) judgedWording() string {
	h := v.history
	if !h.decided || h.unclear {
		return ""
	}
	if h.judged == nil { // written before the first row
		if v.agrees && !h.changed {
			return v.present
		}
		return ""
	}
	var runs []model.Run
	if *h.judged == "" || json.Unmarshal([]byte(*h.judged), &runs) != nil {
		return ""
	}
	judged := model.RunsRevision(v.edition, runs)
	if judged == v.present && v.agrees || judged != v.present && h.changed {
		return judged
	}
	return ""
}

// nameVerdicts is version 118. It reads the verdicts that name no wording in
// batches, without a lock, and then writes the names it found. It leaves a row
// that was written after it was read, and one that another transaction holds
// for longer than a few seconds. All of it is in the migration's transaction, so
// a server that stops halfway leaves every row as it was and the next start
// begins again.
//
// The log line has four numbers and no name of a project, an item or a person.
func nameVerdicts(ctx context.Context, tx *sql.Tx) error {
	var found []*unnamedVerdict
	var named, unnamed verdictCount
	for after := (verdictKey{}); ; {
		read, last, err := readUnnamedVerdicts(ctx, tx, after)
		if err != nil {
			return err
		}
		if last == (verdictKey{}) {
			break
		}
		after = last
		if err := readVerdictHistories(ctx, tx, read); err != nil {
			return err
		}
		for _, v := range read {
			if v.judged = v.judgedWording(); v.judged == "" {
				unnamed.add(v)
				continue
			}
			found = append(found, v)
		}
	}
	for part := range slices.Chunk(found, nameVerdictsWrite) {
		left, err := writeVerdictNames(ctx, tx, part, &named)
		if err != nil {
			return err
		}
		for _, v := range left {
			unnamed.add(v)
		}
	}
	slog.InfoContext(ctx, "named the wording of stored verdicts",
		"approvals", named.approvals, "rejections", named.rejections,
		"unnamed_approvals", unnamed.approvals, "unnamed_rejections", unnamed.rejections)
	return nil
}

// verdictCount counts verdicts of each kind.
type verdictCount struct{ approvals, rejections int }

func (c *verdictCount) add(v *unnamedVerdict) {
	if v.rejects() {
		c.rejections++
		return
	}
	c.approvals++
}

// readUnnamedVerdicts reads the next records after the key after that name no
// wording, and returns the verdicts on translations among them and the last key
// it read, which is empty at the end.
func readUnnamedVerdicts(ctx context.Context, tx *sql.Tx, after verdictKey) ([]*unnamedVerdict, verdictKey, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT d.project_id, d.stream, d.item_id, d.unit, d.variant, d.review_state, d.status, d.written_xid::text,
			p.default_source_language, COALESCE(b.id, ''), COALESCE(b.stream, ''),
			COALESCE(d.draft_basis <> '' AND d.draft_basis = b.source_revision, FALSE), t.target_json::text
		FROM unit_decisions d
		JOIN projects p ON p.id = d.project_id
		LEFT JOIN LATERAL (SELECT b.id, b.stream, b.source_revision FROM blocks b
			WHERE b.project_id = d.project_id AND b.item_id = d.item_id AND b.source_id = d.unit AND b.source_id <> ''
				AND b.stream = ANY(CASE WHEN d.stream = $6 THEN ARRAY[$6, $7] ELSE ARRAY[d.stream] END)
			ORDER BY b.stream = d.stream DESC LIMIT 1) b ON TRUE
		LEFT JOIN translations t ON t.project_id = d.project_id AND t.stream = b.stream
			AND t.block_id = b.id AND t.locale = d.variant
		WHERE d.revision = '' AND (d.project_id, d.stream, d.item_id, d.unit, d.variant) > ($1, $2, $3, $4, $5)
		ORDER BY d.project_id, d.stream, d.item_id, d.unit, d.variant LIMIT $8`,
		after.project, after.stream, after.item, after.unit, after.variant,
		mainStream, platstore.StreamRetired, nameVerdictsRead)
	if err != nil {
		return nil, verdictKey{}, fmt.Errorf("read the verdicts that name no wording: %w", err)
	}
	defer rows.Close()
	var out []*unnamedVerdict
	var last verdictKey
	for rows.Next() {
		var v unnamedVerdict
		var status string
		var source model.LocaleID
		var drafted bool
		var target []byte
		if err := rows.Scan(&v.project, &v.stream, &v.item, &v.unit, &v.variant, &v.review, &status, &v.written,
			&source, &v.block, &v.at, &drafted, &target); err != nil {
			return nil, verdictKey{}, fmt.Errorf("scan a verdict that names no wording: %w", err)
		}
		last = v.verdictKey
		if !v.rejects() && !(venue.UnitDecision{Status: status, ReviewState: v.review}).CarriesVerdict() {
			continue // a note, an assignee, or what was produced
		}
		if v.edition, err = model.ParseEditionKey(v.variant); err != nil || v.edition.Locale == source {
			continue // an approval of the source is about its basis
		}
		if len(target) > 0 {
			t, err := UnmarshalTargetJSON(target)
			if err != nil {
				return nil, verdictKey{}, fmt.Errorf("read the translation of a verdict that names no wording: %w", err)
			}
			v.present = model.RunsRevision(v.edition, t.Runs)
			if v.rejects() {
				v.agrees = !drafted
			} else {
				v.agrees = model.TargetStatus(t.Status) == model.TargetStatusEstablished
			}
		}
		out = append(out, &v)
	}
	return out, last, rows.Err()
}

// readVerdictHistories reads the history of each verdict's translation.
func readVerdictHistories(ctx context.Context, tx *sql.Tx, verdicts []*unnamedVerdict) error {
	projects, streams, blocks, variants := verdictTranslations(verdicts)
	rows, err := tx.QueryContext(ctx, `
		SELECT k.n, h.change_type, h.coded_text, h.origin
		FROM unnest($1::text[], $2::text[], $3::text[], $4::text[])
			WITH ORDINALITY AS k(project_id, stream, block_id, locale, n)
		JOIN block_history h USING (project_id, stream, block_id, locale)
		WHERE h.change_type IN ('decision', 'decision_superseded') OR h.change_type IN `+contentHistoryTypes+`
		ORDER BY k.n, h.id`,
		projects, streams, blocks, variants)
	if err != nil {
		return fmt.Errorf("read the history of the verdicts that name no wording: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var n int
		var changeType, coded, review string
		if err := rows.Scan(&n, &changeType, &coded, &review); err != nil {
			return fmt.Errorf("scan the history of a verdict that names no wording: %w", err)
		}
		v := verdicts[n-1]
		v.history.take(changeType, coded, review, v.review)
	}
	return rows.Err()
}

// writeVerdictNames writes the names of verdicts, adds those it named to named
// and returns the others. A row that another transaction holds is tried again,
// so this never waits for a push, and a push waits for it no longer than those
// tries take.
func writeVerdictNames(ctx context.Context, tx *sql.Tx, verdicts []*unnamedVerdict, named *verdictCount) ([]*unnamedVerdict, error) {
	for try := 1; ; try++ {
		written, err := writeFreeVerdictNames(ctx, tx, verdicts)
		if err != nil {
			return nil, err
		}
		var rest []*unnamedVerdict
		for i, v := range verdicts {
			if !written[i] {
				rest = append(rest, v)
				continue
			}
			named.add(v)
		}
		verdicts = rest
		if len(rest) == 0 || try == nameVerdictsTries {
			return rest, nil
		}
		if held, err := anyVerdictHeld(ctx, tx, rest); err != nil || !held {
			return rest, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(nameVerdictsPause):
		}
	}
}

// writeFreeVerdictNames names the verdicts whose rows are free and as they were
// read, and returns which those are.
//
// updated_at stays, because a name is no new decision. A review deck finds the
// facts it holds about a translation out of date by that time, so the facts
// about a rejection are marked here to be found again.
func writeFreeVerdictNames(ctx context.Context, tx *sql.Tx, verdicts []*unnamedVerdict) (map[int]bool, error) {
	revisions := make([]string, len(verdicts))
	for i, v := range verdicts {
		revisions[i] = v.judged
	}
	rows, err := tx.QueryContext(ctx, `
		WITH free AS (SELECT k.n, d.project_id, d.stream, d.item_id, d.unit, d.variant
			FROM `+verdictRowsAsRead+` FOR UPDATE OF d SKIP LOCKED)
		UPDATE unit_decisions d SET revision = ($7::text[])[free.n] FROM free
		WHERE d.project_id = free.project_id AND d.stream = free.stream AND d.item_id = free.item_id
			AND d.unit = free.unit AND d.variant = free.variant
		RETURNING free.n`, append(verdictRowArgs(verdicts), revisions)...)
	if err != nil {
		return nil, fmt.Errorf("name the wording of stored verdicts: %w", err)
	}
	defer rows.Close()
	named := map[int]bool{}
	var rejected []*unnamedVerdict
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return nil, fmt.Errorf("name the wording of stored verdicts: %w", err)
		}
		named[n-1] = true
		if verdicts[n-1].rejects() {
			rejected = append(rejected, verdicts[n-1])
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("name the wording of stored verdicts: %w", err)
	}
	rows.Close()
	if len(rejected) == 0 {
		return named, nil
	}
	projects, streams, blocks, variants := verdictTranslations(rejected)
	if _, err := tx.ExecContext(ctx, `
		WITH free AS (SELECT f.project_id, f.stream, f.block_id, f.locale
			FROM unnest($1::text[], $2::text[], $3::text[], $4::text[]) AS k(project_id, stream, block_id, locale)
			JOIN review_deck_facts f USING (project_id, stream, block_id, locale)
			FOR UPDATE OF f SKIP LOCKED)
		UPDATE review_deck_facts f SET policy = '' FROM free
		WHERE f.project_id = free.project_id AND f.stream = free.stream
			AND f.block_id = free.block_id AND f.locale = free.locale`,
		projects, streams, blocks, variants); err != nil {
		return nil, fmt.Errorf("mark the review deck's facts about rejected translations: %w", err)
	}
	return named, nil
}

// anyVerdictHeld reports whether one of the verdicts that writeFreeVerdictNames
// passed over is still as it was read, which it is only while another
// transaction holds its row.
func anyVerdictHeld(ctx context.Context, tx *sql.Tx, verdicts []*unnamedVerdict) (bool, error) {
	var held bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM `+verdictRowsAsRead+`)`,
		verdictRowArgs(verdicts)...).Scan(&held); err != nil {
		return false, fmt.Errorf("look for verdicts another transaction holds: %w", err)
	}
	return held, nil
}

// verdictRowsAsRead joins the rows d of a list of verdicts that nothing has
// written since they were read, binding verdictRowArgs. k.n is a verdict's place
// in the list, from 1.
const verdictRowsAsRead = `unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[])
		WITH ORDINALITY AS k(project_id, stream, item_id, unit, variant, written, n)
	JOIN unit_decisions d ON d.project_id = k.project_id AND d.stream = k.stream AND d.item_id = k.item_id
		AND d.unit = k.unit AND d.variant = k.variant AND d.written_xid::text = k.written`

func verdictRowArgs(verdicts []*unnamedVerdict) []any {
	columns := make([][]string, 6)
	for _, v := range verdicts {
		for i, value := range []string{v.project, v.stream, v.item, v.unit, v.variant, v.written} {
			columns[i] = append(columns[i], value)
		}
	}
	args := make([]any, 0, len(columns)+1)
	for _, c := range columns {
		args = append(args, c)
	}
	return args
}

// verdictTranslations is the key of each verdict's translation, by column.
func verdictTranslations(verdicts []*unnamedVerdict) (projects, streams, blocks, variants []string) {
	for _, v := range verdicts {
		projects, streams = append(projects, v.project), append(streams, v.at)
		blocks, variants = append(blocks, v.block), append(variants, v.variant)
	}
	return projects, streams, blocks, variants
}
