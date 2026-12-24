package store

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// scored is the tally of one translation with so many findings against words.
func scored(findings int) platstore.VoiceTally {
	found := make([]coreprofile.VoiceFinding, findings)
	for i := range found {
		found[i] = coreprofile.VoiceFinding{Category: string(coreprofile.DimensionVocabulary), Fails: true}
	}
	return platstore.VoiceTallyOf(coreprofile.CalculateScore(found))
}

// The scores add up by collection and language. A pair whose standing does not
// hold waits and takes no part in the sum, and one with no voice has neither.
func TestVoiceTallies(t *testing.T) {
	s := newTestStore(t)
	p := seedShipGateProject(t, s)
	_, ids := shipGateNames(t, s, p.ID)
	fr := string(model.LocaleFrench)
	q := shipGateQuery(p.ID, "gate-1")
	tallies := func() map[string]map[string]platstore.VoiceTally {
		t.Helper()
		got, err := s.VoiceTallies(t.Context(), q)
		require.NoError(t, err)
		return got
	}
	require.Equal(t, 2, tallies()["col-a"][fr].Waiting)
	require.Equal(t, 1, tallies()["col-b"][fr].Waiting)

	scores := map[string]platstore.VoiceTally{ids["b1"]: scored(0), ids["b2"]: scored(2), ids["b4"]: scored(1)}
	judge := func() {
		t.Helper()
		var verdicts []platstore.ShipGateVerdict
		for _, st := range staleUnder(t, s, q) {
			verdicts = append(verdicts, platstore.ShipGateVerdict{
				ShipGateRef: st.ShipGateRef, Gate: q.Gate, Basis: st.Basis,
				Fails: st.BlockID == ids["b2"], Terms: platstore.TermComplianceCompliant,
				Voice: platstore.VoiceCompliancePassing, VoiceScore: scores[st.BlockID],
			})
		}
		_, err := s.PutShipGateVerdicts(t.Context(), p.ID, "main", verdicts)
		require.NoError(t, err)
	}
	judge()
	var both platstore.VoiceTally
	both.Add(scores[ids["b1"]])
	both.Add(scores[ids["b2"]])
	got := tallies()
	assert.Equal(t, both, got["col-a"][fr], "a translation that fails the checks is scored like any other")
	assert.Equal(t, scores[ids["b4"]], got["col-b"][fr])

	require.NoError(t, s.StoreBlocksForItem(t.Context(), p.ID, "main", "a.json", shipGateItemA("réécrit")))
	b2 := scores[ids["b2"]]
	b2.Waiting = 1
	assert.Equal(t, b2, tallies()["col-a"][fr], "a rewritten translation waits for the score of its new words")

	judge()
	_, err := s.db.ExecContext(t.Context(), `UPDATE ship_verdicts SET voice_scoring = voice_scoring - 1`)
	require.NoError(t, err)
	assert.Equal(t, platstore.VoiceTally{Waiting: 2}, tallies()["col-a"][fr], "scores of an earlier scoring do not count")

	storeVerdicts(t, s, p.ID, q.Gate, staleUnder(t, s, q), nil, nil, nil)
	assert.Equal(t, platstore.VoiceTally{}, tallies()["col-a"][fr], "no voice, no score, and nothing to wait for")
}

func voiceDay(locale, profile string, tally platstore.VoiceTally) platstore.VoiceDay {
	return platstore.VoiceDay{Locale: locale, ProfileID: profile, VoiceTally: tally}
}

// A day holds the last state recorded on it. Two writers at the same time leave
// the state of one of them, and never the sum or a mix.
func TestPutVoiceDay_ReplacesTheDay(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p := seedShipGateProject(t, s)
	read := func() []platstore.VoiceDay {
		t.Helper()
		got, err := s.VoiceDays(ctx, map[string]string{p.ID: "main"}, 30)
		require.NoError(t, err)
		for i := range got[p.ID] {
			assert.WithinDuration(t, time.Now(), got[p.ID][i].CountedAt, time.Minute)
			assert.Equal(t, got[p.ID][i].CountedAt.UTC().Format(time.DateOnly), got[p.ID][i].Day)
			got[p.ID][i].CountedAt, got[p.ID][i].Day = time.Time{}, ""
		}
		return got[p.ID]
	}
	morning := []platstore.VoiceDay{voiceDay("de", "acme", scored(1)), voiceDay("fr", "acme", scored(2)), voiceDay("fr", "guides", scored(0))}
	evening := []platstore.VoiceDay{voiceDay("fr", "acme", platstore.VoiceTally{Texts: 3, Waiting: 2, Score: 260})}
	require.NoError(t, s.PutVoiceDay(ctx, p.ID, "main", morning))
	assert.Equal(t, morning, read())
	require.NoError(t, s.PutVoiceDay(ctx, p.ID, "", evening))
	assert.Equal(t, evening, read(), "a language or a voice the content left is gone from the day")

	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			state := morning
			if i%2 == 0 {
				state = evening
			}
			assert.NoError(t, s.PutVoiceDay(ctx, p.ID, "main", state))
		})
	}
	wg.Wait()
	assert.Contains(t, [][]platstore.VoiceDay{morning, evening}, read())

	require.NoError(t, s.PutVoiceDay(ctx, p.ID, "main", nil))
	assert.Empty(t, read())
}

// The states of the days asked for come oldest first, and the last one comes
// whenever it was recorded. Every project answers for the stream named.
func TestVoiceDays(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	p, old, none := seedShipGateProject(t, s), seedShipGateProject(t, s), seedShipGateProject(t, s)
	put := func(projectID, stream string, daysAgo, score int) {
		t.Helper()
		require.NoError(t, s.PutVoiceDay(ctx, projectID, stream,
			[]platstore.VoiceDay{voiceDay("fr", "acme", platstore.VoiceTally{Texts: 1, Score: score})}))
		_, err := s.db.ExecContext(ctx, `UPDATE voice_days SET day = day - $3::int WHERE project_id=$1 AND stream=$2
			AND day = (NOW() AT TIME ZONE 'UTC')::date`, projectID, stream, daysAgo)
		require.NoError(t, err)
	}
	put(p.ID, "main", 40, 50)
	put(p.ID, "main", 3, 70)
	put(p.ID, "main", 0, 90)
	put(p.ID, "feature", 0, 10)
	put(old.ID, "main", 100, 40)
	put(old.ID, "main", 90, 60)

	scores := func(days int) map[string][]int {
		t.Helper()
		got, err := s.VoiceDays(ctx, map[string]string{p.ID: "main", old.ID: "", none.ID: "main"}, days)
		require.NoError(t, err)
		out := map[string][]int{}
		for id, states := range got {
			for _, d := range states {
				out[id] = append(out[id], d.Score)
			}
		}
		return out
	}
	assert.Equal(t, map[string][]int{p.ID: {70, 90}, old.ID: {60}}, scores(30))
	assert.Equal(t, map[string][]int{p.ID: {90}, old.ID: {60}}, scores(1), "one day is the present one")
	assert.Equal(t, map[string][]int{p.ID: {50, 70, 90}, old.ID: {40, 60}}, scores(366))

	require.NoError(t, s.CreateStream(ctx, &platstore.Stream{ProjectID: p.ID, Name: "feature", Parent: "main"}))
	require.NoError(t, s.DeleteStream(ctx, p.ID, "feature"))
	got, err := s.VoiceDays(ctx, map[string]string{p.ID: "feature"}, 30)
	require.NoError(t, err)
	assert.Empty(t, got, "a stream's states go with it")
	assert.Equal(t, []int{70, 90}, scores(30)[p.ID])
}
