package server

import (
	"context"
	"log/slog"
	"sort"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
)

// Coverage: which parts of a workspace's content have an editor of their own,
// and which have none.
//
// One derivation has three uses. It lists the people a workspace still needs,
// it shows the content that nobody in particular looks after, and it counts what
// a plan is priced on. Deriving it twice would let the three disagree, so it
// uses the points the profile list already computes and has no query of its own.

// It reports and never blocks. A part without an editor is a gap in who does
// what and no defect of the content, and a build must not fail because the
// people side has not caught up. There is deliberately no gate here to turn on.

// ContextProfileEditor is one editor of a point.
type ContextProfileEditor struct {
	UserID string `json:"user_id"`
	Name   string `json:"name,omitempty"`
	Email  string `json:"email,omitempty"`
	// Scope is the part of the content their membership is limited to, empty
	// for an editor of everything.
	Scope string `json:"scope,omitempty"`
	// ProjectID is the project of the membership that makes them an editor,
	// since a person can be an editor of the same point in several projects.
	ProjectID string `json:"project_id"`
}

// ContextProfileEditors are the editors of one point.
type ContextProfileEditors struct {
	// Covered is true when the point has at least one editor of its own.
	// Editors of everything do not make a point covered: the report shows which
	// content has nobody who knows it, and an owner who can approve everything
	// steps in where there is nobody else.
	Covered bool `json:"covered"`
	// Own are the editors whose limited reach includes this point.
	Own []ContextProfileEditor `json:"own"`
	// Everywhere are the editors of all of the content. They are listed so that
	// a point without editors of its own shows who decides there.
	Everywhere []ContextProfileEditor `json:"everywhere,omitempty"`
}

// editorIndex accumulates the editors of a workspace's projects.
type editorIndex struct {
	// limited are the editors of a part of the content, with that part.
	limited []limitedEditor
	// everywhere are the editors of all of the content.
	everywhere []ContextProfileEditor
	roles      map[[2]string]platauth.Permission // workspace and role -> permissions
	users      map[string]*platauth.User
}

type limitedEditor struct {
	who   ContextProfileEditor
	reach platauth.CoordinateReach
}

// buildEditorIndex reads the memberships of every project in the workspace and
// sorts the editors into those of a part and those of everything.
//
// Store failures are skipped and never fatal, matching the rest of this
// surface: a project whose members cannot be read leaves the rest of the board
// standing. The consequence is that a read failure makes a point look *less*
// covered than it is, which is the safe direction for a report: it overstates
// the gap.
func (s *Server) buildEditorIndex(ctx context.Context, wsID string, projects []*store.Project) *editorIndex {
	idx := &editorIndex{
		roles: map[[2]string]platauth.Permission{},
		users: map[string]*platauth.User{},
	}
	if s.AuthStore == nil {
		return idx
	}

	seen := map[[3]string]bool{} // user, project and scope
	for _, p := range projects {
		if p == nil || p.WorkspaceID != wsID || p.Archived {
			continue
		}
		members, err := s.AuthStore.ListProjectMembers(ctx, p.ID)
		if err != nil {
			slog.InfoContext(ctx, "editors of a point: cannot list project members; the point will read as less covered",
				"project", p.ID, "error", err)
			continue
		}
		for _, m := range members {
			if m == nil || m.UserID == "" {
				continue
			}
			perms, ok := idx.permissionsFor(ctx, s, m.WorkspaceID, m.RoleID)
			if !ok || !platauth.IsEditor(perms) {
				continue
			}
			reach := platauth.CoordinateReach{}.Add(m.Coordinates)
			who := ContextProfileEditor{
				UserID:    m.UserID,
				Scope:     m.Coordinates.String(),
				ProjectID: p.ID,
			}
			key := [3]string{m.UserID, p.ID, who.Scope}
			if seen[key] {
				continue
			}
			seen[key] = true
			idx.fill(ctx, s, &who)

			if platauth.IsLimitedEditor(perms, reach) {
				idx.limited = append(idx.limited, limitedEditor{who: who, reach: reach})
				continue
			}
			idx.everywhere = append(idx.everywhere, who)
		}
	}
	return idx
}

// permissionsFor resolves a role template's permissions, memoized per workspace
// and role so a workspace with many members reads each template once.
func (i *editorIndex) permissionsFor(ctx context.Context, s *Server, wsID, roleID string) (platauth.Permission, bool) {
	key := [2]string{wsID, roleID}
	if perms, ok := i.roles[key]; ok {
		return perms, true
	}
	rt, err := s.AuthStore.GetRoleTemplate(ctx, wsID, roleID)
	if err != nil || rt == nil {
		return 0, false
	}
	i.roles[key] = rt.Permissions
	return rt.Permissions, true
}

// fill attaches the display identity, memoized per user. A lookup failure
// leaves the id, which still names the person unambiguously.
func (i *editorIndex) fill(ctx context.Context, s *Server, who *ContextProfileEditor) {
	u, ok := i.users[who.UserID]
	if !ok {
		u, _ = s.AuthStore.GetUser(ctx, who.UserID)
		i.users[who.UserID] = u
	}
	if u != nil {
		who.Name, who.Email = u.Name, u.Email
	}
}

// at returns the editors of one point.
func (i *editorIndex) at(point map[string]string) *ContextProfileEditors {
	out := &ContextProfileEditors{Own: []ContextProfileEditor{}}
	for _, e := range i.limited {
		if e.reach.Reaches(point) {
			out.Own = append(out.Own, e.who)
		}
	}
	out.Everywhere = append(out.Everywhere, i.everywhere...)
	out.Covered = len(out.Own) > 0

	sortEditors(out.Own)
	sortEditors(out.Everywhere)
	return out
}

func sortEditors(list []ContextProfileEditor) {
	sort.Slice(list, func(a, b int) bool {
		if list[a].UserID != list[b].UserID {
			return list[a].UserID < list[b].UserID
		}
		return list[a].ProjectID < list[b].ProjectID
	})
}

// attachEditors fills in each profile's editors. An unbound voice, a voice the
// hub has that no collection binds, has no point, so it gets no editors, where
// an empty list would read as an uncovered place.
func (s *Server) attachEditors(ctx context.Context, wsID string, projects []*store.Project, profiles []ContextProfile) {
	if s.AuthStore == nil {
		return
	}
	idx := s.buildEditorIndex(ctx, wsID, projects)
	for i := range profiles {
		if profiles[i].Slug != defaultProfileSlug && !profiles[i].Declared {
			continue
		}
		profiles[i].Editors = idx.at(profiles[i].Coordinates)
	}
}
