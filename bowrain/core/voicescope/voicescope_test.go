package voicescope

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/governing"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeScopeStore serves fixed project/stream/collection records.
type fakeScopeStore struct {
	project    *store.Project
	stream     *store.Stream
	collection *store.Collection
}

func (f *fakeScopeStore) GetProject(_ context.Context, _ string) (*store.Project, error) {
	if f.project == nil {
		return nil, sql.ErrNoRows
	}
	return f.project, nil
}

func (f *fakeScopeStore) GetStream(_ context.Context, _, _ string) (*store.Stream, error) {
	if f.stream == nil {
		return nil, sql.ErrNoRows
	}
	return f.stream, nil
}

func (f *fakeScopeStore) GetCollection(_ context.Context, _, _ string) (*store.Collection, error) {
	if f.collection == nil {
		return nil, sql.ErrNoRows
	}
	return f.collection, nil
}

// fakeWorkspaceDefault returns a fixed workspace default profile ID.
type fakeWorkspaceDefault struct{ id string }

func (f fakeWorkspaceDefault) WorkspaceVoiceProfileID(_ context.Context, _ string) (string, error) {
	return f.id, nil
}

// fakeVoiceStore resolves profiles by ID from a fixed set.
type fakeVoiceStore struct {
	profile.Store // embed so we only implement GetProfile
	profiles      map[string]*profile.VoiceProfile
}

func (f *fakeVoiceStore) GetProfile(_ context.Context, id string) (*profile.VoiceProfile, error) {
	p, ok := f.profiles[id]
	if !ok {
		return nil, fmt.Errorf("%w: %q", governing.ErrVoiceProfileNotFound, id)
	}
	return p, nil
}

func newVoiceStore() *fakeVoiceStore {
	return &fakeVoiceStore{profiles: map[string]*profile.VoiceProfile{
		"explicit":  {ID: "explicit", Name: "Explicit"},
		"project":   {ID: "project", Name: "Project"},
		"stream":    {ID: "stream", Name: "Stream"},
		"workspace": {ID: "workspace", Name: "Workspace"},
	}}
}

func TestResolve_ExplicitWins(t *testing.T) {
	cs := &fakeScopeStore{
		project: &store.Project{Properties: map[string]string{profile.PropertyProfileID: "project"}},
	}
	got, err := Resolve(t.Context(), cs, fakeWorkspaceDefault{id: "workspace"}, newVoiceStore(), Scope{
		ExplicitProfileID: "explicit",
		WorkspaceID:       "ws1",
		ProjectID:         "p1",
	})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "explicit", got.ID, "explicit profile is the top of the ladder")
}

func TestResolve_ProjectBeatsWorkspaceDefault(t *testing.T) {
	cs := &fakeScopeStore{
		project: &store.Project{
			WorkspaceID: "ws1",
			Properties:  map[string]string{profile.PropertyProfileID: "project"},
		},
	}
	got, err := Resolve(t.Context(), cs, fakeWorkspaceDefault{id: "workspace"}, newVoiceStore(), Scope{
		ProjectID: "p1",
	})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "project", got.ID, "a project binding wins over the workspace default")
}

func TestResolve_StreamBeatsProject(t *testing.T) {
	cs := &fakeScopeStore{
		project: &store.Project{Properties: map[string]string{profile.PropertyProfileID: "project"}},
		stream:  &store.Stream{Properties: map[string]string{profile.PropertyProfileID: "stream"}},
	}
	got, err := Resolve(t.Context(), cs, nil, newVoiceStore(), Scope{
		ProjectID: "p1",
		Stream:    "v2",
	})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "stream", got.ID, "a stream binding wins over the project binding")
}

func TestResolve_UnsetFallsThroughToWorkspaceDefault(t *testing.T) {
	cs := &fakeScopeStore{
		project: &store.Project{WorkspaceID: "ws1"}, // no brand binding
	}
	got, err := Resolve(t.Context(), cs, fakeWorkspaceDefault{id: "workspace"}, newVoiceStore(), Scope{
		ProjectID: "p1",
	})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "workspace", got.ID, "with no scope binding, the workspace default is the base")
}

func TestResolve_WorkspaceDefaultFromProjectWorkspaceID(t *testing.T) {
	// Scope carries no WorkspaceID; it must be derived from the project so the
	// workspace default still applies (the MCP path, which only knows a project).
	cs := &fakeScopeStore{
		project: &store.Project{WorkspaceID: "ws-derived"},
	}
	var seen string
	wd := workspaceDefaultFunc(func(_ context.Context, id string) (string, error) {
		seen = id
		return "workspace", nil
	})
	got, err := Resolve(t.Context(), cs, wd, newVoiceStore(), Scope{ProjectID: "p1"})
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, "workspace", got.ID)
	assert.Equal(t, "ws-derived", seen, "workspace default is looked up by the project's WorkspaceID")
}

func TestResolve_NothingBound(t *testing.T) {
	cs := &fakeScopeStore{project: &store.Project{}}
	got, err := Resolve(t.Context(), cs, fakeWorkspaceDefault{id: ""}, newVoiceStore(), Scope{
		ProjectID: "p1",
	})
	require.NoError(t, err)
	assert.Nil(t, got, "no profile bound anywhere resolves to nil, the current no-profile behavior")
}

// workspaceDefaultFunc adapts a func to the WorkspaceDefault interface.
type workspaceDefaultFunc func(ctx context.Context, workspaceID string) (string, error)

func (f workspaceDefaultFunc) WorkspaceVoiceProfileID(ctx context.Context, workspaceID string) (string, error) {
	return f(ctx, workspaceID)
}

// unreadScope answers with an error for one scope and as its store for the rest.
type unreadScope struct {
	ScopeStore
	scope string
}

var errUnread = errors.New("connection refused")

func (u unreadScope) GetProject(ctx context.Context, id string) (*store.Project, error) {
	if u.scope == "project" {
		return nil, errUnread
	}
	return u.ScopeStore.GetProject(ctx, id)
}

func (u unreadScope) GetStream(ctx context.Context, projectID, name string) (*store.Stream, error) {
	if u.scope == "stream" {
		return nil, errUnread
	}
	return u.ScopeStore.GetStream(ctx, projectID, name)
}

func (u unreadScope) GetCollection(ctx context.Context, projectID, id string) (*store.Collection, error) {
	if u.scope == "collection" {
		return nil, errUnread
	}
	return u.ScopeStore.GetCollection(ctx, projectID, id)
}

// A scope that cannot be read has no answer: the broader binding is not the one
// that applies there. A scope that does not exist binds nothing.
func TestResolve_AScopeThatCannotBeReadIsAnError(t *testing.T) {
	bound := map[string]string{profile.PropertyProfileID: "project"}
	scopes := &fakeScopeStore{
		project:    &store.Project{WorkspaceID: "ws1", Properties: bound},
		stream:     &store.Stream{},
		collection: &store.Collection{},
	}
	sc := Scope{ProjectID: "p1", Stream: "main", CollectionID: "c1"}
	unreadWorkspace := workspaceDefaultFunc(func(context.Context, string) (string, error) { return "", errUnread })

	for name, tc := range map[string]struct {
		stores ScopeStore
		wd     WorkspaceDefault
		scope  Scope
	}{
		"the project":    {stores: unreadScope{scopes, "project"}, scope: sc},
		"the stream":     {stores: unreadScope{scopes, "stream"}, scope: sc},
		"the collection": {stores: unreadScope{scopes, "collection"}, scope: sc},
		"the workspace":  {stores: scopes, wd: unreadWorkspace, scope: sc},
		"the project whose workspace holds an explicit profile": {
			stores: unreadScope{scopes, "project"}, scope: Scope{ProjectID: "p1", ExplicitProfileID: "explicit"}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Resolve(t.Context(), tc.stores, tc.wd, newVoiceStore(), tc.scope)
			require.ErrorIs(t, err, errUnread)
			assert.Nil(t, got)
			assert.Empty(t, LeftOut(err, ""), "nothing says that the profile is gone")
		})
	}

	got, err := Resolve(t.Context(), &fakeScopeStore{project: scopes.project}, nil, newVoiceStore(), sc)
	require.NoError(t, err, "a stream and a collection that do not exist bind nothing")
	assert.Equal(t, "project", got.ID)

	sc.Project, sc.Collection = scopes.project, &store.Collection{ConnectorConfig: map[string]string{profile.PropertyProfileID: "stream"}}
	got, err = Resolve(t.Context(), unreadScope{unreadScope{scopes, "collection"}, "project"}, nil, newVoiceStore(), sc)
	require.NoError(t, err, "what the caller has read is not read again")
	assert.Equal(t, "stream", got.ID)
}

// A binding to a profile that is gone says which binding it is, with what makes
// it usable again. A profile that cannot be read does not count as gone.
func TestLeftOut(t *testing.T) {
	deleted := map[string]string{profile.PropertyProfileID: "deleted"}
	for name, tc := range map[string]struct {
		stores      *fakeScopeStore
		wd          WorkspaceDefault
		why, remedy string
	}{
		"the workspace": {
			stores: &fakeScopeStore{project: &store.Project{WorkspaceID: "ws1"}}, wd: fakeWorkspaceDefault{id: "deleted"},
			why:    `the voice profile "deleted" bound at the workspace is not held in this workspace`,
			remedy: "bind a voice profile the workspace holds at the workspace",
		},
		"the project": {
			stores: &fakeScopeStore{project: &store.Project{Properties: deleted}},
			why:    `the voice profile "deleted" bound at the project is not held in this workspace`,
			remedy: "bind a voice profile the workspace holds at the project",
		},
		"the stream": {
			stores: &fakeScopeStore{project: &store.Project{}, stream: &store.Stream{Properties: deleted}},
			why:    `the voice profile "deleted" bound at the stream is not held in this workspace`,
			remedy: "bind a voice profile the workspace holds at the stream",
		},
		"the collection": {
			stores: &fakeScopeStore{project: &store.Project{}, collection: &store.Collection{ConnectorConfig: deleted}},
			why:    `the voice profile "deleted" bound at the collection "docs" is not held in this workspace`,
			remedy: "the next push from the project's kapi.yaml binds the collection again",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Resolve(t.Context(), tc.stores, tc.wd, newVoiceStore(), Scope{ProjectID: "p1", Stream: "main", CollectionID: "c1"})
			assert.Equal(t, tc.why, LeftOut(err, "docs"))
			assert.Equal(t, tc.remedy, Remedy(err, "docs"))
		})
	}

	bound := &fakeScopeStore{project: &store.Project{Properties: deleted}}
	_, err := Resolve(t.Context(), bound, nil, unreadProfiles{}, Scope{ProjectID: "p1"})
	require.ErrorIs(t, err, errUnread)
	assert.Empty(t, LeftOut(err, ""))
	assert.Empty(t, LeftOut(nil, ""))
	assert.NotEmpty(t, LeftOut(fmt.Errorf("resolve: %w", profile.ErrInvalidConstraint), ""), "a voice with an invalid rule is held and cannot be used")
}

// workspaceVoices is a voice store that keys its profiles by workspace, and
// answers nothing outside one, as the platform's does.
type workspaceVoices struct{ unreadProfiles }

func (workspaceVoices) ScopedTo(string) profile.Store { return newVoiceStore() }

// A project nobody has claimed is in no workspace, so a profile it names is not
// held.
func TestInWorkspace_OutsideEveryWorkspaceThereIsNoProfile(t *testing.T) {
	project := &store.Project{Properties: map[string]string{profile.PropertyProfileID: "project"}}
	_, err := Resolve(t.Context(), &fakeScopeStore{project: project}, nil, workspaceVoices{}, Scope{ProjectID: "p1"})
	assert.NotEmpty(t, LeftOut(err, ""), "%v", err)
	_, err = governing.LookupProfile(t.Context(), InWorkspace(workspaceVoices{}, ""), "Project")
	require.ErrorIs(t, err, governing.ErrVoiceProfileNotFound)

	project.WorkspaceID = "ws1"
	got, err := Resolve(t.Context(), &fakeScopeStore{project: project}, nil, workspaceVoices{}, Scope{ProjectID: "p1"})
	require.NoError(t, err)
	assert.Equal(t, "project", got.ID)
}

// unreadProfiles is a voice store that does not answer.
type unreadProfiles struct{ profile.Store }

func (unreadProfiles) GetProfile(context.Context, string) (*profile.VoiceProfile, error) {
	return nil, errUnread
}
