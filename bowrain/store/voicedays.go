package store

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

var _ platstore.VoiceTallyStore = (*PostgresStore)(nil)

func lostJSON(lost map[coreprofile.Dimension]platstore.VoiceLoss) (string, error) {
	if len(lost) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(lost)
	return string(b), err
}

// readLost reads what lostJSON wrote.
func readLost(b []byte) (lost map[coreprofile.Dimension]platstore.VoiceLoss, err error) {
	if string(b) == "{}" {
		return nil, nil
	}
	err = json.Unmarshal(b, &lost)
	return lost, err
}

// voiceScoreColumns are a verdict's voice_score and voice_lost: both NULL for a
// translation with no score, and voice_lost for one nothing was found in.
func voiceScoreColumns(t platstore.VoiceTally) (score *int, lost *string, err error) {
	if t.Texts == 0 {
		return nil, nil, nil
	}
	if len(t.Lost) == 0 {
		return &t.Score, nil, nil
	}
	l, err := lostJSON(t.Lost)
	return &t.Score, &l, err
}

// VoiceTallies implements platstore.VoiceTallyStore. The scores are numbers on
// the verdicts, so it reads no text and no finding.
func (s *PostgresStore) VoiceTallies(ctx context.Context, q platstore.ShipGateQuery) (map[string]map[string]platstore.VoiceTally, error) {
	out := map[string]map[string]platstore.VoiceTally{}
	if len(q.Locales) == 0 {
		return out, nil
	}
	const tallySQL = `
		WITH pairs AS MATERIALIZED (
			SELECT COALESCE(i.collection_id, '') AS collection_id, t.locale,
				` + pgShipVoiceHeld + ` AS held, v.voice_score, v.voice_lost` + shipGatePairs + shipGateScope + `
		), sums AS (
			SELECT collection_id, locale,
				count(voice_score) FILTER (WHERE held) AS texts,
				count(*) FILTER (WHERE NOT held) AS waiting,
				COALESCE(sum(voice_score) FILTER (WHERE held), 0) AS score
			FROM pairs
			GROUP BY collection_id, locale
		), dimensions AS (
			SELECT p.collection_id, p.locale, l.key AS dimension,
				sum((l.value ->> 'points')::int) AS points,
				sum((l.value ->> 'penalty')::int) AS penalty,
				sum((l.value ->> 'issues')::int) AS issues
			FROM pairs p, jsonb_each(p.voice_lost) l
			WHERE p.held
			GROUP BY p.collection_id, p.locale, l.key
		), lost AS (
			SELECT collection_id, locale, jsonb_object_agg(dimension,
				jsonb_build_object('points', points, 'penalty', penalty, 'issues', issues)) AS lost
			FROM dimensions
			GROUP BY collection_id, locale
		)
		SELECT collection_id, locale, texts, waiting, score, COALESCE(lost, '{}')
		FROM sums LEFT JOIN lost USING (collection_id, locale)`
	rows, err := s.db.QueryContext(ctx, tallySQL, shipGateArgs(q)...)
	if err != nil {
		return nil, fmt.Errorf("add up the voice scores: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var collection, locale string
		var t platstore.VoiceTally
		var lost []byte
		if err := rows.Scan(&collection, &locale, &t.Texts, &t.Waiting, &t.Score, &lost); err != nil {
			return nil, fmt.Errorf("scan the voice scores: %w", err)
		}
		if t.Lost, err = readLost(lost); err != nil {
			return nil, fmt.Errorf("read the voice scores: %w", err)
		}
		if out[collection] == nil {
			out[collection] = map[string]platstore.VoiceTally{}
		}
		out[collection][locale] = t
	}
	return out, rows.Err()
}

// PutVoiceDay implements platstore.VoiceTallyStore. Writers of one stream take
// turns, so a day holds the state of one of them and never a mix.
func (s *PostgresStore) PutVoiceDay(ctx context.Context, projectID, stream string, state []platstore.VoiceDay) error {
	stream = storeutil.DefaultStream(stream)
	var locales, profiles, lost []string
	var texts, waiting, scores []int
	for _, d := range state {
		l, err := lostJSON(d.Lost)
		if err != nil {
			return fmt.Errorf("record the voice scores of the day: %w", err)
		}
		locales, profiles, lost = append(locales, d.Locale), append(profiles, d.ProfileID), append(lost, l)
		texts, waiting, scores = append(texts, d.Texts), append(waiting, d.Waiting), append(scores, d.Score)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("record the voice scores of the day: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`,
		"bowrain_voice_day:"+projectID+":"+stream); err != nil {
		return fmt.Errorf("record the voice scores of the day: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM voice_days WHERE project_id = $1 AND stream = $2 AND day = (NOW() AT TIME ZONE 'UTC')::date`,
		projectID, stream); err != nil {
		return fmt.Errorf("record the voice scores of the day: %w", err)
	}
	if len(state) > 0 {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO voice_days (project_id, stream, day, locale, profile_id, texts, waiting, score, lost, counted_at)
			SELECT $1, $2, (NOW() AT TIME ZONE 'UTC')::date, d.locale, d.profile_id, d.texts, d.waiting, d.score, d.lost::jsonb, NOW()
			FROM unnest($3::text[], $4::text[], $5::int[], $6::int[], $7::bigint[], $8::text[])
				AS d(locale, profile_id, texts, waiting, score, lost)`,
			projectID, stream, locales, profiles, texts, waiting, scores, lost); err != nil {
			return fmt.Errorf("record the voice scores of the day: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("record the voice scores of the day: %w", err)
	}
	return nil
}

// VoiceDays implements platstore.VoiceTallyStore.
func (s *PostgresStore) VoiceDays(ctx context.Context, streams map[string]string, days int) (map[string][]platstore.VoiceDay, error) {
	out := make(map[string][]platstore.VoiceDay, len(streams))
	if len(streams) == 0 {
		return out, nil
	}
	projects := slices.Sorted(maps.Keys(streams))
	names := make([]string, len(projects))
	for i, id := range projects {
		names[i] = storeutil.DefaultStream(streams[id])
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT d.project_id, d.day, d.locale, d.profile_id, d.texts, d.waiting, d.score, d.lost, d.counted_at
		FROM unnest($1::text[], $2::text[]) AS p(project_id, stream)
		JOIN voice_days d ON d.project_id = p.project_id AND d.stream = p.stream
		WHERE d.day > (NOW() AT TIME ZONE 'UTC')::date - $3::int
			OR d.day = (SELECT max(l.day) FROM voice_days l WHERE l.project_id = p.project_id AND l.stream = p.stream)
		ORDER BY d.project_id, d.day, d.locale, d.profile_id`, projects, names, days)
	if err != nil {
		return nil, fmt.Errorf("read the voice scores by day: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var projectID string
		var d platstore.VoiceDay
		var day time.Time
		var lost []byte
		if err := rows.Scan(&projectID, &day, &d.Locale, &d.ProfileID, &d.Texts, &d.Waiting, &d.Score, &lost, &d.CountedAt); err != nil {
			return nil, fmt.Errorf("scan the voice scores of a day: %w", err)
		}
		if d.Lost, err = readLost(lost); err != nil {
			return nil, fmt.Errorf("read the voice scores of a day: %w", err)
		}
		d.Day = day.Format(time.DateOnly)
		out[projectID] = append(out[projectID], d)
	}
	return out, rows.Err()
}
