package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/event"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	"github.com/neokapi/neokapi/bowrain/testutil/notified"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/bowrain/testutil/sqlitetest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// These tests pin the source-review summons: a source change that needs a
// decision reaches everyone entitled to make it and nobody else, rather than
// the first project member whose role carries PermEditSource.

const (
	srcWSID    = "ws-source"
	srcWSSlug  = "acme"
	srcProject = "proj-source"
)

// srcAuthStore is a scripted auth store: a workspace roster with roles, an
// optional explicit project membership per user, and per-workspace role
// overrides, plus the deny rules: the inputs project permission resolution
// reads.
type srcAuthStore struct {
	auth.AuthStore
	workspace      *platauth.Workspace
	members        []*platauth.Membership
	projectMembers []*platauth.ProjectMembership
	// projectPerms holds the effective permissions of an EXPLICIT project
	// membership. A user absent from this map has none, which the real store
	// reports as sql.ErrNoRows and the resolver answers with the workspace role.
	projectPerms map[string]platauth.Permission
	overrides    map[platauth.Role]platauth.Permission
	users        map[string]*platauth.User
	byEmail      map[string]*platauth.User
	// denies holds the permissions a deny rule takes from a user on the
	// project; deniesErr makes every deny-rule read fail.
	denies    map[string]platauth.Permission
	deniesErr error
}

var errNoProjectMembership = fmt.Errorf("no project membership: %w", sql.ErrNoRows)

func (a *srcAuthStore) ListMembers(context.Context, string) ([]*platauth.Membership, error) {
	return a.members, nil
}

func (a *srcAuthStore) ListProjectMembers(context.Context, string) ([]*platauth.ProjectMembership, error) {
	return a.projectMembers, nil
}

func (a *srcAuthStore) ResolveProjectPermissions(_ context.Context, _, userID string) (*platauth.ResolvedPermission, error) {
	perms, ok := a.projectPerms[userID]
	if !ok {
		return nil, errNoProjectMembership
	}
	return &platauth.ResolvedPermission{Permissions: perms}, nil
}

func (a *srcAuthStore) GetWorkspaceRoleOverride(_ context.Context, _ string, role platauth.Role) (platauth.Permission, bool, error) {
	p, ok := a.overrides[role]
	return p, ok, nil
}

func (a *srcAuthStore) GetWorkspace(context.Context, string) (*platauth.Workspace, error) {
	return a.workspace, nil
}

func (a *srcAuthStore) GetUser(_ context.Context, id string) (*platauth.User, error) {
	if u, ok := a.users[id]; ok {
		return u, nil
	}
	return nil, errors.New("no such user")
}

func (a *srcAuthStore) GetUserByEmail(_ context.Context, email string) (*platauth.User, error) {
	if u, ok := a.byEmail[email]; ok {
		return u, nil
	}
	return nil, errors.New("no such user")
}

func (a *srcAuthStore) Close() error { return nil }

// newSrcAuthStore builds the roster the fan-out tests reason about:
//
//   - owner, admin: workspace roles that carry PermEditSource by default
//   - translator: a member role that does not
//   - editor: a member whose PROJECT membership grants it anyway
//   - stripped: an owner whose PROJECT membership takes it away
//   - guest: a project member absent from the workspace roster
func newSrcAuthStore() *srcAuthStore {
	member := func(id string, role platauth.Role) *platauth.Membership {
		return &platauth.Membership{UserID: id, WorkspaceID: srcWSID, Role: role}
	}
	users := map[string]*platauth.User{}
	byEmail := map[string]*platauth.User{}
	for _, id := range []string{"owner", "admin", "translator", "editor", "stripped", "guest", "reviewer"} {
		u := &platauth.User{ID: id, Email: id + "@acme.test", Name: id}
		users[id] = u
		byEmail[u.Email] = u
	}
	return &srcAuthStore{
		workspace: &platauth.Workspace{ID: srcWSID, Slug: srcWSSlug, Name: "Acme"},
		members: []*platauth.Membership{
			member("owner", platauth.RoleOwner),
			member("admin", platauth.RoleAdmin),
			member("translator", platauth.RoleMember),
			member("editor", platauth.RoleMember),
			member("stripped", platauth.RoleOwner),
			member("reviewer", platauth.RoleMember),
		},
		projectMembers: []*platauth.ProjectMembership{
			{ProjectID: srcProject, UserID: "editor", WorkspaceID: srcWSID, RoleID: "source-editor"},
			{ProjectID: srcProject, UserID: "stripped", WorkspaceID: srcWSID, RoleID: "translator"},
			{ProjectID: srcProject, UserID: "guest", WorkspaceID: srcWSID, RoleID: "source-editor"},
		},
		projectPerms: map[string]platauth.Permission{
			"editor":   platauth.PermViewContent | platauth.PermEditSource,
			"stripped": platauth.PermViewContent | platauth.PermTranslate,
			"guest":    platauth.PermViewContent | platauth.PermEditSource,
		},
		users:   users,
		byEmail: byEmail,
	}
}

// srcSummonsHarness wires a Server with the content and tasks on SQLite, the
// notifications on PostgreSQL and the scripted auth store, and reads who was told
// from the store. It runs the whole summons path with no network.
type srcSummonsHarness struct {
	srv    *Server
	cs     *sqlitestore.SQLiteStore
	authSt *srcAuthStore
	told   *bstore.NotificationStore
	notes  *notified.Reader
}

func newSrcSummonsHarness(t *testing.T) *srcSummonsHarness {
	t.Helper()
	cs, err := sqlitestore.NewSQLiteStore(sqlitetest.Path(t, "source-summons.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })

	bus := event.NewChannelEventBus()
	t.Cleanup(bus.Close)
	db := pgtest.NewTestDB(t)
	told := bstore.NewNotificationStore(db.DB)
	dispatcher := event.NewNotificationDispatcher(bus, told, nil, nil)
	t.Cleanup(dispatcher.Close)

	as := newSrcAuthStore()
	srv := &Server{
		ContentStore:           cs,
		TaskStore:              bstore.NewTaskStore(cs.DB()),
		AuthStore:              as,
		NotificationDispatcher: dispatcher,
	}
	return &srcSummonsHarness{srv: srv, cs: cs, authSt: as, told: told, notes: notified.In(t, db.DB)}
}

func (h *srcSummonsHarness) project() *platstore.Project {
	return &platstore.Project{ID: srcProject, WorkspaceID: srcWSID, Name: "Source"}
}

// The reach: every member whose EFFECTIVE project permissions carry
// PermEditSource, and nobody else. Explicit project membership decides where it
// exists, in both directions, and the workspace role stands in where it does
// not, as ProjectAccessMiddleware answers the same question.
func TestSourceOwners_ReachesEveryEligibleMemberAndNoOther(t *testing.T) {
	h := newSrcSummonsHarness(t)

	owners := h.srv.sourceOwners(t.Context(), h.project())

	assert.ElementsMatch(t, []string{"owner", "admin", "editor", "guest"}, owners,
		"the fan-out must reach every member entitled to edit the source")
	assert.NotContains(t, owners, "translator", "a member role carries no source-editing right")
	assert.NotContains(t, owners, "stripped", "an explicit project membership overrides the workspace role, downward too")

	// Order is stable and assignment-worthy: the workspace roster leads, so the
	// task's single assignee does not shuffle between runs.
	require.NotEmpty(t, owners)
	assert.Equal(t, "owner", owners[0])
}

// A per-workspace role override is part of the rights, so it must be part of
// the reach: a workspace that grants its members source editing summons them.
func TestSourceOwners_HonoursWorkspaceRoleOverride(t *testing.T) {
	h := newSrcSummonsHarness(t)
	h.authSt.overrides = map[platauth.Role]platauth.Permission{
		platauth.RoleMember: platauth.PermViewContent | platauth.PermEditSource,
	}

	owners := h.srv.sourceOwners(t.Context(), h.project())

	assert.Contains(t, owners, "translator", "the override grants the right, so it must grant the summons")
	assert.NotContains(t, owners, "stripped", "an explicit project membership still wins over the role default")
}

// A deny rule is part of the rights, so it bounds the reach: a member denied
// source editing, or denied the content itself, is not told about the source.
func TestSourceOwners_HonoursDenyRules(t *testing.T) {
	h := newSrcSummonsHarness(t)
	h.authSt.denies = map[string]platauth.Permission{
		"admin": platauth.PermEditSource,
		"guest": platauth.PermViewContent,
	}

	owners := h.srv.sourceOwners(t.Context(), h.project())

	assert.ElementsMatch(t, []string{"owner", "editor"}, owners)
}

// When the deny rules cannot be read, nobody is told: the rule that could not
// be read might be the one that keeps a member out.
func TestSourceOwners_ReachesNobodyWhenDenyRulesAreUnreadable(t *testing.T) {
	h := newSrcSummonsHarness(t)
	h.authSt.deniesErr = errors.New("deny rules unavailable")

	assert.Empty(t, h.srv.sourceOwners(t.Context(), h.project()))
}

// The summons itself: one task with a name on it, and a notification for every
// eligible owner rather than for whoever happened to be listed first.
func TestCreateSourceProposalTask_NotifiesEveryEligibleOwner(t *testing.T) {
	h := newSrcSummonsHarness(t)
	ctx := t.Context()
	p := &bstore.ProposedSourceChange{
		ID: "prop-1", WorkspaceID: srcWSID, ProjectID: srcProject, Stream: "main",
		ItemName: "a.json", BlockID: "b1", Kind: bstore.SourceProposalTextFix,
		FinderUser: "reviewer",
	}

	h.srv.createSourceProposalTask(ctx, h.project(), p)

	res, err := h.srv.TaskStore.List(ctx, bstore.TaskQuery{
		WorkspaceID: srcWSID, ProjectID: srcProject, Type: string(bstore.TaskSourceReview),
	})
	require.NoError(t, err)
	require.Len(t, res.Tasks, 1, "one task, not one per owner")
	assert.Equal(t, "owner", res.Tasks[0].AssigneeID, "the task carries a name so it is somebody's")
	assert.Equal(t, "prop-1", res.Tasks[0].Data["proposal_id"])

	assert.ElementsMatch(t, []string{"owner", "admin", "editor", "guest"}, h.notes.Recipients(),
		"every eligible owner hears about it, and no ineligible member does")
}

// The demoted approval's reviewer is told. Approving the proposal clears the
// block's targets for every locale, so the work being undone is theirs, and the
// decision ledger is where their name is recorded.
func TestCreateSourceProposalTask_TellsTheDemotedApprovalsReviewer(t *testing.T) {
	h := newSrcSummonsHarness(t)
	ctx := t.Context()

	require.NoError(t, h.cs.CreateProject(ctx, &platstore.Project{
		ID: srcProject, Name: "Source", DefaultSourceLanguage: model.LocaleEnglish,
		TargetLanguages: []model.LocaleID{model.LocaleFrench},
	}))
	require.NoError(t, h.cs.StoreItem(ctx, srcProject, "main", &platstore.Item{
		ProjectID: srcProject, Name: "a.json", Format: "json",
	}))
	blk := &model.Block{ID: "b1", Translatable: true}
	blk.SetSourceText("Hello")
	require.NoError(t, h.cs.StoreBlocksForItem(ctx, srcProject, "main", "a.json", []*model.Block{blk}))

	// The store owns both ids a block carries: the row id it is addressed by
	// and the durable unit identity the ledger keys decisions on. Read them
	// back rather than assuming the reader id survived the write.
	sb := storedBlock(t, h.cs, srcProject)
	require.NotEmpty(t, sb.SourceID)

	// An approval by "reviewer", recorded the way the editor records one: the
	// decider named by email when the auth store could resolve it.
	_, err := h.cs.UpsertUnitDecisions(ctx, srcProject, "main", []venue.UnitDecision{
		{
			ItemName: "a.json", Unit: sb.SourceID, Variant: "fr",
			ReviewState: "approved", DecidedBy: "reviewer@acme.test",
			DecidedAt: time.Now().UTC().Format(time.RFC3339),
		},
		// A machine decision is nobody to notify.
		{
			ItemName: "a.json", Unit: sb.SourceID, Variant: "de",
			ReviewState: "approved", DecidedBy: "ai/claude",
			DecidedAt: time.Now().UTC().Format(time.RFC3339),
		},
	})
	require.NoError(t, err)

	h.srv.createSourceProposalTask(ctx, h.project(), &bstore.ProposedSourceChange{
		ID: "prop-2", WorkspaceID: srcWSID, ProjectID: srcProject, Stream: "main",
		ItemName: "a.json", BlockID: sb.Block.ID, Kind: bstore.SourceProposalTextFix,
		FoundInLocale: "fr", FinderUser: "translator",
	})

	assert.ElementsMatch(t, []string{"owner", "admin", "editor", "guest", "reviewer"}, h.notes.Recipients(),
		"the reviewer whose approval is at stake hears about it too")
	assert.Contains(t, h.notes.Title("reviewer"), "affects your approval",
		"they are told their decision is at stake, not asked to make a new one")
	assert.Equal(t, "Source change proposed", h.notes.Title("owner"),
		"the owners still get the owner's wording")
	opens := map[string]string{}
	for _, n := range h.notes.All() {
		opens[n.UserID] = n.LinkURL
	}
	assert.Equal(t, "/acme/review?project="+srcProject+"&kind=source&item=source%3Aprop-2", opens["owner"], "the owner decides the proposal")
	assert.Equal(t, "/acme/p/"+srcProject+"/s/main/at/a.json?block="+sb.Block.ID, opens["reviewer"], "the reviewer reads the text")
}

// The link in the approver's notification names the document and the text, so it
// goes to the approvers who can still open the project: not to one who left the
// workspace, nor to one the project is closed to.
func TestCreateSourceProposalTask_TellsApproversWhoCanStillOpenTheProject(t *testing.T) {
	h := newSrcSummonsHarness(t)
	ctx := t.Context()
	h.authSt.users["leaver"] = &platauth.User{ID: "leaver", Email: "leaver@acme.test"}
	h.authSt.byEmail["leaver@acme.test"] = h.authSt.users["leaver"]
	h.authSt.denies = map[string]platauth.Permission{"translator": platauth.PermViewContent}

	require.NoError(t, h.cs.CreateProject(ctx, &platstore.Project{ID: srcProject, Name: "Source", DefaultSourceLanguage: model.LocaleEnglish}))
	require.NoError(t, h.cs.StoreItem(ctx, srcProject, "main", &platstore.Item{ProjectID: srcProject, Name: "a.json", Format: "json"}))
	blk := &model.Block{ID: "b1", Translatable: true}
	blk.SetSourceText("Hello")
	require.NoError(t, h.cs.StoreBlocksForItem(ctx, srcProject, "main", "a.json", []*model.Block{blk}))
	sb := storedBlock(t, h.cs, srcProject)
	var approvals []venue.UnitDecision
	for locale, approver := range map[string]string{"fr": "reviewer", "de": "leaver", "nb": "translator"} {
		approvals = append(approvals, venue.UnitDecision{ItemName: "a.json", Unit: sb.SourceID, Variant: locale,
			ReviewState: "approved", DecidedBy: approver + "@acme.test", DecidedAt: time.Now().UTC().Format(time.RFC3339)})
	}
	_, err := h.cs.UpsertUnitDecisions(ctx, srcProject, "main", approvals)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"reviewer", "leaver", "translator"}, h.srv.priorApprovers(ctx, srcProject, "main", sb.Block.ID))

	h.srv.createSourceProposalTask(ctx, h.project(), &bstore.ProposedSourceChange{
		ID: "prop-3", WorkspaceID: srcWSID, ProjectID: srcProject, Stream: "main",
		ItemName: "a.json", BlockID: sb.Block.ID, Kind: bstore.SourceProposalTextFix, FinderUser: "editor",
	})
	assert.ElementsMatch(t, []string{"owner", "admin", "editor", "guest", "reviewer"}, h.notes.Recipients())
}

// priorApprovers reads the ledger, so a block nobody has approved names nobody.
// That is the common case, and it must not invent a recipient.
func TestPriorApprovers_EmptyWithoutAnApproval(t *testing.T) {
	h := newSrcSummonsHarness(t)
	ctx := t.Context()
	require.NoError(t, h.cs.CreateProject(ctx, &platstore.Project{
		ID: srcProject, Name: "Source", DefaultSourceLanguage: model.LocaleEnglish,
	}))
	require.NoError(t, h.cs.StoreItem(ctx, srcProject, "main", &platstore.Item{
		ProjectID: srcProject, Name: "a.json", Format: "json",
	}))
	blk := &model.Block{ID: "b1", Translatable: true}
	blk.SetSourceText("Hello")
	require.NoError(t, h.cs.StoreBlocksForItem(ctx, srcProject, "main", "a.json", []*model.Block{blk}))

	sb := storedBlock(t, h.cs, srcProject)
	assert.Empty(t, h.srv.priorApprovers(ctx, srcProject, "main", sb.Block.ID))
}

// storedBlock reads back the project's single stored block, so a test can
// address it by the id the store assigned rather than the id the reader used.
func storedBlock(t *testing.T, cs *sqlitestore.SQLiteStore, projectID string) *venue.StoredBlock {
	t.Helper()
	blocks, err := cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: projectID, Stream: "main"})
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	return blocks[0]
}
