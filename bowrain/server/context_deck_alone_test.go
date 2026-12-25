package server

import (
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// A concept's run reaches back as far as one member decided each change of it,
// and to its first state only where the log shows every change before.
func TestDecidedRuns(t *testing.T) {
	const ada, ben, nobody = "ada", "ben", ""
	at := func(minute int, definition string) termtypes.Concept {
		return termtypes.Concept{
			ID: "c", Definition: definition, Terms: []termtypes.Term{{Text: "boat", Locale: "en", Status: model.TermAdmitted}},
			UpdatedAt: time.Date(2026, 12, 25, 12, minute, 0, 0, time.UTC),
		}
	}
	type log struct {
		*decidedRuns
		says termtypes.Concept
		held bool
	}
	write := func(l *log, by string, minute int, definition string) {
		now := at(minute, definition)
		l.change(by, l.says, l.held, now)
		l.says, l.held = now, true
	}
	for name, tt := range map[string]struct {
		does func(l *log)
		// by is whose run it ends in, created whether that made the concept, and
		// stood the minutes whose states it knows.
		by      string
		created bool
		stood   []int
	}{
		"one who made it": {does: func(l *log) {
			write(l, ada, 1, "a")
			write(l, ada, 2, "b")
		}, by: ada, created: true, stood: []int{1, 2}},
		"nobody decided it": {does: func(l *log) { write(l, nobody, 1, "a") }},
		"after somebody else": {does: func(l *log) {
			write(l, ben, 1, "a")
			write(l, ada, 2, "b")
			write(l, ada, 3, "c")
		}, by: ada, stood: []int{1, 2, 3}},
		"somebody else since": {does: func(l *log) {
			write(l, ada, 1, "a")
			write(l, ben, 2, "b")
		}, by: ben, stood: []int{1, 2}},
		"nobody who counts since": {does: func(l *log) {
			write(l, ada, 1, "a")
			write(l, nobody, 2, "b")
		}},
		"the same written again": {does: func(l *log) {
			write(l, ada, 1, "a")
			write(l, nobody, 2, "a")
		}, by: ada, created: true, stood: []int{1, 2}},
		"put in force elsewhere by nobody who counts": {does: func(l *log) {
			write(l, ada, 1, "a")
			l.spread(nobody, l.says, l.held, "c")
			write(l, ada, 2, "b")
		}, by: ada, stood: []int{2}},
		"put in force elsewhere by the same": {does: func(l *log) {
			write(l, ada, 1, "a")
			l.spread(ada, l.says, l.held, "c")
			write(l, ada, 2, "b")
		}, by: ada, created: true, stood: []int{1, 2}},
		"after a write nobody can read": {does: func(l *log) {
			write(l, ada, 1, "a")
			l.unread()
			write(l, ada, 2, "b")
		}, by: ada, stood: []int{2}},
		"made after a write nobody can read": {does: func(l *log) {
			l.unread()
			write(l, ada, 1, "a")
		}, by: ada, stood: []int{1}},
		"removed and made again": {does: func(l *log) {
			write(l, ben, 1, "a")
			l.remove("c")
			l.held, l.says = false, termtypes.Concept{}
			write(l, ada, 2, "a")
		}, by: ada, created: true, stood: []int{2}},
	} {
		t.Run(name, func(t *testing.T) {
			l := &log{decidedRuns: newDecidedRuns()}
			tt.does(l)
			run := l.of["c"]
			if tt.by == "" {
				assert.Nil(t, run)
				return
			}
			assert.Equal(t, tt.by, run.by)
			assert.Equal(t, tt.created, run.created)
			var stood []int
			for minute := range 4 {
				if run.stoodAt("u" + strconv.FormatInt(at(minute, "").UpdatedAt.UnixNano(), 10)) {
					stood = append(stood, minute)
				}
			}
			assert.Equal(t, tt.stood, stood)
			assert.True(t, run.leaves(l.says))
			assert.False(t, run.leaves(at(5, "something else")))
		})
	}
}

// A keep is the work of whoever made the suggestion only where a person kept it,
// it was a suggestion, and it stands as it was made.
func TestTermsWrites_HandOf(t *testing.T) {
	const ada, ben = "ada", "ben"
	person, agent := optypes.Actor{Kind: optypes.ActorPerson, Name: "somebody"}, optypes.Actor{Kind: optypes.ActorAgent, Name: "claude"}
	word := termtypes.Concept{ID: "c", Terms: []termtypes.Term{{Text: "boat", Locale: "en", Status: model.TermAdmitted}}}
	advisory := word
	advisory.Advisory = true
	write := func(id, by string, actor optypes.Actor, origin projector.Origin, c termtypes.Concept) admission.Entry {
		op, err := projector.TermsWrite("prj", time.Now(), origin, projector.TermsChange{PutConcepts: []termtypes.Concept{c}})
		require.NoError(t, err)
		if actor != (optypes.Actor{}) {
			op, err = projector.Attribute(op, actor)
			require.NoError(t, err)
		}
		op.ID = id
		e := admission.Entry{Op: op, Writer: "checkout", PushedBy: platstore.Pusher{UserID: by}}
		if actor == (optypes.Actor{}) {
			e.Writer = admission.Writer
		}
		return e
	}
	keeps := projector.Origin{By: projector.OriginKeep, Cause: "1"}
	inBowrain := optypes.Actor{}
	for name, tt := range map[string]struct {
		suggested optypes.Actor
		admitted  bool
		keep      admission.Entry
		want      string
	}{
		"as it was made":             {suggested: person, keep: write("2", ben, person, keeps, word), want: ada},
		"as it was made, in Bowrain": {suggested: person, keep: write("2", ben, inBowrain, keeps, word), want: ada},
		"with a change":              {suggested: person, keep: write("2", ben, person, keeps, advisory), want: ben},
		"with a change, by an agent": {suggested: person, keep: write("2", ben, agent, keeps, advisory)},
		"by an agent":                {suggested: person, keep: write("2", ben, agent, keeps, word)},
		"an agent's":                 {suggested: agent, keep: write("2", ben, person, keeps, word)},
		"what was in force already":  {suggested: person, admitted: true, keep: write("2", ben, person, keeps, word), want: ben},
		"what the log does not hold": {suggested: person, keep: write("2", ben, person, projector.Origin{By: projector.OriginKeep, Cause: "9"}, word), want: ben},
		"no keep":                    {suggested: person, keep: write("2", ben, person, projector.Origin{By: "import", Cause: "1"}, word), want: ben},
		"what another log holds":     {suggested: person, keep: write("2", ben, inBowrain, projector.Origin{By: admission.Writer, Cause: "9"}, word)},
		"an edit in Bowrain":         {suggested: person, keep: write("2", ben, inBowrain, projector.Origin{By: admission.Writer}, word), want: ben},
	} {
		t.Run(name, func(t *testing.T) {
			entries := map[string]admission.Entry{"1": write("1", ada, tt.suggested, projector.Origin{By: "import"}, word), "2": tt.keep}
			log := &termsWrites{entries: entries, admitted: map[string]bool{"1": tt.admitted, "2": true}, kept: map[string]*termsWrite{}}
			w, err := log.read(t.Context(), tt.keep)
			require.NoError(t, err)
			assert.Equal(t, tt.want, log.handOf(t.Context(), &handWrites{entries: entries}, w, w.puts[0]))
		})
	}
}

// A rule that the owner kept alone is settled as it stood then. A change that
// reached the server after the keep is a card, also where a checkout recorded it
// earlier.
func TestDeckSource_SettledAlone(t *testing.T) {
	entry := func(id string, accepted int64) admission.Entry {
		return admission.Entry{Op: workspace.Op{ID: id}, AcceptedAt: accepted}
	}
	log := map[string]admission.Entry{"1": entry("1", 1), "2": entry("2", 4), "3": entry("3", 3), "4": entry("4", 5)}
	src := deckSource{
		decidedAlone: map[string]bool{"3": true},
		records: []contextop.Record{
			{ID: "3", Kind: contextop.KindKeep, Target: "rule"}, {ID: "4", Kind: contextop.KindKeep, Target: "other"},
		},
	}
	settled := src.settledAlone(log)
	assert.True(t, settled("rule", "1"), "it was kept as it stood")
	assert.True(t, settled("rule", "3"), "the owner decided what it says")
	assert.False(t, settled("rule", "2"), "the change came after the keep")
	assert.False(t, settled("rule", "4"), "it was changed since")
	assert.False(t, settled("rule", ""))
	assert.False(t, settled("rule", "0"), "the log does not have it in force")
	assert.True(t, settled("rule", "rule"), "a suggestion that the keep put in force")
	delete(log, "3")
	settled = src.settledAlone(log)
	assert.False(t, settled("rule", "1"), "the keep is not in force")
	assert.False(t, settled("rule", "rule"))
	assert.False(t, settled("rule", "3"))
	assert.False(t, settled("other", "1"), "another keep was not the owner's alone")
}
