// Package voicescope bridges the framework's hierarchical voice resolver
// (core/profile) to the bowrain platform's organizational scopes. It reads the
// voice binding that a project, stream, or collection carries in its
// Properties/ConnectorConfig map, plus the workspace-level default, and feeds
// them to coreprofile.ResolveProfileFromContext so a surface resolves the most
// specific profile without the caller knowing a profile ID.
//
// The resolution ladder (most specific wins) is:
//
//	explicit → collection → stream → project → workspace
//
// See core/profile/resolve.go for the ladder itself; this package only populates
// the coreprofile.ResolveContext from the store types.
package voicescope

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// Scope identifies the organizational-hierarchy positions a voice check runs
// within. Empty fields are skipped during resolution, so a caller populates
// only the scopes it actually knows.
type Scope struct {
	// ExplicitProfileID, when set, is the top of the ladder: it short-circuits
	// every store read and always wins.
	ExplicitProfileID string

	// WorkspaceID is the workspace whose default profile forms the ladder's
	// base. When empty, the resolved project's own WorkspaceID is used.
	WorkspaceID string

	ProjectID    string
	Stream       string
	CollectionID string

	// Project and Collection are the rows of ProjectID and CollectionID, when
	// the caller has read them already. They are not read again.
	Project    *store.Project
	Collection *store.Collection

	// Locale and Channel drive the framework resolver's locale/channel overrides
	// on the selected profile. An explicit Channel outranks one bound via
	// properties and takes its place, so only one channel's overrides apply.
	Locale  model.LocaleID
	Channel string

	// Persona selects an author persona override on the resolved profile,
	// applied after channel and bounded by the brand's guardrails. It is
	// normally supplied explicitly at check time (e.g. an MCP scoring call)
	// rather than bound to a scope. It outranks a bound persona the same way.
	Persona string
}

// ScopeStore is the subset of store.ContentStore voicescope needs to read the
// project, stream, and collection carrying a voice binding.
// store.ContentStore satisfies it.
type ScopeStore interface {
	GetProject(ctx context.Context, id string) (*store.Project, error)
	GetStream(ctx context.Context, projectID, name string) (*store.Stream, error)
	GetCollection(ctx context.Context, projectID, collectionID string) (*store.Collection, error)
}

// WorkspaceDefault resolves the workspace-level default voice profile ID.
// It is implemented over the auth store where a workspace lookup is available
// and may be nil where it is not (in which case the workspace rung is skipped).
type WorkspaceDefault interface {
	WorkspaceVoiceProfileID(ctx context.Context, workspaceID string) (string, error)
}

// Rows are the stored rows a voice is bound on, and the workspace's default
// profile. A row left nil binds nothing.
type Rows struct {
	Project    *store.Project
	Stream     *store.Stream
	Collection *store.Collection
	// WorkspaceProfileID is the workspace's default profile, or empty.
	WorkspaceProfileID string
}

// ResolveRows resolves the voice in force at sc from the rows that bind one,
// through the hierarchical ladder. Every surface that judges or writes content
// resolves its voice here, so two of them never hold one block to different
// voices: Resolve reads the rows and calls it, and a caller that reads them
// itself, to read them once for many collections, calls it directly.
//
// An explicit profile ID always wins. An explicit channel or persona ranks
// above one bound on a row, and the overrides are layered once, at sc's locale,
// as every kapi surface layers them. It returns nil with no error when nothing
// is bound at any level.
func ResolveRows(ctx context.Context, bs coreprofile.Store, rows Rows, sc Scope) (*coreprofile.VoiceProfile, error) {
	rc := coreprofile.ResolveContext{
		ExplicitProfileID: sc.ExplicitProfileID,
		RootProfileID:     rows.WorkspaceProfileID,
		Locale:            sc.Locale,
		Channel:           sc.Channel,
		Persona:           sc.Persona,
	}
	workspaceID := sc.WorkspaceID
	if rows.Project != nil {
		rc.ProjectProperties = rows.Project.Properties
		if workspaceID == "" {
			workspaceID = rows.Project.WorkspaceID
		}
	}
	if rows.Stream != nil {
		rc.StreamProperties = rows.Stream.Properties
	}
	if rows.Collection != nil {
		rc.CollectionConfig = rows.Collection.ConnectorConfig
	}
	return coreprofile.ResolveProfileFromContext(ctx, rc, InWorkspace(bs, workspaceID))
}

// Resolve reads the rows the given scopes name and resolves the voice in force
// there (ResolveRows). An explicit profile ID short-circuits the reads.
//
// A scope that does not exist binds nothing, and the next broader one decides: a
// project's main stream need not have a row of its own. A scope that could not
// be read is an error, because the broader binding would answer with a voice
// that is not the one bound here, and the answer would not say so.
//
// A binding whose profile the workspace does not hold is an error too, and
// coreprofile.UnresolvedBindingError tells it apart (NotHeld).
func Resolve(ctx context.Context, cs ScopeStore, wd WorkspaceDefault, bs coreprofile.Store, sc Scope) (*coreprofile.VoiceProfile, error) {
	var rows Rows
	var err error
	if sc.ExplicitProfileID == "" {
		rows, err = readRows(ctx, cs, wd, sc)
	} else if sc.WorkspaceID == "" {
		// The profile ids of a workspace are its own, so an explicit one needs
		// the project's workspace.
		rows.Project, err = sc.project(ctx, cs)
	}
	if err != nil {
		return nil, err
	}
	return ResolveRows(ctx, bs, rows, sc)
}

// WorkspaceScoped is a voice store whose profile ids are unique only within a
// workspace: the platform keys a profile by its name slug, as a checkout does.
type WorkspaceScoped interface {
	ScopedTo(workspaceID string) coreprofile.Store
}

// InWorkspace is bs reading the profiles of one workspace when it keys them
// by workspace (WorkspaceScoped), and bs as it is otherwise. An empty
// workspaceID is a project nobody has claimed yet, which holds no profile: one
// it names is not held, rather than a read that failed.
func InWorkspace(bs coreprofile.Store, workspaceID string) coreprofile.Store {
	scoped, ok := bs.(WorkspaceScoped)
	switch {
	case !ok:
		return bs
	case workspaceID == "":
		return noProfiles{bs}
	}
	return scoped.ScopedTo(workspaceID)
}

// noProfiles is a voice store outside every workspace.
type noProfiles struct{ coreprofile.Store }

func (noProfiles) GetProfile(context.Context, string) (*coreprofile.VoiceProfile, error) {
	return nil, coreprofile.ErrProfileNotFound
}

func (noProfiles) ListProfiles(context.Context, string) ([]*coreprofile.VoiceProfile, error) {
	return nil, nil
}

// readRows reads the rows sc names. The project's own workspace stands in for an
// unspecified Scope.WorkspaceID, the common case in surfaces that only know the
// project.
func readRows(ctx context.Context, cs ScopeStore, wd WorkspaceDefault, sc Scope) (rows Rows, err error) {
	if rows.Project, err = sc.project(ctx, cs); err != nil {
		return Rows{}, err
	}
	if rows.Stream, err = sc.stream(ctx, cs); err != nil {
		return Rows{}, err
	}
	if rows.Collection, err = sc.collection(ctx, cs); err != nil {
		return Rows{}, err
	}
	workspaceID := sc.WorkspaceID
	if workspaceID == "" && rows.Project != nil {
		workspaceID = rows.Project.WorkspaceID
	}
	if wd != nil && workspaceID != "" {
		rows.WorkspaceProfileID, err = wd.WorkspaceVoiceProfileID(ctx, workspaceID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return Rows{}, fmt.Errorf("read the voice bound at the workspace: %w", err)
		}
	}
	return rows, nil
}

// project is the scope's project, nil when the scope names none or it does not
// exist.
func (sc Scope) project(ctx context.Context, cs ScopeStore) (*store.Project, error) {
	if sc.Project != nil || cs == nil || sc.ProjectID == "" {
		return sc.Project, nil
	}
	p, err := cs.GetProject(ctx, sc.ProjectID)
	return existing(p, err, "project")
}

// stream is the scope's stream, nil when the scope names none or it has no row.
func (sc Scope) stream(ctx context.Context, cs ScopeStore) (*store.Stream, error) {
	if cs == nil || sc.ProjectID == "" || sc.Stream == "" {
		return nil, nil
	}
	st, err := cs.GetStream(ctx, sc.ProjectID, sc.Stream)
	return existing(st, err, "stream")
}

// collection is the scope's collection, nil when the scope names none or it does
// not exist.
func (sc Scope) collection(ctx context.Context, cs ScopeStore) (*store.Collection, error) {
	if sc.Collection != nil || cs == nil || sc.ProjectID == "" || sc.CollectionID == "" {
		return sc.Collection, nil
	}
	col, err := cs.GetCollection(ctx, sc.ProjectID, sc.CollectionID)
	return existing(col, err, "collection")
}

// existing is the row a read found, nil for one that does not exist.
func existing[T any](row *T, err error, scope string) (*T, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the voice bound at the %s: %w", scope, err)
	}
	return row, nil
}
