package jobs

import (
	"context"
	"errors"
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// readiness is a text as the store holds it: at a status, stamped or not at the
// wording it has now.
func readiness(id, text string, status model.SourceStatus, settled bool) *venue.StoredBlock {
	b := model.NewBlock(id, text)
	b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(status))
	sb := &venue.StoredBlock{Block: b, SourceRevision: "r:now"}
	revision := "r:before"
	if settled {
		revision = sb.SourceRevision
	}
	store.StampSettledRevision(b, revision)
	return sb
}

// A job translates the texts that are ready and leaves out the rest. A text that
// no run has settled at the wording it has now is judged by the rules at its
// place, and the verdict is not written on the block. When the rules cannot be
// read, only the texts a run has settled are translated.
func TestReadyToDraft(t *testing.T) {
	ctx := t.Context()
	cs, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "store.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	proj := &store.Project{ID: "ready", Name: "ready", DefaultSourceLanguage: "en", TargetLanguages: []model.LocaleID{"fr"}}
	require.NoError(t, cs.CreateProject(ctx, proj))

	const fine, forbidden = "Open the export settings", "Open the export wizard"
	failing := readiness("failing", fine, model.SourceStatusWritten, true)
	failing.Block.SetSourceFailing(true)
	unread := readiness("not a text", fine, model.SourceStatusNew, false)
	unread.Block.Translatable = false
	blocks := []*venue.StoredBlock{
		readiness("settled", fine, model.SourceStatusWritten, true),
		readiness("approved", forbidden, model.SourceStatusEstablished, true),
		failing, unread,
		readiness("new", fine, model.SourceStatusNew, false),
		readiness("new, forbidden", forbidden, model.SourceStatusNew, false),
		readiness("reworded", fine, model.SourceStatusWritten, false),
		readiness("reworded, forbidden", forbidden, model.SourceStatusWritten, false),
	}
	ready := func(b PointCheckBinding) (ids []string) {
		kept, err := readyToDraft(ctx, b, proj, "main", blocks)
		require.NoError(t, err)
		for _, sb := range kept {
			ids = append(ids, sb.Block.ID)
		}
		return ids
	}
	assert.Equal(t, []string{"settled", "approved", "not a text", "new", "reworded"}, ready(heldWord(cs)))
	assert.Equal(t, model.SourceStatusNew, sourceStatusOf(blocks[5].Block), "the job's verdict is its own")
	assert.False(t, blocks[5].Block.SourceFailing())

	// The rules at the texts' place cannot be read.
	proj.Properties = map[string]string{coreprofile.PropertyProfileID: "plain"}
	require.NoError(t, cs.UpdateProject(ctx, proj))
	away := heldWord(cs)
	away.Voice = voiceAway{}
	assert.Equal(t, []string{"settled", "approved", "not a text"}, ready(away))
	held, err := SourceHeld(ctx, away, proj, "main", blocks[4])
	require.NoError(t, err)
	assert.True(t, held)

	// The terms cannot be read: the job fails, and is tried again.
	noTerms := PointCheckBinding{Store: cs, Terms: func(context.Context) (terms.Terminology, error) { return nil, errRulesAway }}
	_, err = readyToDraft(ctx, noTerms, proj, "main", blocks)
	require.ErrorIs(t, err, errRulesAway)

	proj.Properties[store.TranslateAfterProperty] = "none"
	kept, err := readyToDraft(ctx, noTerms, proj, "main", blocks)
	require.NoError(t, err)
	assert.Len(t, kept, len(blocks), "a project that waits for nothing reads no rules")
}

var errRulesAway = errors.New("the rules are out of reach")

// voiceAway is a voice store that cannot be read.
type voiceAway struct{ coreprofile.Store }

func (voiceAway) GetProfile(context.Context, string) (*coreprofile.VoiceProfile, error) {
	return nil, errRulesAway
}

// TestProjectDNTTerms parses the comma-separated do-not-translate list from
// project settings.
func TestProjectDNTTerms(t *testing.T) {
	assert.Nil(t, ProjectDNTTerms(&store.Project{}))
	assert.Equal(t, []string{"Kapi", "Bowrain"},
		ProjectDNTTerms(&store.Project{Properties: map[string]string{"dnt_terms": " Kapi , Bowrain , "}}))
}
