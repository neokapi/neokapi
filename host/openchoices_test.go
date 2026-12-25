package host

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// namingRemote knows every entry's member, as a server does.
type namingRemote struct {
	workspace.Remote
	name string
}

func (r namingRemote) Authors(_ context.Context, entries []string) (map[string]string, error) {
	out := map[string]string{}
	for _, e := range entries {
		out[e] = r.name
	}
	return out, nil
}

// refusingRemote refuses the first segment it is given, as a server does when
// somebody saved after this machine read the log. saves is that save.
type refusingRemote struct {
	namingRemote
	saves func()
}

func (r *refusingRemote) Put(ctx context.Context, objs ...workspace.Object) error {
	if r.saves != nil && slices.ContainsFunc(objs, func(o workspace.Object) bool { return strings.HasPrefix(o.Name, workspace.RemoteLogDir) }) {
		save := r.saves
		r.saves = nil
		save()
		return &apiclient.ContextObjectError{StatusCode: http.StatusConflict, Code: venue.CodeBothChanged, Message: "both changed"}
	}
	return r.namingRemote.Put(ctx, objs...)
}

// bothChanged is a checkout that holds two terms which it and another machine
// both changed, each side in one entry, and a third term only it changed.
func bothChanged(t *testing.T) (app *App, root string, other *App, otherRoot string) {
	t.Helper()
	otherRoot, root = sharedVenueProject(t)
	dir := t.TempDir()
	RegisterContextRemote(project.ContextBackendVenue, func(context.Context, project.ContextBackend) (workspace.Remote, error) {
		return namingRemote{workspace.NewFileRemote(dir), "Maria Schmidt"}, nil
	})
	ctx := t.Context()
	other, _ = contextOpsApp(t)
	app, _ = contextOpsApp(t)
	put := func(a *App, at string, concepts ...termtypes.Concept) {
		t.Helper()
		w, err := a.Projector(ctx, at)
		require.NoError(t, err)
		batch := w.With(projector.Origin{By: "import"}).Batch()
		for _, c := range concepts {
			require.NoError(t, batch.Terms().AddConcept(ctx, c))
		}
		require.NoError(t, batch.Commit(ctx))
	}
	concept := func(id, definition string) termtypes.Concept {
		return termtypes.Concept{ID: id, Definition: definition, Terms: []termtypes.Term{{Text: id, Locale: "en", Status: model.TermApproved}}}
	}
	put(other, otherRoot, concept("save", "First."), concept("open it", "First."), concept("close", "First."))
	_, err := other.PushProjectContext(ctx, recipeOf(otherRoot))
	require.NoError(t, err)
	_, err = app.PullProjectContext(ctx, recipeOf(root))
	require.NoError(t, err)

	put(app, root, concept("save", "Mine."), concept("open it", "Mine."))
	put(app, root, concept("close", "Mine."))
	put(other, otherRoot, concept("save", "Theirs."), concept("open it", "Theirs."))
	_, err = other.PushProjectContext(ctx, recipeOf(otherRoot))
	require.NoError(t, err)
	return app, root, other, otherRoot
}

func definitions(t *testing.T, a *App, root string) map[string]string {
	t.Helper()
	w, err := a.Projector(t.Context(), root)
	require.NoError(t, err)
	list, err := w.Terms().Concepts(t.Context())
	require.NoError(t, err)
	out := map[string]string{}
	for _, c := range list {
		out[c.ID] = c.Definition
	}
	return out
}

func TestSyncWaitsForAChoice(t *testing.T) {
	app, root, other, otherRoot := bothChanged(t)
	ctx, recipe := t.Context(), recipeOf(root)

	read, err := app.SyncProjectContext(ctx, ContextSyncRequest{Project: recipe, NoPush: true})
	require.NoError(t, err, "a sync that sends nothing is not refused")
	require.Len(t, read.Conflicts, 2)
	var text strings.Builder
	require.NoError(t, read.FormatText(&text))
	assert.Contains(t, text.String(), `You and Maria Schmidt both changed the term "save".`)
	assert.Contains(t, text.String(), "--of 'open it'", "one entry changed both terms, so each command names its own")

	_, err = app.SyncProjectContext(ctx, ContextSyncRequest{Project: recipe})
	var both *connector.BothChangedError
	require.ErrorAs(t, err, &both)
	require.Len(t, both.Conflicts, 2)
	_, err = app.StageVenueContextPush(ctx, root)
	require.ErrorAs(t, err, &both, "a push of the content carries the log too")
	waiting := app.ContextSyncStatus(ctx, root).ToPush
	assert.Equal(t, 2, waiting, "nothing was sent")

	digest, err := app.ContextDigest(ctx, ContextDigestRequest{Project: recipe})
	require.NoError(t, err)
	require.Len(t, digest.BothChanged, 2)
	text.Reset()
	require.NoError(t, digest.FormatText(&text))
	assert.Contains(t, text.String(), "You and test-person both changed", "a review asks no server, and says who the entry names")

	// One entry holds both changes, and each term is a choice of its own.
	var mine, theirs string
	for _, c := range both.Conflicts {
		mine, theirs = c.Entry(connector.SideYours), c.Entry(connector.SideTheirs)
	}
	choose := func(actor optypes.Actor, entry, of string) (ContextReviewResult, error) {
		return app.DecideContextReview(ctx, ContextReviewRequest{Actor: actor, Project: recipe, Choose: workspace.ShortOpID(entry), Of: of})
	}
	_, err = choose(agentIn("s1"), mine, "save")
	require.ErrorIs(t, err, errPersonChooses)
	settled, err := choose(person, mine, "save")
	require.NoError(t, err)
	text.Reset()
	require.NoError(t, settled.FormatText(&text))
	assert.Equal(t, "Kept your version of the term \"save\". The others receive it with the next kapi push.\n", text.String())
	_, err = app.SyncProjectContext(ctx, ContextSyncRequest{Project: recipe})
	require.ErrorAs(t, err, &both, "the other term still waits")
	require.Len(t, both.Conflicts, 1)
	_, err = choose(person, theirs, "")
	require.NoError(t, err)

	want := map[string]string{"save": "Mine.", "open it": "Theirs.", "close": "Mine."}
	assert.Equal(t, want, definitions(t, app, root))
	_, err = app.SyncProjectContext(ctx, ContextSyncRequest{Project: recipe})
	require.NoError(t, err)
	_, err = other.SyncProjectContext(ctx, ContextSyncRequest{Project: recipeOf(otherRoot)})
	require.NoError(t, err)
	assert.Equal(t, want, definitions(t, other, otherRoot), "the change nobody disputed went with that push")
}

// Somebody can save between the read of the log and the push. The server then
// refuses the push, and kapi reads the log once more and shows both versions.
func TestAPushTheServerRefusesIsReadAgain(t *testing.T) {
	otherRoot, root := sharedVenueProject(t)
	dir := t.TempDir()
	remote := &refusingRemote{namingRemote: namingRemote{workspace.NewFileRemote(dir), "Maria Schmidt"}}
	RegisterContextRemote(project.ContextBackendVenue, func(context.Context, project.ContextBackend) (workspace.Remote, error) {
		return remote, nil
	})
	ctx := t.Context()
	other, _ := contextOpsApp(t)
	app, _ := contextOpsApp(t)
	put := func(a *App, at, definition string) {
		t.Helper()
		w, err := a.Projector(ctx, at)
		require.NoError(t, err)
		require.NoError(t, w.With(projector.Origin{By: "import"}).Terms().AddConcept(ctx, termtypes.Concept{
			ID: "save", Definition: definition, Terms: []termtypes.Term{{Text: "save", Locale: "en", Status: model.TermApproved}},
		}))
	}
	put(other, otherRoot, "First.")
	_, err := other.PushProjectContext(ctx, recipeOf(otherRoot))
	require.NoError(t, err)
	_, err = app.PullProjectContext(ctx, recipeOf(root))
	require.NoError(t, err)
	put(app, root, "Mine.")

	for _, tc := range []struct {
		name, theirs string
		send         func() error
	}{
		{"a sync of the context", "Second.", func() error {
			_, err := app.SyncProjectContext(ctx, ContextSyncRequest{Project: recipeOf(root)})
			return err
		}},
		{"a push of the log", "Third.", func() error {
			_, err := app.PushProjectContext(ctx, recipeOf(root))
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remote.saves = func() {
				put(other, otherRoot, tc.theirs)
				_, err := other.PushProjectContext(ctx, recipeOf(otherRoot))
				require.NoError(t, err)
			}
			var both *connector.BothChangedError
			require.ErrorAs(t, tc.send(), &both)
			require.Len(t, both.Conflicts, 1)
			var text strings.Builder
			both.WriteReport(&text)
			assert.Contains(t, text.String(), `You and Maria Schmidt both changed the term "save".`)
			assert.Contains(t, text.String(), tc.theirs)

			// The next subtest starts from a choice that is made.
			_, err := app.DecideContextReview(ctx, ContextReviewRequest{
				Actor: person, Project: recipeOf(root), Choose: workspace.ShortOpID(both.Conflicts[0].Entry(connector.SideYours)),
			})
			require.NoError(t, err)
		})
	}
}
