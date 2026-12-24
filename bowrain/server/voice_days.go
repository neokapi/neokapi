package server

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// The averages of the voice are counted from the ship verdicts, which hold the
// score of each translation's present words against the voice where it sits. One
// project's page counts them as they stand (HandleGetVoiceSummary). A trend, the
// drift and the lists of projects read the state each day ended with, which a
// pass of the ship judge records (recordVoiceDay).

// maxVoiceTrendDays is how far back a trend goes.
const maxVoiceTrendDays = 366

// voiceStanding is what the voice scores of a stream's present translations add
// up to, by language and by the voice in force. Content no voice governs has no
// part in it. A store that keeps no verdicts has none.
func voiceStanding(ctx context.Context, cs store.ContentStore, q store.ShipGateQuery, gate *termGate) ([]store.VoiceDay, error) {
	vt, ok := store.VoiceTallies(cs)
	if !ok {
		return nil, nil
	}
	byCollection, err := vt.VoiceTallies(ctx, q)
	if err != nil {
		return nil, err
	}
	var out []store.VoiceDay
	for collection, byLocale := range byCollection {
		for loc, tally := range byLocale {
			voice := gate.voiceIn(collection, model.LocaleID(loc)).profile
			if voice == nil {
				continue
			}
			i := slices.IndexFunc(out, func(d store.VoiceDay) bool { return d.Locale == loc && d.ProfileID == voice.ID })
			if i < 0 {
				i = len(out)
				out = append(out, store.VoiceDay{Locale: loc, ProfileID: voice.ID})
			}
			out[i].Add(tally)
		}
	}
	slices.SortFunc(out, func(a, b store.VoiceDay) int {
		return cmp.Or(cmp.Compare(a.Locale, b.Locale), cmp.Compare(a.ProfileID, b.ProfileID))
	})
	return out, nil
}

// recordVoiceDay records what a stream's voice scores add up to as the state of
// the present day. A failure is logged: the next pass over the stream records
// the state it finds.
func (s *Server) recordVoiceDay(ctx context.Context, q store.ShipGateQuery, gate *termGate) {
	vt, ok := store.VoiceTallies(s.ContentStore)
	if !ok {
		return
	}
	state, err := voiceStanding(ctx, s.ContentStore, q, gate)
	if err == nil {
		err = vt.PutVoiceDay(ctx, q.ProjectID, q.Stream, state)
	}
	if err != nil {
		slog.WarnContext(ctx, "voice: what the scores add up to was not recorded",
			"project", q.ProjectID, "stream", q.Stream, "error", err)
	}
}

// voiceStates reads the recorded states of each project's default stream for the
// last days days, and the last one however old it is. For a stream nothing has
// recorded a state of, it asks for a pass that does.
func (s *Server) voiceStates(ctx context.Context, projects []*store.Project, days int) (map[string][]store.VoiceDay, error) {
	vt, ok := store.VoiceTallies(s.ContentStore)
	if !ok {
		return nil, nil
	}
	streams := make(map[string]string, len(projects))
	for _, p := range projects {
		if p != nil {
			streams[p.ID] = projectDefaultStream(p)
		}
	}
	states, err := vt.VoiceDays(ctx, streams, days)
	if err != nil {
		return nil, err
	}
	if s.shipJudge != nil {
		for id, stream := range streams {
			if len(states[id]) == 0 {
				s.shipJudge.first(id, stream)
			}
		}
	}
	return states, nil
}

// lastVoiceState is the state of the last day recorded.
func lastVoiceState(days []store.VoiceDay) []store.VoiceDay {
	if len(days) == 0 {
		return nil
	}
	last := days[len(days)-1].Day
	return days[slices.IndexFunc(days, func(d store.VoiceDay) bool { return d.Day == last }):]
}

func voiceTotal(state []store.VoiceDay) store.VoiceTally {
	var sum store.VoiceTally
	for _, d := range state {
		sum.Add(d.VoiceTally)
	}
	return sum
}

// VoiceTrendPoint is one day of a project's voice trend: what the translations
// it held at the end of that day scored on average.
type VoiceTrendPoint struct {
	Date     string  `json:"date"` // YYYY-MM-DD
	AvgScore float64 `json:"avg_score"`
	// Count is how many translations had a score, and Waiting how many still
	// waited for theirs. The average of a day with some waiting is not the
	// project's: it leaves out whatever the pass had not reached.
	Count   int `json:"count"`
	Waiting int `json:"waiting"`
}

// voiceTrend is the trend the recorded states make, oldest day first. A day no
// translation had a score on has no point.
func voiceTrend(days []store.VoiceDay) []VoiceTrendPoint {
	out := []VoiceTrendPoint{}
	for len(days) > 0 {
		n := slices.IndexFunc(days, func(d store.VoiceDay) bool { return d.Day != days[0].Day })
		if n < 0 {
			n = len(days)
		}
		sum := voiceTotal(days[:n])
		if avg, ok := sum.Average(); ok {
			out = append(out, VoiceTrendPoint{Date: days[0].Day, AvgScore: avg, Count: sum.Texts, Waiting: sum.Waiting})
		}
		days = days[n:]
	}
	return out
}

// voiceDrift compares the last days of a trend with the ones before. A day with
// translations still waiting has no part in it.
func voiceDrift(trend []VoiceTrendPoint, cfg coreprofile.DriftConfig) coreprofile.DriftResult {
	var whole []*coreprofile.ScoreTrend
	for _, p := range trend {
		if p.Waiting == 0 {
			whole = append(whole, &coreprofile.ScoreTrend{Date: p.Date, AvgScore: p.AvgScore, Count: p.Count})
		}
	}
	return coreprofile.AnalyzeDrift(whole, cfg)
}

// projectVoiceTrend is the trend of the stream a request names.
func (s *Server) projectVoiceTrend(c *echo.Context, days int) ([]VoiceTrendPoint, error) {
	vt, ok := store.VoiceTallies(s.ContentStore)
	if !ok {
		return []VoiceTrendPoint{}, nil
	}
	projectID := projectParam(c)
	states, err := vt.VoiceDays(c.Request().Context(), map[string]string{projectID: streamParam(c)}, min(days, maxVoiceTrendDays))
	if err != nil {
		return nil, err
	}
	return voiceTrend(states[projectID]), nil
}

// VoiceSummary is what the voice scores of a stream's present translations add
// up to. It holds numbers alone, no text and no finding.
type VoiceSummary struct {
	Stream string `json:"stream"`
	// Overall is the mean score, and null while no translation has one.
	Overall *int `json:"overall"`
	// Texts counts the translations with a score, and Waiting those that still
	// wait for theirs, which Overall leaves out.
	Texts      int                          `json:"texts"`
	Waiting    int                          `json:"waiting"`
	Dimensions []coreprofile.DimensionScore `json:"dimensions,omitempty"`
	Languages  []VoiceLanguageSummary       `json:"languages"`
}

// VoiceLanguageSummary is the part of a summary one voice has in one language.
type VoiceLanguageSummary struct {
	Locale    string `json:"locale"`
	ProfileID string `json:"profile_id"`
	Overall   *int   `json:"overall"`
	Texts     int    `json:"texts"`
	Waiting   int    `json:"waiting"`
	Issues    int    `json:"issues"`
}

// HandleGetVoiceSummary answers what the translations a stream holds now score
// against the voice where each sits, over all of them and by language. It needs
// what the project's dashboard needs, whose judgement it counts.
func (s *Server) HandleGetVoiceSummary(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.VoiceStore == nil || s.ContentStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "voice not configured")
	}
	ctx := c.Request().Context()
	wsID, _ := c.Get("workspace_id").(string)
	stream := streamParam(c)
	proj, err := s.ContentStore.GetProject(ctx, projectParam(c))
	if err != nil {
		return notFoundOr(c, err, "project")
	}
	// The dashboard's figures name the languages the verdicts are judged for,
	// and reading them has what waits judged.
	stats, err := s.shipDashboardStats(ctx, proj, stream, wsID)
	if err != nil {
		return gateErr(c, err)
	}
	locales := ratedLocales(stats)
	gate, err := s.resolveTermGate(ctx, proj, stream, wsID, localeIDs(locales))
	if err != nil {
		return gateErr(c, err)
	}
	state, err := voiceStanding(ctx, s.ContentStore, shipGateQuery(proj.ID, stream, gate, locales), gate)
	if err != nil {
		return serverErr(c, err)
	}
	sum := voiceTotal(state)
	out := VoiceSummary{
		Stream: runStream(stream), Overall: sum.Overall(), Texts: sum.Texts, Waiting: sum.Waiting,
		Dimensions: sum.Dimensions(), Languages: make([]VoiceLanguageSummary, 0, len(state)),
	}
	for _, d := range state {
		out.Languages = append(out.Languages, VoiceLanguageSummary{
			Locale: d.Locale, ProfileID: d.ProfileID, Overall: d.Overall(),
			Texts: d.Texts, Waiting: d.Waiting, Issues: d.Issues(),
		})
	}
	return c.JSON(http.StatusOK, out)
}

// HandleGetVoiceTrends answers the voice trend of a stream over the last days,
// 30 unless ?days names another number.
func (s *Server) HandleGetVoiceTrends(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.VoiceStore == nil {
		return apiErr(c, http.StatusServiceUnavailable, "voice not configured")
	}
	days := 30
	if d, err := strconv.Atoi(c.QueryParam("days")); err == nil && d > 0 {
		days = d
	}
	trend, err := s.projectVoiceTrend(c, days)
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, trend)
}

// countedAt is when a state was recorded.
func countedAt(state []store.VoiceDay) *time.Time {
	if len(state) == 0 {
		return nil
	}
	return &state[0].CountedAt
}
