package server

import (
	"context"
	"fmt"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/termcandidate"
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
	// applies in others where they do not. They may suggest a wording.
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
	if p.Kind != principal.Person || !p.Project.Has(platauth.PermManageTerms) || !p.Coordinates.Unconstrained() {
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
		// The map is this answer's own: the principal is kept for the next one.
		p.Elsewhere = map[string]platauth.Permission{}
		for _, id := range projects {
			if id == projectID || !termscope.AppliesIn(cp, id) {
				continue
			}
			there, err := d.principal(id)
			if err != nil {
				return termNothing, err
			}
			p.Elsewhere[id] = there.Project
			landing.Projects = append(landing.Projects, id)
		}
	}
	if admission.Principal(p, projectID).Authority.Holds(contextop.NeedTerms, landing) {
		return termDecides, nil
	}
	return termSuggests, nil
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

// termDeciderOf is the decider of a request's caller in the workspace wsID.
func (s *Server) termDeciderOf(c *echo.Context, wsID string) *termDecider {
	return s.newTermDecider(c.Request().Context(), wsID, func(projectID string) (principal.Principal, error) {
		if _, ok := principalOf(c); !ok && s.AuthStore == nil {
			return unguardedPrincipal(requestActorOf(c), projectID), nil
		}
		p, err := s.principalAt(c, projectID)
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

// termsLandIn lists the projects of a workspace a terms write is recorded in:
// the ones bound to a context key, as the terms log lists them, or every
// project where no log records the terms.
func (s *Server) termsLandIn(ctx context.Context, wsID string) ([]string, error) {
	var out []string
	if cs, ok := postgresContentStore(s.ContentStore); ok {
		projects, err := bstore.LedgerReadsAt(cs.DB()).WorkspaceProjects(ctx, wsID)
		if err != nil {
			return nil, err
		}
		for _, p := range projects {
			if p.Key != "" {
				out = append(out, p.ID)
			}
		}
		return out, nil
	}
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
