package server

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
	"github.com/neokapi/neokapi/bowrain/termproposal"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// termDecision is what a reader may do about a term the server puts to a
// person: a candidate, or a target term proposed for a concept.
type termDecision int

const (
	// termNothing: the reader sees it and decides nothing.
	termNothing termDecision = iota
	// termSuggests: the reader manages terms in this project, and the concept
	// applies further than they do: in a project where they manage none, or
	// outside the region their rights reach. They may suggest a wording.
	termSuggests
	// termDecides: the reader keeps it or turns it down.
	termDecides
)

// termDecider answers what one reader may do about the concepts of one
// workspace. A decision holds in every project its concept applies in,
// whichever project's deck it is made from and whether it keeps or turns
// down. The deck, the queue, the review inbox, the plan and the decision
// itself all ask here, so none offers what another refuses.
type termDecider struct {
	// at is the reader's principal on a project of the workspace, holding
	// nothing where they have no standing. An error is a read that failed.
	at func(projectID string) (principal.Principal, error)
	// projects lists the projects a terms write is recorded in.
	projects func(ctx context.Context) ([]string, error)

	seen   map[string]principal.Principal
	listed []string
	read   bool

	// settled are the server's proposals the reader meets as a member's
	// suggestion instead (Server.withoutSuggested), by the operation of the
	// write, once a deck asked. The logs of the workspace are read for them
	// once, however many of its decks one request deals.
	settled map[termproposal.Pair]string
}

// may is what the reader may do about concept cp from the deck of projectID,
// whose source language is source. A nil decider belongs to no reader.
func (d *termDecider) may(ctx context.Context, projectID string, source model.LocaleID, cp termtypes.Concept) (termDecision, error) {
	if d == nil {
		return termNothing, nil
	}
	p, err := d.principal(projectID)
	if err != nil {
		return termNothing, err
	}
	if p.Kind != principal.Person || !p.Project.Has(platauth.PermManageTerms) {
		return termNothing, nil
	}
	landing := contextop.Landing{
		Projects: []string{projectID},
		// A candidate kept here is limited to this project, which takes it
		// back from the whole workspace.
		Workspace: termscope.Workspace(cp) && termcandidate.IsCandidate(cp, source),
	}
	if limits := termscope.Projects(cp); len(limits) != 1 {
		projects, err := d.landsIn(ctx)
		if err != nil {
			return termNothing, err
		}
		for _, id := range projects {
			if id != projectID && termscope.AppliesIn(cp, id) {
				landing.Projects = append(landing.Projects, id)
			}
		}
	}
	holds, err := d.holds(p, projectID, landing, []map[string]string{cp.Coordinates()})
	if err != nil {
		return termNothing, err
	}
	if holds {
		return termDecides, nil
	}
	return termSuggests, nil
}

// decides reports whether the reader decides a concept in every project it
// applies in, asked from no project in particular, and which projects those
// are.
func (d *termDecider) decides(ctx context.Context, cp termtypes.Concept) (bool, []string, error) {
	listed, err := d.landsIn(ctx)
	if err != nil {
		return false, nil, err
	}
	projects := slices.DeleteFunc(slices.Clone(listed), func(id string) bool { return !termscope.AppliesIn(cp, id) })
	if len(projects) == 0 {
		return true, nil, nil // it applies in no project that has terms of its own
	}
	p, err := d.principal(projects[0])
	if err != nil || p.Kind != principal.Person {
		return false, projects, err
	}
	may, err := d.holds(p, projects[0], contextop.Landing{Projects: projects}, []map[string]string{cp.Coordinates()})
	return may, projects, err
}

// termAnswers is what the reader may do about a suggested write of terms.
type termAnswers struct {
	// here reports the right to manage the terms in the project whose log the
	// suggestion was read from, and drops in every project whose log holds it.
	// keeps takes it in every project a keep lands in too
	// (admission.Reading.Lands).
	here, drops, keeps bool
}

// answers reports what the reader may do about a write of terms that stands as
// a suggestion in the log of projectID, at every point the write touches.
func (d *termDecider) answers(projectID string, sg suggestedTerm) (may termAnswers, err error) {
	if d == nil {
		return may, nil
	}
	p, err := d.principal(projectID)
	if err != nil || p.Kind != principal.Person {
		return may, err
	}
	for _, ask := range []struct {
		projects []string
		may      *bool
	}{{[]string{projectID}, &may.here}, {sg.holders(), &may.drops}, {sg.lands, &may.keeps}} {
		if *ask.may, err = d.holds(p, projectID, contextop.Landing{Projects: ask.projects}, sg.points); err != nil || !*ask.may {
			return may, err
		}
	}
	return may, nil
}

// holds reports whether p, the reader in projectID, manages terms wherever a
// write lands. A write that names no point counts as one on the whole project.
func (d *termDecider) holds(p principal.Principal, projectID string, landing contextop.Landing, points []map[string]string) (bool, error) {
	if len(points) == 0 {
		points = []map[string]string{nil}
	}
	if len(landing.Projects) > 1 {
		var err error
		if p, err = p.InProjects(landing.Projects, d.principal); err != nil {
			return false, err
		}
	}
	at := admission.Principal(p, projectID).Authority
	return at.Holds(contextop.NeedTerms, landing) && at.Reaches(points, landing), nil
}

// settledAgain has the settled proposals read again, for a request that deals
// a deck once more after somebody's write.
func (d *termDecider) settledAgain() {
	if d != nil {
		d.settled = nil
	}
}

func (d *termDecider) principal(projectID string) (principal.Principal, error) {
	p, ok := d.seen[projectID]
	if !ok {
		var err error
		if p, err = d.at(projectID); err != nil {
			return principal.Principal{}, fmt.Errorf("read what the reader may do in project %s: %w", projectID, err)
		}
		if d.seen == nil {
			d.seen = map[string]principal.Principal{}
		}
		d.seen[projectID] = p
	}
	return p, nil
}

// everywhere is the reader's principal in a project, with what they hold in
// each project a terms write lands in.
func (d *termDecider) everywhere(ctx context.Context, projectID string) (principal.Principal, error) {
	p, err := d.principal(projectID)
	if err != nil {
		return p, err
	}
	projects, err := d.landsIn(ctx)
	if err != nil {
		return p, err
	}
	return p.InProjects(projects, d.principal)
}

// reviews reports whether the reader reviews what others write in the
// workspace, as a member of it.
func (d *termDecider) reviews() (bool, error) {
	p, err := d.principal("")
	return err == nil && p.Kind == principal.Person && p.At("").Has(reviewPermission), err
}

// readAll reads what the reader holds in the workspace, in each project a terms
// write lands in and in each that released names, so that a later question
// reads no permission.
func (d *termDecider) readAll(ctx context.Context, released releasedLogs) error {
	projects, err := d.landsIn(ctx)
	if err != nil {
		return err
	}
	for _, id := range slices.Concat([]string{""}, projects, slices.Collect(maps.Keys(released))) {
		if _, err := d.principal(id); err != nil {
			return err
		}
	}
	return nil
}

func (d *termDecider) landsIn(ctx context.Context) ([]string, error) {
	if !d.read {
		listed, err := d.projects(ctx)
		if err != nil {
			return nil, err
		}
		d.listed, d.read = listed, true
	}
	return d.listed, nil
}

// deciderAt is a decider that reads principals through at, for a question about
// somebody other than the request's caller.
func (s *Server) deciderAt(wsID string, at func(projectID string) (principal.Principal, error)) *termDecider {
	return &termDecider{at: at, projects: func(ctx context.Context) ([]string, error) { return s.termsLandIn(ctx, wsID) }}
}

// memberDecider is the decider of a member, for a question about what somebody
// other than the request's caller may do. A member who is gone holds nothing.
func (s *Server) memberDecider(ctx context.Context, wsID, userID string) *termDecider {
	var held func(projectID string) (principal.Principal, error)
	return s.deciderAt(wsID, func(projectID string) (principal.Principal, error) {
		if held == nil {
			var err error
			if held, err = s.inboxPrincipals(ctx, userID, &platauth.Workspace{ID: wsID}, inboxToken{}); err != nil {
				return principal.Principal{}, err
			}
		}
		return held(projectID)
	})
}

// termDeciderOf is the decider of a request's caller in the workspace wsID.
func (s *Server) termDeciderOf(c *echo.Context, wsID string) *termDecider {
	at := s.principalsIn(c)
	return s.newTermDecider(c.Request().Context(), wsID, func(projectID string) (principal.Principal, error) {
		if _, ok := principalOf(c); !ok && s.AuthStore == nil {
			return unguardedPrincipal(requestActorOf(c), projectID), nil
		}
		p, err := at(projectID)
		if principal.Unresolved(err) {
			return principal.Principal{}, err
		}
		if err != nil {
			return principal.Principal{}, nil //nolint:nilerr // no standing in the project
		}
		return p, nil
	})
}

// newTermDecider is a decider that reads principals through at, for the
// request ctx serves. A request a tool's token carries is the tool's, whoever
// at resolves.
func (s *Server) newTermDecider(ctx context.Context, wsID string, at func(projectID string) (principal.Principal, error)) *termDecider {
	_, byTool := platev.ToolFromContext(ctx)
	return &termDecider{
		at: func(projectID string) (principal.Principal, error) {
			p, err := at(projectID)
			if byTool && p.Kind == principal.Person {
				p.Kind = principal.Tool
			}
			return p, err
		},
		projects: func(ctx context.Context) ([]string, error) { return s.termsLandIn(ctx, wsID) },
	}
}

// termsLandInOn is termsLandIn as tx, a transaction of the content store, sees
// them.
func (s *Server) termsLandInOn(ctx context.Context, tx platstore.ContextTx, wsID string) ([]string, error) {
	if on, ok := tx.(interface{ Runner() storage.Runner }); ok {
		return keyedProjects(ctx, on.Runner(), wsID)
	}
	return s.termsLandIn(ctx, wsID)
}

// keyedProjects lists the projects of a workspace that are bound to a context
// key.
func keyedProjects(ctx context.Context, q storage.Runner, wsID string) ([]string, error) {
	projects, err := bstore.LedgerReadsAt(q).WorkspaceProjects(ctx, wsID)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range projects {
		if p.Key != "" {
			out = append(out, p.ID)
		}
	}
	return out, nil
}

// termsLandIn lists the projects of a workspace a terms write is recorded in:
// the ones bound to a context key, as the terms log lists them, or every
// project where no log records the terms.
func (s *Server) termsLandIn(ctx context.Context, wsID string) ([]string, error) {
	if cs, ok := postgresContentStore(s.ContentStore); ok {
		return keyedProjects(ctx, cs.DB(), wsID)
	}
	if s.ContentStore == nil {
		return nil, nil
	}
	var out []string
	projects, err := s.ContentStore.ListWorkspaceProjects(ctx, wsID)
	if err != nil {
		return nil, fmt.Errorf("list the workspace's projects: %w", err)
	}
	for _, p := range projects {
		if p != nil {
			out = append(out, p.ID)
		}
	}
	return out, nil
}
