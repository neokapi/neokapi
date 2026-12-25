package server

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// quietJudge gives a server a pass that runs when a test says so.
func quietJudge(s *Server, cs *bstore.PostgresStore) *shipJudge {
	s.shipJudge = &shipJudge{s: s, db: cs.DB().DB, kick: make(chan struct{}, 1)}
	return s.shipJudge
}

// runDue runs the pass a stream waits for as if its time had come.
func (j *shipJudge) runDue(t *testing.T) *shipJudgeWork {
	t.Helper()
	require.Len(t, j.waits, 1)
	j.waits[0].due = time.Now()
	w, _ := j.next()
	require.NotNil(t, w)
	more, err := j.slice(t.Context(), w)
	require.NoError(t, err)
	require.False(t, more)
	return w
}

// putVoiceDay records a state of a project's main stream so many days ago.
func putVoiceDay(t *testing.T, cs *bstore.PostgresStore, projectID string, daysAgo int, state ...platstore.VoiceDay) {
	t.Helper()
	require.NoError(t, cs.PutVoiceDay(t.Context(), projectID, "main", state))
	_, err := cs.DB().ExecContext(t.Context(), `UPDATE voice_days
		SET day = day - $2::int, counted_at = counted_at - make_interval(days => $2::int)
		WHERE project_id=$1 AND stream='main' AND day = (NOW() AT TIME ZONE 'UTC')::date`, projectID, daysAgo)
	require.NoError(t, err)
}

func scoredTexts(texts, score int) platstore.VoiceTally {
	return platstore.VoiceTally{Texts: texts, Score: texts * score}
}

// readVoice calls a voice route of the project as a person who may view it.
func (v *twoVoices) readVoice(t *testing.T, h echo.HandlerFunc, out any) {
	t.Helper()
	rec := failedReadCall(t, v.s, h,
		changeCaller{user: v.userID, perms: platauth.PermViewContent, ws: v.wsID}, v.projID, http.MethodGet, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), out))
}

func (v *twoVoices) summary(t *testing.T) (out VoiceSummary) {
	t.Helper()
	v.readVoice(t, v.s.HandleGetVoiceSummary, &out)
	return out
}

func (v *twoVoices) trend(t *testing.T) (out []VoiceTrendPoint) {
	t.Helper()
	v.readVoice(t, v.s.HandleGetVoiceTrends, &out)
	return out
}

// Each collection's translations count for the voice in force there, and the
// summary follows their present words.
func TestVoiceSummary_CountsThePresentWordsByVoice(t *testing.T) {
	v := newTwoVoices(t)
	at := func(profile string, overall, issues int) VoiceLanguageSummary {
		return VoiceLanguageSummary{Locale: "fr", ProfileID: profile, Overall: &overall, Texts: 1, Issues: issues}
	}
	got := v.summary(t)
	require.NotNil(t, got.Overall)
	assert.Equal(t, 99, *got.Overall)
	assert.Equal(t, 2, got.Texts)
	assert.Zero(t, got.Waiting)
	assert.Equal(t, []VoiceLanguageSummary{at("open-voice", 99, 1), at("strict-voice", 99, 1)}, got.Languages)
	require.NotEmpty(t, got.Dimensions)
	for _, d := range got.Dimensions {
		if d.Dimension == coreprofile.DimensionVocabulary {
			assert.Equal(t, 2, d.Issues)
		} else {
			assert.Zero(t, d.Issues, "%s", d.Dimension)
			assert.Equal(t, 100, d.Score, "%s", d.Dimension)
		}
	}

	changeTargetText(t, v.cs, v.projID, v.block(t, strictDoc).ID, "fr", "Enregistrer l'application")
	v.s.shipInputsChanged(t.Context(), v.wsID, v.projID, "main")
	assert.Equal(t, []VoiceLanguageSummary{at("open-voice", 99, 1), at("strict-voice", 100, 0)}, v.summary(t).Languages)

	v.strict.ConnectorConfig = map[string]string{}
	require.NoError(t, v.cs.UpdateCollection(t.Context(), v.strict))
	v.s.shipInputsChanged(t.Context(), v.wsID, v.projID, "main")
	assert.Equal(t, []VoiceLanguageSummary{at("open-voice", 99, 1)}, v.summary(t).Languages, "no voice, no score")
}

// The summary needs what the page that shows it needs, and holds no text.
func TestVoiceSummary_NeedsTheProjectsContentAndHoldsNone(t *testing.T) {
	v := newTwoVoices(t)
	rec := failedReadCall(t, v.s, v.s.HandleGetVoiceSummary,
		changeCaller{user: v.userID, perms: platauth.PermAll &^ platauth.PermViewContent, ws: v.wsID}, v.projID, http.MethodGet, "")
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body)

	rec = failedReadCall(t, v.s, v.s.HandleGetVoiceSummary,
		changeCaller{user: v.userID, perms: platauth.PermViewContent, ws: v.wsID}, v.projID, http.MethodGet, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body)
	assert.NotContains(t, rec.Body.String(), "Sauver")
	assert.NotContains(t, rec.Body.String(), "Save the app")
}

// While a pass is still to come the summary says how many translations wait,
// and gives no average of the ones before it.
func TestVoiceSummary_SaysHowManyWait(t *testing.T) {
	s, cs, proj, texts := largeProject(t)
	j := quietJudge(s, cs)
	voice := demanding("wide-voice", proj.WorkspaceID)
	require.NoError(t, s.VoiceStore.CreateProfile(t.Context(), voice))
	bindVoiceProfile(t, s, proj.ID, voice.ID)
	v := &twoVoices{s: s, cs: cs, wsID: proj.WorkspaceID, projID: proj.ID}

	got := v.summary(t)
	assert.Nil(t, got.Overall)
	assert.Zero(t, got.Texts)
	assert.Equal(t, texts, got.Waiting)

	require.Len(t, j.queue, 1)
	w, _ := j.next()
	_, err := j.slice(t.Context(), w)
	require.NoError(t, err)
	got = v.summary(t)
	require.NotNil(t, got.Overall)
	assert.Equal(t, 100, *got.Overall)
	assert.Equal(t, texts, got.Texts)
	assert.Zero(t, got.Waiting)
}

// The edits of some minutes make one pass, which records the state they leave.
// The day holds that state once, however many passes record it.
func TestVoiceDay_EditsAreRecordedTogether(t *testing.T) {
	v := newTwoVoices(t)
	j := quietJudge(v.s, v.cs)
	assert.Empty(t, v.trend(t), "a trend starts with the first state recorded")

	v.summary(t)
	require.Empty(t, j.queue, "little enough to judge at once")
	require.Len(t, j.waits, 1)
	due := j.waits[0].due
	assert.WithinDuration(t, time.Now().Add(shipJudgeAfterEdit), due, time.Minute)
	none, in := j.next()
	assert.Nil(t, none)
	assert.Greater(t, in, shipJudgeAfterEdit-time.Minute)

	changeTargetText(t, v.cs, v.projID, v.block(t, strictDoc).ID, "fr", "Enregistrer l'application")
	v.s.shipInputsChanged(t.Context(), v.wsID, v.projID, "main")
	v.summary(t)
	require.Len(t, j.waits, 1, "the second edit is in the pass the first one asked for")
	assert.Equal(t, due, j.waits[0].due, "and does not put it off")
	assert.Empty(t, v.trend(t))

	j.runDue(t)
	today := time.Now().UTC().Format(time.DateOnly)
	want := []VoiceTrendPoint{{Date: today, AvgScore: 99.5, Count: 2}}
	assert.Equal(t, want, v.trend(t))
	j.later(v.projID, "main", 0)
	j.runDue(t)
	assert.Equal(t, want, v.trend(t), "a pass that finds nothing new replaces the state with the same one")

	states, err := v.cs.VoiceDays(t.Context(), map[string]string{v.projID: "main"}, 1)
	require.NoError(t, err)
	var voices []string
	for _, d := range states[v.projID] {
		voices = append(voices, d.Locale+" "+d.ProfileID)
	}
	assert.Equal(t, []string{"fr open-voice", "fr strict-voice"}, voices)
}

// A server that finds the stream judged by another one comes back for it: the
// other may have found nothing left of what this one stored, and announced
// nothing.
func TestShipJudge_ComesBackWhenAnotherServerHoldsTheStream(t *testing.T) {
	v := newTwoVoices(t)
	untranslated := model.NewBlock("b-new", "Close the app")
	require.NoError(t, v.cs.StoreBlocksForItem(t.Context(), v.projID, "main", openDoc,
		[]*model.Block{pendingFrBlock("b-open-voice", "Save the app", "Sauver l'application"), untranslated}))
	v.summary(t)
	j := quietJudge(v.s, v.cs)
	other, err := v.cs.DB().Conn(t.Context())
	require.NoError(t, err)
	defer other.Close()
	lock := "bowrain_ship_judge:" + v.projID + ":main"
	_, err = other.ExecContext(t.Context(), `SELECT pg_advisory_lock(hashtext($1))`, lock)
	require.NoError(t, err)

	events := captureGateEvents(t, v.s)
	w := &shipJudgeWork{shipStream: shipStream{v.projID, "main"}, locales: []string{"fr"}, stored: 2}
	more, err := j.slice(t.Context(), w)
	require.NoError(t, err)
	assert.False(t, more)
	require.Len(t, j.waits, 1)
	assert.WithinDuration(t, time.Now().Add(shipJudgeSlice), j.waits[0].due, 10*time.Second)
	assert.Empty(t, events.drain(t, v.s))

	_, err = other.ExecContext(t.Context(), `SELECT pg_advisory_unlock(hashtext($1))`, lock)
	require.NoError(t, err)
	assert.Equal(t, 2, j.runDue(t).stored)
	assert.Equal(t, []string{"quality.gate.fail translated fr actual=2 required=3 not_checked=false"}, gateLines(events.drain(t, v.s)),
		"the gates are announced for what was judged before")
	assert.Empty(t, j.waits)
}

// A stream that has a pass coming is not asked for again, and what one server
// judged of it is announced by that pass.
func TestShipJudge_AStreamHasOnePassComing(t *testing.T) {
	j := &shipJudge{kick: make(chan struct{}, 1)}
	j.later("p", "main", time.Hour)
	j.later("p", "feature", time.Minute)
	j.want("p", "main", []string{"fr"})
	require.Len(t, j.waits, 1)
	j.later("p", "main", 0)
	require.Len(t, j.waits, 1, "the pass in the queue comes sooner")
	j.putBack(&shipJudgeWork{shipStream: shipStream{"p", "main"}, stored: 7}, time.Hour)

	w, _ := j.next()
	require.NotNil(t, w)
	assert.Equal(t, shipJudgeWork{shipStream: shipStream{"p", "main"}, locales: []string{"fr"}, stored: 7}, shipJudgeWork{
		shipStream: w.shipStream, locales: w.locales, stored: w.stored,
	})
	w, in := j.next()
	assert.Nil(t, w)
	assert.InDelta(t, time.Minute, in, float64(time.Second))
	assert.Equal(t, "feature", j.waits[0].stream)
}

// A list of projects asks once for the state of a project nothing has recorded.
func TestVoiceStates_AsksOnceForAProjectWithNone(t *testing.T) {
	v := newTwoVoices(t)
	j := quietJudge(v.s, v.cs)
	read := func() []platstore.VoiceDay {
		t.Helper()
		states, err := v.s.voiceStates(t.Context(), []*platstore.Project{v.project(t), nil}, 30)
		require.NoError(t, err)
		return states[v.projID]
	}
	assert.Empty(t, read())
	assert.Empty(t, read())
	j.runDue(t)
	sum := voiceTotal(lastVoiceState(read()))
	assert.Equal(t, 2, sum.Texts, "judged and recorded without anybody opening the project")

	_, err := v.cs.DB().ExecContext(t.Context(), `DELETE FROM voice_days`)
	require.NoError(t, err)
	assert.Empty(t, read())
	assert.Empty(t, j.waits, "a project with no voice has no state, and is not asked about at every read")
}

// A deleted project's pass ends, and the next stream has its turn.
func TestShipJudge_AProjectDeletedMeanwhile(t *testing.T) {
	v := newTwoVoices(t)
	j := quietJudge(v.s, v.cs)
	j.later(v.projID, "main", 0)
	require.NoError(t, v.cs.DeleteProject(t.Context(), v.projID))
	assert.Zero(t, j.runDue(t).stored)
}

// A day a pass was under way holds part of the translations. The trend says so,
// and the drift leaves the day out.
func TestVoiceDrift_LeavesOutADayWithTranslationsWaiting(t *testing.T) {
	day := func(date string, texts, score, waiting int) platstore.VoiceDay {
		tally := scoredTexts(texts, score)
		tally.Waiting = waiting
		return platstore.VoiceDay{Day: date, Locale: "fr", ProfileID: "v", VoiceTally: tally}
	}
	trend := voiceTrend([]platstore.VoiceDay{
		day("2026-12-20", 100, 92, 0),
		day("2026-12-21", 0, 0, 100),
		day("2026-12-22", 10, 40, 90),
		day("2026-12-23", 50, 90, 0), day("2026-12-23", 50, 94, 0),
	})
	assert.Equal(t, []VoiceTrendPoint{
		{Date: "2026-12-20", AvgScore: 92, Count: 100},
		{Date: "2026-12-22", AvgScore: 40, Count: 10, Waiting: 90},
		{Date: "2026-12-23", AvgScore: 92, Count: 100},
	}, trend, "a day nothing had a score on has no point")
	drift := voiceDrift(trend, coreprofile.DriftConfig{RecentDays: 1, DropPoints: 10})
	assert.InDelta(t, 92, drift.BaselineAvg, 0.01)
	assert.False(t, drift.Drifted)
	assert.False(t, voiceDrift(trend[:2], coreprofile.DriftConfig{RecentDays: 1, DropPoints: 10}).Drifted)
}

// The languages of a pass asked for later are the ones the content has when it
// starts.
func TestShipJudge_APassAskedForLaterReadsItsLanguages(t *testing.T) {
	v := newTwoVoices(t)
	j := quietJudge(v.s, v.cs)
	j.later(v.projID, "main", time.Hour)
	german := pendingFrBlock("b-de", "Close the app", "Fermer l'application")
	german.SetTargetText(model.LocaleID("de"), "App beenden")
	require.NoError(t, v.cs.StoreBlocksForItem(t.Context(), v.projID, "main", openDoc, []*model.Block{german}))
	assert.Equal(t, 3, j.runDue(t).stored)
	states, err := v.cs.VoiceDays(t.Context(), map[string]string{v.projID: "main"}, 1)
	require.NoError(t, err)
	assert.Equal(t, 3, voiceTotal(states[v.projID]).Texts)
}
