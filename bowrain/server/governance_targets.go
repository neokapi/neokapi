package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/labstack/echo/v5"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/governlog"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/venue/schema"
)

// The recipe owns a project's target languages and its converge policy. A
// project whose governance a push has written takes them from the head of its
// governance writes (platstore.ApplyRecipeSettings), so a change made here is a
// governance write over that head: the server runs by the new value at once,
// and every checkout reads the write on its next pull. The pending recipe
// change filed beside it brings kapi.yaml in line, after which the checkout's
// recipe holds the head. A project with no head has no recipe in force, and
// its own columns are the values it runs by.

// recipePathConverge is the recipe field a converge-policy change sets: the
// converge key of the venue's block.
var recipePathConverge = schema.VenueKey + ".converge"

// recipeOwnedChange is a change to settings the recipe owns. A nil field is
// left as the head holds it.
type recipeOwnedChange struct {
	// Targets is the project's target languages, each canonical.
	Targets []string
	// Converge is the converge policy, on-push or manual.
	Converge *string
}

func (ch recipeOwnedChange) empty() bool { return ch.Targets == nil && ch.Converge == nil }

// writeTargetLanguages records a governance write over the project's head
// that sets its target languages to targets, as the caller. See
// writeRecipeOwned.
func (s *Server) writeTargetLanguages(c *echo.Context, proj *platstore.Project, targets []string) (bool, error) {
	return s.writeRecipeOwned(c.Request().Context(), proj, s.ledgerMemberOf(c), requestActorOf(c).UserID, "web", recipeOwnedChange{Targets: targets})
}

// writeRecipeOwned records a governance write over the project's head that
// applies ch, as member, and brings the project's settings to it. by names
// the surface the change came from. It reports false, writing nothing, for a
// project with no governance head: no push has written its governance, so the
// project's own values are still the ones in force.
//
// A tool may not change a setting the recipe owns (errRecipeOwnedTool). A
// write that admission keeps only as a suggestion changes nothing in force
// and answers errRecipeOwnedSuggested, so the caller files no recipe change.
func (s *Server) writeRecipeOwned(ctx context.Context, proj *platstore.Project, member LedgerMember, actor, by string, ch recipeOwnedChange) (bool, error) {
	if ch.empty() {
		return false, nil
	}
	head, key, err := s.governanceHeadOf(ctx, proj.ID)
	if err != nil || head == nil {
		return false, err
	}
	if member.Tool != "" {
		return false, errRecipeOwnedTool
	}
	objects, _ := s.contextObjects()
	g, err := withRecipeOwned(head, ch)
	if err != nil {
		return false, err
	}
	op, err := projector.GovernanceWrite(key, time.Now(), projector.Origin{By: by}, g)
	if err != nil {
		return false, err
	}
	log := &contextLog{
		objects: objects,
		cache:   s.contextLogs.project(proj.ID),
		project: proj.ID,
		member:  member,
		nameOf:  s.ledgerName,
	}
	var judged contextop.Judged
	log.onJudged = func(j contextop.Judged) { judged = j }
	recorded, err := log.Record(ctx, op)
	if err != nil {
		return false, fmt.Errorf("record the governance write: %w", err)
	}
	// Record gives the write its id, so the outcome is read by the id it
	// recorded.
	if len(recorded) != 1 {
		return false, fmt.Errorf("record the governance write: recorded %d operations", len(recorded))
	}
	if outcome, ok := judged.Outcome(recorded[0].ID); !ok || outcome != contextop.Admitted {
		return false, errRecipeOwnedSuggested
	}
	if err := s.materializeGovernance(ctx, proj.ID, proj.WorkspaceID, actor, key, recorded); err != nil {
		return false, err
	}
	return true, nil
}

// governanceHeadOf returns the head of the project's governance writes and
// the project's context key, or a nil head when no push has written its
// governance.
func (s *Server) governanceHeadOf(ctx context.Context, projectID string) (*projector.GovernanceHead, workspace.ProjectKey, error) {
	objects, ok := s.contextObjects()
	if !ok {
		return nil, "", nil
	}
	key, err := objects.ContextKey(ctx, projectID)
	if err != nil || key == "" {
		return nil, "", err
	}
	head, err := governlog.Head(ctx, objects, projectID, workspace.ProjectKey(key))
	if err != nil {
		return nil, "", err
	}
	return head, workspace.ProjectKey(key), nil
}

// projectSettingsOwner says who holds the project's target languages and its
// converge policy: venue.ContextOwnerRecipe once a push has written the
// project's governance, whose head they come from, and
// venue.ContextOwnerWorkspace before that. It reads the one row that
// materializing a head writes, and not the log governanceHeadOf reads.
func (s *Server) projectSettingsOwner(ctx context.Context, projectID string) (string, error) {
	if r, ok := platstore.Governance(s.ContentStore); ok {
		g, err := r.GetProjectGovernance(ctx, projectID, "")
		if err != nil {
			return "", err
		}
		if g != nil {
			return venue.ContextOwnerRecipe, nil
		}
	}
	return venue.ContextOwnerWorkspace, nil
}

// proposeRecipeOwned files ch as pending recipe changes, one per field it
// sets, which the next pull writes into kapi.yaml. A list goes with what it
// held before, so the pull brings the change into a list edited there too.
func (s *Server) proposeRecipeOwned(ctx context.Context, workspaceID, projectID, createdBy string, ch recipeOwnedEdit) error {
	if s.RecipeChangeStore == nil {
		return nil
	}
	propose := func(path string, value any, was []string) error {
		raw, err := json.Marshal(value)
		if err != nil {
			return fmt.Errorf("encode %s: %w", path, err)
		}
		var before json.RawMessage
		if was != nil {
			if before, err = json.Marshal(was); err != nil {
				return fmt.Errorf("encode %s: %w", path, err)
			}
		}
		if err := s.RecipeChangeStore.ProposeRecipeChange(ctx, &bstore.PendingRecipeChange{
			WorkspaceID: workspaceID,
			ProjectID:   projectID,
			Path:        path,
			Value:       raw,
			Was:         before,
			CreatedBy:   createdBy,
		}); err != nil {
			return fmt.Errorf("propose kapi.yaml change %s: %w", path, err)
		}
		return nil
	}
	if ch.Targets != nil {
		if err := propose(recipePathTargetLanguages, ch.Targets, ch.before); err != nil {
			return err
		}
	}
	if ch.Converge != nil {
		if err := propose(recipePathConverge, *ch.Converge, nil); err != nil {
			return err
		}
	}
	return nil
}

// canonicalTargets returns targets in canonical form, each once, in the order
// given. It refuses a code that is not a language and the source language.
func canonicalTargets(targets []string, source model.LocaleID) ([]string, error) {
	out := make([]string, 0, len(targets))
	for _, l := range targets {
		c, err := locale.Canonical(strings.TrimSpace(l))
		if err != nil || c == "" {
			return nil, fmt.Errorf("%q is not a language code", l)
		}
		if c == source {
			return nil, fmt.Errorf("the source language %s can't be a target language", c)
		}
		if !slices.Contains(out, string(c)) {
			out = append(out, string(c))
		}
	}
	return out, nil
}

// withRecipeOwned is head's governance with ch applied, written over head and
// from no commit. Target languages go into the document's
// defaults.target_languages and into the settings; the converge policy lives
// in the venue's block, outside the governance document, so it goes into the
// settings alone.
func withRecipeOwned(head *projector.GovernanceHead, ch recipeOwnedChange) (projector.Governance, error) {
	encoded := head.Document
	if ch.Targets != nil {
		doc, err := project.DecodeGovernance(head.Document)
		if err != nil {
			return projector.Governance{}, err
		}
		doc.Defaults.TargetLanguages = make([]model.LocaleID, len(ch.Targets))
		for i, l := range ch.Targets {
			doc.Defaults.TargetLanguages[i] = model.LocaleID(l)
		}
		if encoded, _, err = project.EncodeGovernance(doc); err != nil {
			return projector.Governance{}, err
		}
	}
	settings := maps.Clone(head.Settings)
	if settings == nil {
		settings = map[string]string{}
	}
	if ch.Targets != nil {
		settings[venue.SettingTargetLanguages] = strings.Join(ch.Targets, ",")
	}
	if ch.Converge != nil {
		settings[venue.SettingConvergePolicy] = *ch.Converge
	}
	return projector.Governance{Document: encoded, Settings: settings, Base: head.ID}, nil
}

// recipeOwnedRefusal is a change to a recipe-owned setting the server
// refuses, with the HTTP status and the error code it answers with.
type recipeOwnedRefusal struct {
	status int
	code   string
	msg    string
}

func (e *recipeOwnedRefusal) Error() string { return e.msg }

// recipeOwnedSuggestedCode answers, with status 403, a change to a
// recipe-owned setting that admission kept only as a suggestion.
const recipeOwnedSuggestedCode = "recipe_setting_suggested"

var (
	// errRecipeOwnedTool refuses a tool's change to a setting the recipe owns.
	errRecipeOwnedTool = &recipeOwnedRefusal{
		status: http.StatusForbidden, code: toolTokenRefusedCode,
		msg: "a tool token cannot change a setting kapi.yaml owns: change kapi.yaml, or sign in as a member who may manage the project",
	}
	// errRecipeOwnedSuggested answers a change admission kept as a suggestion.
	errRecipeOwnedSuggested = &recipeOwnedRefusal{
		status: http.StatusForbidden, code: recipeOwnedSuggestedCode,
		msg: "only a member who may manage the project can change a setting kapi.yaml owns; the change is kept as a suggestion for one",
	}
	// errLastTarget refuses a change that leaves a project no target language.
	errLastTarget = &recipeOwnedRefusal{
		status: http.StatusBadRequest,
		msg:    "a project keeps at least one target language: turn another one on first",
	}
)

// recipeOwnedError answers err from a change to a recipe-owned setting.
func (s *Server) recipeOwnedError(c *echo.Context, err error) error {
	if r, ok := errors.AsType[*recipeOwnedRefusal](err); ok {
		if r == errRecipeOwnedTool {
			s.emitAudit(c, auditEvent{
				Type:      platev.EventAuthzDenied,
				ProjectID: projectParam(c),
				Effect:    "deny",
				Data:      map[string]string{"reason": "tool_token_recipe_setting", "path": c.Path()},
			})
		}
		return c.JSON(r.status, ErrorResponse{Error: r.msg, Code: r.code})
	}
	if resp, ok := admissionRefusal(c, err); ok {
		return resp
	}
	return serverErr(c, err)
}

// recipeOwnedEdit is the recipe-owned part of a project-settings change.
type recipeOwnedEdit struct {
	recipeOwnedChange
	// before is the project's target languages before the change.
	before []string
}

// applyRecipeOwnedEdit is editRecipeOwned for a request on the project
// pid in workspace wsID.
func (s *Server) applyRecipeOwnedEdit(c *echo.Context, pid, wsID string, targets []string, converge *string) (recipeOwnedEdit, bool, error) {
	if targets == nil && converge == nil {
		return recipeOwnedEdit{}, false, nil
	}
	ctx := c.Request().Context()
	proj, err := s.ContentStore.GetProject(ctx, pid)
	if err != nil && !noSuch(err) {
		return recipeOwnedEdit{}, false, fmt.Errorf("read the project: %w", err)
	}
	if err != nil || (wsID != "" && proj.WorkspaceID != wsID) {
		return recipeOwnedEdit{}, false, &recipeOwnedRefusal{status: http.StatusNotFound, msg: errNoProject.Error()}
	}
	return s.editRecipeOwned(ctx, proj, s.ledgerMemberOf(c), requestActorOf(c).UserID, "web", recipeChangeActor(c), targets, converge)
}

// editRecipeOwned applies a change to a project's target languages or
// converge policy. targets is canonicalized first. For a project with a
// governance head it records a governance write over the head and, once
// admission admits it, files the pending recipe changes and reports governed:
// the project's columns already hold the change, and the caller leaves them
// alone. For a project with no head it changes nothing and the caller writes
// the columns. A refusal is a *recipeOwnedRefusal.
func (s *Server) editRecipeOwned(ctx context.Context, proj *platstore.Project, member LedgerMember, actor, by, createdBy string, targets []string, converge *string) (recipeOwnedEdit, bool, error) {
	out := recipeOwnedEdit{before: []string{}}
	for _, l := range proj.TargetLanguages {
		out.before = append(out.before, string(l))
	}
	if targets != nil {
		canonical, err := canonicalTargets(targets, proj.DefaultSourceLanguage)
		if err != nil {
			return out, false, &recipeOwnedRefusal{status: http.StatusBadRequest, msg: err.Error()}
		}
		out.Targets = canonical
	}
	out.Converge = converge
	if out.empty() {
		return out, false, nil
	}
	head, _, err := s.governanceHeadOf(ctx, proj.ID)
	if err != nil {
		return out, false, err
	}
	if head == nil {
		return out, false, nil
	}
	if out.Targets != nil && len(out.Targets) == 0 {
		return out, false, errLastTarget
	}
	written, err := s.writeRecipeOwned(ctx, proj, member, actor, by, out.recipeOwnedChange)
	if err != nil || !written {
		return out, false, err
	}
	if err := s.proposeRecipeOwned(ctx, proj.WorkspaceID, proj.ID, createdBy, out); err != nil {
		return out, true, err
	}
	return out, true, nil
}

// recipeOwnedProperties maps each project property a recipe owns to the
// kapi.yaml field that sets it. The head of a project's governance writes
// sets them (platstore.ApplyRecipeSettings).
var recipeOwnedProperties = map[string]string{
	platstore.TranslateAfterProperty:  "defaults.translate_after",
	platstore.TermRulesProperty:       "term_rules: in the flows of kapi.yaml",
	platstore.FrozenLanguagesProperty: "defaults.frozen_languages",
}

// recipeOwnedPropertyCode answers, with status 409, a project-settings change
// to a property the recipe owns on a project whose recipe is in force.
const recipeOwnedPropertyCode = "recipe_owned_setting"

// refuseRecipeOwnedProperties refuses a change to a property the recipe owns
// on project pid of workspace wsID, when a push has put the recipe in force:
// the next push would write the recipe's value over it. A project with no
// governance head, or one this workspace does not hold, passes.
func (s *Server) refuseRecipeOwnedProperties(ctx context.Context, pid, wsID string, props map[string]string) error {
	var fields []string
	for _, key := range slices.Sorted(maps.Keys(props)) {
		if field, ok := recipeOwnedProperties[key]; ok {
			fields = append(fields, fmt.Sprintf("%s (%s)", key, field))
		}
	}
	if len(fields) == 0 {
		return nil
	}
	proj, err := s.ContentStore.GetProject(ctx, pid)
	if err != nil && !noSuch(err) {
		return fmt.Errorf("read the project: %w", err)
	}
	if err != nil || (wsID != "" && proj.WorkspaceID != wsID) {
		return nil
	}
	head, _, err := s.governanceHeadOf(ctx, proj.ID)
	if err != nil || head == nil {
		return err
	}
	return &recipeOwnedRefusal{
		status: http.StatusConflict, code: recipeOwnedPropertyCode,
		msg: "the project's kapi.yaml sets " + strings.Join(fields, ", ") + ": change it in kapi.yaml and push",
	}
}
