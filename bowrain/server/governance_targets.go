package server

import (
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/governlog"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
)

// The recipe owns a project's target languages. A project whose governance a
// push has written takes them from the head of its governance writes
// (platstore.ApplyRecipeSettings), so a change made here is a governance write
// over that head: the server drafts the new list at once, and every checkout
// reads the write on its next pull. The pending recipe change filed beside it
// brings kapi.yaml in line, after which the checkout's recipe holds the head.

// writeTargetLanguages records a governance write over the project's head
// that sets its target languages to targets, as the caller, and brings the
// project's settings to it. It reports false, writing nothing, for a project
// with no governance head: no push has written its governance, so the
// project's own list is still the one in force.
func (s *Server) writeTargetLanguages(c *echo.Context, proj *platstore.Project, targets []string) (bool, error) {
	ctx := c.Request().Context()
	objects, ok := s.contextObjects()
	if !ok {
		return false, nil
	}
	key, err := objects.ContextKey(ctx, proj.ID)
	if err != nil || key == "" {
		return false, err
	}
	head, err := governlog.Head(ctx, objects, proj.ID, workspace.ProjectKey(key))
	if err != nil || head == nil {
		return false, err
	}
	g, err := withTargetLanguages(head, targets)
	if err != nil {
		return false, err
	}
	op, err := projector.GovernanceWrite(workspace.ProjectKey(key), time.Now(), projector.Origin{By: "web"}, g)
	if err != nil {
		return false, err
	}
	log := &contextLog{
		objects: objects,
		cache:   s.contextLogs.project(proj.ID),
		project: proj.ID,
		member:  s.ledgerMemberOf(c),
		nameOf:  s.displayName,
	}
	recorded, err := log.Record(ctx, op)
	if err != nil {
		return false, fmt.Errorf("record the governance write: %w", err)
	}
	if err := s.materializeGovernance(ctx, proj.ID, proj.WorkspaceID, requestActorOf(c).UserID, workspace.ProjectKey(key), recorded); err != nil {
		return false, err
	}
	return true, nil
}

// withTargetLanguages is head's governance with targets as the recipe's
// defaults.target_languages, in the document and in the settings, written
// over head and from no commit.
func withTargetLanguages(head *projector.GovernanceHead, targets []string) (projector.Governance, error) {
	doc, err := project.DecodeGovernance(head.Document)
	if err != nil {
		return projector.Governance{}, err
	}
	doc.Defaults.TargetLanguages = make([]model.LocaleID, len(targets))
	for i, l := range targets {
		doc.Defaults.TargetLanguages[i] = model.LocaleID(l)
	}
	encoded, _, err := project.EncodeGovernance(doc)
	if err != nil {
		return projector.Governance{}, err
	}
	settings := maps.Clone(head.Settings)
	if settings == nil {
		settings = map[string]string{}
	}
	settings[venue.SettingTargetLanguages] = strings.Join(targets, ",")
	return projector.Governance{Document: encoded, Settings: settings, Base: head.ID}, nil
}
