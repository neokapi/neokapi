package projector_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// machine is one checkout of the project, and the remote it shares with the
// others.
type machine struct {
	*projector.Projector
	ws   *workspace.Workspace
	sync *workspace.Sync
}

func newMachine(t *testing.T, remote workspace.Remote) *machine {
	t.Helper()
	p, ws, _ := open(t)
	return &machine{Projector: p, ws: ws, sync: ws.NewSync(remote, key, p.Syncer(), workspace.SyncOptions{
		LocalKinds: projector.LocalKinds, Judge: projector.JudgePulled, CheckpointEvery: -1,
	})}
}

func (m *machine) push(t *testing.T) {
	t.Helper()
	for _, op := range allOps(t, m.ws) {
		require.NoError(t, projector.CheckWrite(t.Context(), m.ws, op), "a venue takes what a checkout records")
	}
	_, err := m.sync.Push(t.Context())
	require.NoError(t, err)
}

func (m *machine) pull(t *testing.T) {
	t.Helper()
	_, err := m.sync.Pull(t.Context())
	require.NoError(t, err)
}

const (
	berthID = "c-berth"
	houseID = "house"
)

// shared are two checkouts that hold one concept and one voice, each knowing
// that the other does.
func shared(t *testing.T) (mine, theirs *machine) {
	t.Helper()
	remote := workspace.NewFileRemote(t.TempDir())
	mine, theirs = newMachine(t, remote), newMachine(t, remote)
	berth := concept(berthID, "berth", model.TermApproved)
	berth.Domain = "sea"
	require.NoError(t, mine.Terms().AddConcept(t.Context(), berth))
	require.NoError(t, mine.Voice().CreateProfile(t.Context(), &coreprofile.VoiceProfile{ID: houseID, Name: "House", Description: "Calm."}))
	mine.push(t)
	theirs.pull(t)
	return mine, theirs
}

func (m *machine) concept(t *testing.T) *termtypes.Concept {
	t.Helper()
	c, ok, err := m.Terms().GetConcept(t.Context(), berthID)
	require.NoError(t, err)
	if !ok {
		return nil
	}
	return &c
}

func (m *machine) edit(t *testing.T, change func(c *termtypes.Concept)) {
	t.Helper()
	c := *m.concept(t)
	change(&c)
	require.NoError(t, m.Terms().AddConcept(t.Context(), c))
}

func (m *machine) voice(t *testing.T) *coreprofile.VoiceProfile {
	t.Helper()
	held, err := m.Voice().ListProfiles(t.Context(), "")
	require.NoError(t, err)
	for _, p := range held {
		if p.ID == houseID {
			return p
		}
	}
	return nil
}

func (m *machine) editVoice(t *testing.T, change func(p *coreprofile.VoiceProfile)) {
	t.Helper()
	p := m.voice(t)
	change(p)
	require.NoError(t, m.Voice().UpdateProfile(t.Context(), p))
}

func (m *machine) open(t *testing.T) []projector.OpenChoice {
	t.Helper()
	known, err := m.ws.RemoteOps(t.Context(), key)
	require.NoError(t, err)
	got, err := projector.OpenChoices(t.Context(), m.ws, key, projector.Unsent(known))
	require.NoError(t, err)
	return got
}

// asked is a choice as a person reads it: who removed the record, and for each
// field what it was, their version and the writer's own.
type asked struct {
	Log, Name string
	Removed   projector.Side
	Fields    []string
}

func askedOf(choices []projector.OpenChoice) []asked {
	var out []asked
	for _, c := range choices {
		a := asked{Log: c.Log, Name: c.Name, Removed: c.Removed}
		for _, f := range c.Fields {
			a.Fields = append(a.Fields, f.Change.Field+": "+shown(f.Change.Was)+" / "+shown(f.Change.Now)+" / "+shown(f.Theirs))
		}
		out = append(out, a)
	}
	return out
}

func shown(v json.RawMessage) string {
	if len(v) == 0 {
		return "-"
	}
	var term venue.TermInfo
	if json.Unmarshal(v, &term) == nil && term.Text != "" {
		return term.Text + " " + term.Status
	}
	return string(v)
}

// Two people change one record, neither having seen what the other wrote, and
// one of them pulls.
func TestOpenChoices(t *testing.T) {
	domain := func(v string) func(*termtypes.Concept) { return func(c *termtypes.Concept) { c.Domain = v } }
	status := func(s model.TermStatus) func(*termtypes.Concept) {
		return func(c *termtypes.Concept) {
			c.Terms = []termtypes.Term{{Text: "berth", Locale: "en", Status: s}}
		}
	}
	remove := func(t *testing.T, m *machine) {
		t.Helper()
		require.NoError(t, m.Terms().DeleteConcept(t.Context(), berthID))
	}
	edits := func(changes ...func(*termtypes.Concept)) func(*testing.T, *machine) {
		return func(t *testing.T, m *machine) {
			t.Helper()
			for _, change := range changes {
				m.edit(t, change)
			}
		}
	}
	tests := []struct {
		name         string
		mine, theirs func(t *testing.T, m *machine)
		// after is what the writer does once the log holds both versions.
		after func(t *testing.T, m *machine)
		want  []asked
	}{
		{name: "nobody else wrote", mine: edits(domain("port"))},
		{name: "another field", mine: edits(domain("port")), theirs: edits(func(c *termtypes.Concept) { c.Definition = "A place." })},
		{
			name: "one field", mine: edits(domain("port")), theirs: edits(domain("ship")),
			want: []asked{{Log: projector.KindTerms, Name: "berth", Fields: []string{`domain: "sea" / "port" / "ship"`}}},
		},
		{name: "one field, the same version", mine: edits(domain("port")), theirs: edits(domain("port"))},
		{
			name: "several writes of one field", mine: edits(domain("port"), domain("quay")), theirs: edits(domain("ship"), domain("boat")),
			want: []asked{{Log: projector.KindTerms, Name: "berth", Fields: []string{`domain: "sea" / "quay" / "boat"`}}},
		},
		{
			name: "one term of the list", mine: edits(status(model.TermPreferred)), theirs: edits(status(model.TermForbidden)),
			want: []asked{{Log: projector.KindTerms, Name: "berth", Fields: []string{"terms: berth approved / berth preferred / berth forbidden"}}},
		},
		{
			name: "written again once both versions are here", mine: edits(domain("port")), theirs: edits(domain("ship")),
			after: edits(domain("quay")),
		},
		{
			name: "their version written once both are here", mine: edits(domain("port")), theirs: edits(domain("ship")),
			after: edits(domain("quay"), domain("ship")),
		},
		{
			name: "another field written once both versions are here", mine: edits(domain("port")), theirs: edits(domain("ship")),
			after: edits(func(c *termtypes.Concept) { c.Definition = "A place." }),
			want:  []asked{{Log: projector.KindTerms, Name: "berth", Fields: []string{`domain: "sea" / "port" / "ship"`}}},
		},
		{
			name: "the writer removed it", mine: remove, theirs: edits(domain("ship")),
			want: []asked{{Log: projector.KindTerms, Name: "berth", Removed: projector.SideYours, Fields: []string{`domain: "sea" / - / "ship"`}}},
		},
		{
			name: "the others removed it", mine: edits(domain("port")), theirs: remove,
			want: []asked{{Log: projector.KindTerms, Name: "berth", Removed: projector.SideTheirs, Fields: []string{`domain: "sea" / "port" / -`}}},
		},
		{name: "both removed it", mine: remove, theirs: remove},
		{
			name: "removed once both versions are here", mine: edits(domain("port")), theirs: edits(domain("ship")), after: remove,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Whose write is the later one changes what stands, and never
			// what is asked.
			for _, first := range []string{"mine", "theirs"} {
				mine, theirs := shared(t)
				if first == "mine" {
					tt.mine(t, mine)
				}
				if tt.theirs != nil {
					tt.theirs(t, theirs)
					theirs.push(t)
				}
				if first == "theirs" {
					tt.mine(t, mine)
				}
				mine.pull(t)
				if tt.after != nil {
					tt.after(t, mine)
				}
				assert.Equal(t, tt.want, askedOf(mine.open(t)), "%s wrote first", first)
			}
		})
	}
}

// The first term of a concept can be a deprecated one. The question names the
// concept by the term in use.
func TestOpenChoices_NamesTheTermInUse(t *testing.T) {
	mine, theirs := shared(t)
	define := func(m *machine, definition string) {
		t.Helper()
		require.NoError(t, m.Terms().AddConcept(t.Context(), termtypes.Concept{ID: "c-in", Definition: definition, Terms: []termtypes.Term{
			{Text: "log in", Locale: "en", Status: model.TermDeprecated},
			{Text: "sign in", Locale: "en", Status: model.TermApproved},
		}}))
	}
	define(mine, "First.")
	mine.push(t)
	theirs.pull(t)
	define(mine, "Mine.")
	mine.push(t)
	define(theirs, "Theirs.")
	theirs.pull(t)
	open := theirs.open(t)
	require.Len(t, open, 1)
	assert.Equal(t, "sign in", open[0].Name)
}

func TestOpenChoices_Voice(t *testing.T) {
	mine, theirs := shared(t)
	mine.editVoice(t, func(p *coreprofile.VoiceProfile) { p.Description, p.MinScore = "Brisk.", 70 })
	theirs.editVoice(t, func(p *coreprofile.VoiceProfile) { p.Description, p.Tone.Formality = "Warm.", "formal" })
	theirs.push(t)
	mine.pull(t)

	open := mine.open(t)
	assert.Equal(t, []asked{{Log: projector.KindVoice, Name: "House", Fields: []string{`description: "Calm." / "Brisk." / "Warm."`}}}, askedOf(open))
	require.Len(t, open, 1)
	assert.Len(t, open[0].Entries(projector.SideYours), 1)
	assert.Len(t, open[0].Entries(projector.SideTheirs), 1)
	held, later := mine.voice(t), "Warm."
	if open[0].Fields[0].Entry > open[0].Fields[0].TheirEntry {
		later = "Brisk."
	}
	assert.Equal(t, []any{later, 70, "formal"}, []any{held.Description, held.MinScore, held.Tone.Formality},
		"the later version stands until somebody chooses, and the other fields of both")
}

// An answer reaches the others with the next push, and nobody is asked again.
func TestChoose(t *testing.T) {
	domainOf := func(c *termtypes.Concept) string {
		if c == nil {
			return "removed"
		}
		return c.Domain
	}
	removes := func(t *testing.T, m *machine) {
		t.Helper()
		require.NoError(t, m.Terms().DeleteConcept(t.Context(), berthID))
	}
	sets := func(v string) func(*testing.T, *machine) {
		return func(t *testing.T, m *machine) {
			t.Helper()
			m.edit(t, func(c *termtypes.Concept) { c.Domain = v })
		}
	}
	tests := []struct {
		name         string
		mine, theirs func(*testing.T, *machine)
		side         projector.Side
		want         string
	}{
		{"yours", sets("port"), sets("ship"), projector.SideYours, "port"},
		{"theirs", sets("port"), sets("ship"), projector.SideTheirs, "ship"},
		{"your removal", removes, sets("ship"), projector.SideYours, "removed"},
		{"their version over your removal", removes, sets("ship"), projector.SideTheirs, "ship"},
		{"your version over their removal", sets("port"), removes, projector.SideYours, "port"},
		{"their removal", sets("port"), removes, projector.SideTheirs, "removed"},
	}
	for _, tt := range tests {
		for _, first := range []string{"mine", "theirs"} {
			t.Run(tt.name+", "+first+" first", func(t *testing.T) {
				mine, theirs := shared(t)
				if first == "mine" {
					tt.mine(t, mine)
				}
				tt.theirs(t, theirs)
				theirs.push(t)
				if first == "theirs" {
					tt.mine(t, mine)
				}
				mine.pull(t)
				open := mine.open(t)
				require.Len(t, open, 1)
				require.NoError(t, mine.Choose(t.Context(), open[0], tt.side))

				assert.Equal(t, tt.want, domainOf(mine.concept(t)))
				assert.Empty(t, mine.open(t))
				mine.push(t)
				theirs.pull(t)
				assert.Equal(t, tt.want, domainOf(theirs.concept(t)))
				assert.Empty(t, theirs.open(t), "the others are not asked")
				require.ErrorIs(t, mine.Choose(t.Context(), projector.OpenChoice{}, tt.side), projector.ErrNoChoice)
			})
		}
	}
}

// Both choose before either pushes. The same choice settles it. Two different
// ones are the same question again, for whoever pushes second.
func TestChoose_BothBeforeEitherPushes(t *testing.T) {
	setup := func(t *testing.T) (*machine, *machine) {
		t.Helper()
		remote := workspace.NewFileRemote(t.TempDir())
		ana, ben, cleo := newMachine(t, remote), newMachine(t, remote), newMachine(t, remote)
		berth := concept(berthID, "berth", model.TermApproved)
		berth.Domain = "sea"
		require.NoError(t, cleo.Terms().AddConcept(t.Context(), berth))
		cleo.push(t)
		ana.pull(t)
		ben.pull(t)
		// Ana and Ben each changed what Cleo changed.
		ana.edit(t, func(c *termtypes.Concept) { c.Domain = "port" })
		ben.edit(t, func(c *termtypes.Concept) { c.Domain = "port" })
		cleo.edit(t, func(c *termtypes.Concept) { c.Domain = "ship" })
		cleo.push(t)
		ana.pull(t)
		ben.pull(t)
		return ana, ben
	}
	for _, tt := range []struct {
		name     string
		ana, ben projector.Side
		want     []asked
	}{
		{"yours and yours", projector.SideYours, projector.SideYours, nil},
		{"theirs and theirs", projector.SideTheirs, projector.SideTheirs, nil},
		{"yours, then theirs", projector.SideYours, projector.SideTheirs, []asked{{
			Log: projector.KindTerms, Name: "berth", Fields: []string{`domain: "ship" / "ship" / "port"`},
		}}},
		{"theirs, then yours", projector.SideTheirs, projector.SideYours, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ana, ben := setup(t)
			require.NoError(t, ana.Choose(t.Context(), ana.open(t)[0], tt.ana))
			require.NoError(t, ben.Choose(t.Context(), ben.open(t)[0], tt.ben))
			ana.push(t)
			ben.pull(t)
			assert.Equal(t, tt.want, askedOf(ben.open(t)))
			for _, open := range ben.open(t) {
				require.NoError(t, ben.Choose(t.Context(), open, projector.SideYours))
			}
			ben.push(t)
			ana.pull(t)
			assert.Empty(t, ana.open(t))
			assert.Empty(t, ben.open(t))
			assert.Equal(t, ana.concept(t), ben.concept(t))
		})
	}
}

// The entries of several people, received in any order, make one record in the
// stores, and the fold a venue keeps its read model from makes the same one.
func TestEntriesInEveryOrder(t *testing.T) {
	mine, theirs := shared(t)
	third := newMachine(t, workspace.NewFileRemote(t.TempDir()))
	base := allOps(t, mine.ws)
	record := func(m *machine, ops []workspace.Op) {
		for _, op := range ops {
			_, err := m.ws.Record(t.Context(), op)
			require.NoError(t, err)
		}
	}
	record(third, base)
	require.NoError(t, third.CatchUp(t.Context()))
	since := func(kind string) (out []workspace.Op) {
		for _, m := range []*machine{mine, theirs, third} {
			for _, op := range allOps(t, m.ws)[len(base):] {
				if op.Kind == kind {
					out = append(out, op)
				}
			}
		}
		return out
	}
	everyOrder := func(entries []workspace.Op, check func(m *machine)) {
		for _, order := range permutations(entries) {
			reader := newMachine(t, workspace.NewFileRemote(t.TempDir()))
			record(reader, base)
			record(reader, order)
			_, err := reader.Rebuild(t.Context())
			require.NoError(t, err)
			check(reader)
		}
	}

	mine.edit(t, func(c *termtypes.Concept) {
		c.Domain = "port"
		c.Terms = append(c.Terms, termtypes.Term{Text: "Liegeplatz", Locale: "de", Status: model.TermApproved})
	})
	theirs.edit(t, func(c *termtypes.Concept) {
		c.Domain, c.Definition = "ship", "A place for a ship."
		c.Terms = append(c.Terms, termtypes.Term{Text: "poste", Locale: "fr", Status: model.TermApproved})
	})
	third.edit(t, func(c *termtypes.Concept) { c.Terms[0].Status = model.TermPreferred })
	entries := since(projector.KindTerms)
	require.Len(t, entries, 3)
	domain := laterOf(entries[0], entries[1], "port", "ship")
	added := laterOf(entries[0], entries[1], []string{"poste approved", "Liegeplatz approved"}, []string{"Liegeplatz approved", "poste approved"})
	everyOrder(entries, func(reader *machine) {
		c := reader.concept(t)
		require.Equal(t, []any{domain, "A place for a ship."}, []any{c.Domain, c.Definition})
		require.Equal(t, append([]string{"berth preferred"}, added...), termsOf(*c), "the terms stand in the order they were added")
		fold, err := projector.FoldTerms(t.Context(), reader.ws, key, time.Time{}, nil)
		require.NoError(t, err)
		require.Len(t, fold.Concepts, 1)
		require.True(t, terms.SameConcept(*c, fold.Concepts[0]))
	})

	mine.editVoice(t, func(p *coreprofile.VoiceProfile) { p.Description, p.MinScore = "Brisk.", 70 })
	theirs.editVoice(t, func(p *coreprofile.VoiceProfile) { p.Description, p.Tone.Formality = "Warm.", "formal" })
	third.editVoice(t, func(p *coreprofile.VoiceProfile) { p.Name = "Our house" })
	entries = since(projector.KindVoice)
	require.Len(t, entries, 3)
	description := laterOf(entries[0], entries[1], "Brisk.", "Warm.")
	everyOrder(entries, func(reader *machine) {
		p := reader.voice(t)
		require.Equal(t, []any{"Our house", description, 70, "formal"}, []any{p.Name, p.Description, p.MinScore, p.Tone.Formality})
		fold, err := projector.FoldVoice(t.Context(), reader.ws, key, time.Time{})
		require.NoError(t, err)
		changes, err := venue.VoiceChanges(*p, *fold.Profiles[houseID])
		require.NoError(t, err)
		require.Empty(t, changes)
		require.Equal(t, 4, fold.Profiles[houseID].Version, "each entry is a revision")
	})
}

// laterOf is what the later of two entries wrote.
func laterOf[T any](a, b workspace.Op, byA, byB T) T {
	if a.ID > b.ID {
		return byA
	}
	return byB
}

func termsOf(c termtypes.Concept) (out []string) {
	for _, term := range c.Terms {
		out = append(out, term.Text+" "+string(term.Status))
	}
	return out
}

func allOps(t *testing.T, ws *workspace.Workspace) []workspace.Op {
	t.Helper()
	var out []workspace.Op
	for _, kind := range []string{projector.KindTerms, projector.KindVoice} {
		ops, err := ws.Select(t.Context(), workspace.OpQuery{Project: key, KindPrefix: kind})
		require.NoError(t, err)
		out = append(out, ops...)
	}
	workspace.SortOps(out)
	return out
}

func permutations[T any](in []T) [][]T {
	if len(in) < 2 {
		return [][]T{in}
	}
	var out [][]T
	for i := range in {
		rest := append(append([]T(nil), in[:i]...), in[i+1:]...)
		for _, p := range permutations(rest) {
			out = append(out, append([]T{in[i]}, p...))
		}
	}
	return out
}

// A copy of what the venue holds changes in the store what the venue changed,
// and leaves what the checkout wrote and did not send.
func TestTheirs_Take(t *testing.T) {
	mine, _ := shared(t)
	mine.edit(t, func(c *termtypes.Concept) { c.Domain = "port" })
	known, err := mine.ws.RemoteOps(t.Context(), key)
	require.NoError(t, err)
	read := func() *projector.Theirs {
		theirs, err := projector.TheirTerms(t.Context(), mine.ws, key, projector.Unsent(known))
		require.NoError(t, err)
		return theirs
	}
	venues := *read().Concept(berthID)
	assert.Equal(t, "sea", venues.Domain)
	_, changed, err := read().Take(mine.concept(t), venues)
	require.NoError(t, err)
	assert.False(t, changed, "the venue holds what the log says")

	venues.Definition, venues.UpdatedAt = "A place.", time.Now()
	taken, changed, err := read().Take(mine.concept(t), venues)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, []string{"port", "A place."}, []string{taken.Domain, taken.Definition})
	pull := mine.With(projector.Origin{By: projector.OriginPull})
	require.NoError(t, pull.Terms().AddConcept(t.Context(), taken))
	assert.Equal(t, []string{"sea", "A place."}, []string{read().Concept(berthID).Domain, read().Concept(berthID).Definition},
		"the copy says nothing of what the checkout wrote")
	assert.Empty(t, mine.open(t))

	venues.Domain = "ship"
	taken, _, err = read().Take(mine.concept(t), venues)
	require.NoError(t, err)
	require.NoError(t, pull.Terms().AddConcept(t.Context(), taken))
	assert.Equal(t, []asked{{Log: projector.KindTerms, Name: "berth", Fields: []string{`domain: "sea" / "port" / "ship"`}}}, askedOf(mine.open(t)))
	assert.Equal(t, "ship", mine.concept(t).Domain, "the later version stands")

	var none *projector.Theirs
	taken, changed, err = none.Take(mine.concept(t), venues)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, venues, taken, "a project without a log takes the venue's record")
}

func TestTheirs_Relations(t *testing.T) {
	mine, theirs := shared(t)
	ctx := t.Context()
	same := func(a, b termtypes.ConceptRelation) bool {
		return a.SourceID == b.SourceID && a.TargetID == b.TargetID && a.RelationType == b.RelationType
	}
	rel := termtypes.ConceptRelation{ID: "r-1", SourceID: berthID, TargetID: "c-quay", RelationType: graph.LabelRelated}
	require.NoError(t, theirs.Terms().AddConcept(ctx, concept("c-quay", "quay", model.TermApproved)))
	require.NoError(t, theirs.Terms().AddRelation(ctx, rel))
	theirs.push(t)
	before, err := mine.ws.Head(ctx)
	require.NoError(t, err)
	mine.pull(t)
	read := func() *projector.Theirs {
		known, err := mine.ws.RemoteOps(ctx, key)
		require.NoError(t, err)
		out, err := projector.TheirTerms(ctx, mine.ws, key, projector.Unsent(known))
		require.NoError(t, err)
		return out
	}
	assert.False(t, read().KeepsRelation(rel, same), "nothing changed here")
	pulled, err := mine.ws.PulledOps(ctx, key)
	require.NoError(t, err)
	arrived := read().Arrived(before, pulled)
	assert.Contains(t, arrived.Relations, rel.ID)
	assert.Contains(t, arrived.Concepts, "c-quay")
	assert.NotContains(t, arrived.Concepts, berthID)

	require.NoError(t, mine.Terms().DeleteRelation(ctx, rel.ID))
	assert.True(t, read().KeepsRelation(rel, same), "removed here")
	other := rel
	other.TargetID = "c-pier"
	assert.False(t, read().KeepsRelation(other, same), "changed on the venue meanwhile")
	mine.push(t)
	assert.False(t, read().KeepsRelation(rel, same), "a remote holds the removal")
}
