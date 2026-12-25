// Package governlog writes a project's governance at the venue from its log.
//
// A project's governance is the chain of governance.write operations its log
// holds (core/projector.Governance). The venue's governance document
// (store.ProjectGovernance) and the project's recipe settings (its converge
// policy, translate_after level and term rules) are projections of the head of
// that chain, as the gate admits it, and Materialize is their only writer.
package governlog

import (
	"context"
	"fmt"
	"slices"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
)

// Result is what Materialize changed.
type Result struct {
	// Head is the governance write the projections now follow, "" when the
	// log holds none.
	Head string
	// Document reports that the governance document changed, and
	// DocumentBefore and DocumentDigest name it before and after.
	Document       bool
	DocumentBefore string
	DocumentDigest string
	// Settings lists each recipe setting that changed, with its value
	// before and after.
	Settings []platstore.SettingChange
	// Project is the project's row after the edit, nil when nothing read it.
	Project *platstore.Project
}

// Materialize brings the project's governance document and recipe settings
// to the head of its governance writes, reading the log through the gate on
// r and writing on w, the same transaction. A log that holds no admitted
// governance write leaves both as they are.
//
// The governance lock is taken before the log is read, so two transactions
// that materialize one project take turns and the later one writes the newer
// head.
func Materialize(ctx context.Context, r termslog.ObjectReader, w platstore.GovernanceWriter, projectID string, key workspace.ProjectKey) (Result, error) {
	var out Result
	held, err := w.LockProjectGovernance(ctx, projectID, "")
	if err != nil {
		return out, err
	}
	rd, err := termslog.ReadGated(ctx, r, &termslog.Gate{}, projectID, key)
	if err != nil {
		return out, fmt.Errorf("read the governance of project %s: %w", projectID, err)
	}
	head, author, err := headOf(ctx, termslog.GatedReader(r, projectID, rd.Admitted), rd.Admitted)
	if err != nil {
		return out, fmt.Errorf("read the governance of project %s: %w", projectID, err)
	}
	if head == nil {
		return out, nil
	}
	out.Head = head.ID
	out.DocumentBefore = held
	if len(head.Document) > platstore.MaxGovernanceDocument {
		return out, fmt.Errorf("governance write %s holds a document of %d bytes, over the %d a project's governance may hold",
			workspace.ShortOpID(head.ID), len(head.Document), platstore.MaxGovernanceDocument)
	}
	if digest := project.GovernanceDigest(head.Document); digest != held {
		// Only a document a resolver can read is stored, so every reader of
		// it resolves.
		if _, err := project.DecodeGovernance(head.Document); err != nil {
			return out, fmt.Errorf("governance write %s: %w", workspace.ShortOpID(head.ID), err)
		}
		if err := w.PutProjectGovernance(ctx, &platstore.ProjectGovernance{
			ProjectID: projectID,
			Digest:    digest,
			Document:  head.Document,
			PushedBy:  author,
		}); err != nil {
			return out, err
		}
		out.Document, out.DocumentDigest = true, digest
	}
	out.Project, _, err = w.EditGovernedProject(ctx, projectID, func(p *platstore.Project) (bool, error) {
		out.Settings = platstore.ApplyRecipeSettings(p, venue.ProjectSettings(head.Settings))
		return len(out.Settings) > 0, nil
	})
	if err != nil {
		return out, fmt.Errorf("write the kapi.yaml settings of project %s: %w", projectID, err)
	}
	return out, nil
}

// Head returns the head of a project's governance writes as Materialize
// reads it, nil when the log holds none.
func Head(ctx context.Context, r termslog.ObjectReader, projectID string, key workspace.ProjectKey) (*projector.GovernanceHead, error) {
	rd, err := termslog.ReadGated(ctx, r, &termslog.Gate{}, projectID, key)
	if err != nil {
		return nil, fmt.Errorf("read the governance of project %s: %w", projectID, err)
	}
	head, _, err := headOf(ctx, termslog.GatedReader(r, projectID, rd.Admitted), rd.Admitted)
	return head, err
}

// headOf returns the head of a project's governance from the entries the
// gate admitted, and the member who pushed it: the last governance write in
// the order the server accepted the entries (admission.Entry.Accepted). The
// order is the server's, never the writes' ids, which their writers choose;
// admission reads the same order when it checks a write's base
// (contextop.Judge). Nil when the entries hold none.
func headOf(ctx context.Context, log projector.LogReader, admitted []termslog.Entry) (*projector.GovernanceHead, string, error) {
	for _, e := range slices.Backward(admitted) {
		if e.Op.Kind != projector.KindGovernance {
			continue
		}
		g, err := projector.GovernanceOf(ctx, log, e.Op)
		if err != nil {
			return nil, "", err
		}
		return &projector.GovernanceHead{ID: e.Op.ID, Governance: g}, e.PushedBy.UserID, nil
	}
	return nil, "", nil
}

// Events is the audit record of what Materialize changed: one
// project_setting_changed for the governance document and one for each
// recipe setting, with the values before and after, attributed to actor, and
// one recipe_changed for the lot. Nil when nothing changed.
func Events(source, projectID, workspaceID, actor string, r Result) []platev.Event {
	if !r.Document && len(r.Settings) == 0 {
		return nil
	}
	if actor == "" {
		actor = "system"
	}
	event := func(resourceType, resourceID string, before, after map[string]string) platev.Event {
		return platev.Event{
			Type: platev.EventProjectSettingChanged, Source: source, ProjectID: projectID, WorkspaceID: workspaceID, Actor: actor,
			ResourceType: resourceType, ResourceID: resourceID,
			Data:   map[string]string{"source": source, "governance_write": r.Head},
			Before: before, After: after,
		}
	}
	var out []platev.Event
	recipe := platev.RecipeChange{Source: source}
	if r.Document {
		out = append(out, event("project_governance", projectID,
			map[string]string{"governance_digest": r.DocumentBefore},
			map[string]string{"governance_digest": r.DocumentDigest}))
	}
	for _, ch := range r.Settings {
		recipe.Settings = append(recipe.Settings, platev.SettingChange{Name: ch.Setting, Before: ch.From, After: ch.To})
		out = append(out, event("project_setting", ch.Setting,
			map[string]string{ch.Setting: ch.From}, map[string]string{ch.Setting: ch.To}))
	}
	out = append(out, platev.Event{
		Type: platev.EventRecipeChanged, Source: source, ProjectID: projectID, WorkspaceID: workspaceID, Actor: actor,
		ResourceType: "project", ResourceID: projectID, Data: recipe.Data(),
	})
	return out
}
