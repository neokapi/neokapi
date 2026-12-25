package store

import (
	"context"
	"math"
	"time"

	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// VoiceTally is what the voice scores of a set of translations add up to. It
// holds sums, so the tallies of two languages or two collections make the tally
// of both.
type VoiceTally struct {
	// Texts counts the translations that have a score, and Waiting the ones a
	// voice governs that still wait for theirs.
	Texts, Waiting int
	// Score is the sum of the scores.
	Score int
	// Lost holds what the findings took from each dimension. A dimension
	// nothing was found in is absent.
	Lost map[coreprofile.Dimension]VoiceLoss
}

// VoiceLoss is what findings took from one dimension of a set of translations.
type VoiceLoss struct {
	// Points is the sum of what each translation's dimension score is short of
	// 100, and Penalty the sum of the penalties, which can be more: a score
	// never goes below 0.
	Points  int `json:"points"`
	Penalty int `json:"penalty"`
	Issues  int `json:"issues"`
}

// VoiceTallyOf is the tally of one scored translation.
func VoiceTallyOf(score coreprofile.ComplianceScore) VoiceTally {
	t := VoiceTally{Texts: 1, Score: score.Overall}
	for _, d := range score.Dimensions {
		if d.Penalty == 0 && d.Issues == 0 {
			continue
		}
		if t.Lost == nil {
			t.Lost = map[coreprofile.Dimension]VoiceLoss{}
		}
		t.Lost[d.Dimension] = VoiceLoss{Points: 100 - d.Score, Penalty: d.Penalty, Issues: d.Issues}
	}
	return t
}

// Add tallies o into t.
func (t *VoiceTally) Add(o VoiceTally) {
	t.Texts += o.Texts
	t.Waiting += o.Waiting
	t.Score += o.Score
	for dim, l := range o.Lost {
		if t.Lost == nil {
			t.Lost = map[coreprofile.Dimension]VoiceLoss{}
		}
		sum := t.Lost[dim]
		sum.Points += l.Points
		sum.Penalty += l.Penalty
		sum.Issues += l.Issues
		t.Lost[dim] = sum
	}
}

// Average is the mean score, and false when no translation has one.
func (t VoiceTally) Average() (float64, bool) {
	if t.Texts == 0 {
		return 0, false
	}
	return float64(t.Score) / float64(t.Texts), true
}

// Overall is the mean score as a whole number, or nil when no translation has
// one.
func (t VoiceTally) Overall() *int {
	avg, ok := t.Average()
	if !ok {
		return nil
	}
	n := int(math.Round(avg))
	return &n
}

// Issues is how many findings the scored translations have.
func (t VoiceTally) Issues() int {
	n := 0
	for _, l := range t.Lost {
		n += l.Issues
	}
	return n
}

// Dimensions is the mean of each dimension with the number of its findings, in
// the order every voice breakdown has. It is empty when no translation has a
// score.
func (t VoiceTally) Dimensions() []coreprofile.DimensionScore {
	if t.Texts == 0 {
		return nil
	}
	mean := func(sum int) int { return int(math.Round(float64(sum) / float64(t.Texts))) }
	out := coreprofile.CalculateScore(nil).Dimensions
	for i := range out {
		l := t.Lost[out[i].Dimension]
		out[i].Score, out[i].Penalty, out[i].Issues = mean(100*t.Texts-l.Points), mean(l.Penalty), l.Issues
	}
	return out
}

// VoiceDay is what a stream's translations into one language scored against one
// voice on one day: the state a pass left at its end, or some minutes after an
// edit. A day holds the last state recorded on it.
type VoiceDay struct {
	// Day is the UTC day, as YYYY-MM-DD.
	Day       string
	Locale    string
	ProfileID string
	VoiceTally
	// CountedAt is when the state was recorded.
	CountedAt time.Time
}

// VoiceTallyStore reads what the voice scores kept with the ship verdicts add
// up to, and keeps one state of them per day.
type VoiceTallyStore interface {
	// VoiceTallies adds up the scores of the verdicts that hold, by collection
	// and locale. Waiting counts the pairs with no voice standing yet, whether
	// or not a voice governs them: the store does not know which do.
	VoiceTallies(ctx context.Context, q ShipGateQuery) (map[string]map[string]VoiceTally, error)
	// PutVoiceDay records a stream's state for the present day in place of what
	// the day held. Day and CountedAt are the store's to set.
	PutVoiceDay(ctx context.Context, projectID, stream string, state []VoiceDay) error
	// VoiceDays reads, for each project's named stream, the states of the last
	// days days, and the last one however old it is. A project's states come
	// oldest first.
	VoiceDays(ctx context.Context, streams map[string]string, days int) (map[string][]VoiceDay, error)
}

// VoiceTallies finds a tally store through decorators, as ShipVerdicts does.
func VoiceTallies(cs ContentStore) (VoiceTallyStore, bool) {
	return Capability[VoiceTallyStore](cs)
}
