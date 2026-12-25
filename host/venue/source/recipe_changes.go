package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// RecipeChangeOutcome is what a pull did with one recipe change an approval
// made on the venue.
type RecipeChangeOutcome struct {
	Path string
	// Applied is true when the working tree's recipe now says this.
	Applied bool
	// Value is what the recipe says at Path once the change is applied, as
	// JSON.
	Value string
	// Conflict names the value the recipe already had, when it differed from
	// the one proposed. A conflict is reported, never resolved: a coordinate is
	// a decision, and overwriting one silently would make the venue the author
	// of a choice somebody made here.
	Conflict string
	// Err is a proposal that could not be applied at all: an unknown path, a
	// derived axis, an unreadable value, or a recipe that could not be written.
	Err error
}

// applyPendingRecipeChanges writes the recipe fields an approval decided on the
// venue into this working tree, and settles each on the server once the
// recipe holds it.
//
// This runs BEFORE content in a pull. A coordinate is minted by the recipe, so
// content arriving at a point the recipe does not yet declare is the same
// divergence the venue refuses on the other side. The recipe has to be able to
// account for what the pull is about to write.
//
// A failure here never fails the pull. The recipe is a decision waiting to be
// reviewed in git; content is the work. A change the recipe could not take
// stays pending on the venue for the next pull.
func (c *Connector) applyPendingRecipeChanges(ctx context.Context) []RecipeChangeOutcome {
	if c.client == nil || c.project == nil {
		return nil
	}

	pending, err := c.client.PendingRecipeChanges(ctx)
	if err != nil {
		// The pull itself fails for a workspace that has moved, and says so.
		if _, moved := errors.AsType[*apiclient.WorkspaceMovedError](err); !moved {
			slog.WarnContext(ctx, "could not read pending changes to kapi.yaml; pulling content only", "error", err)
		}
		return nil
	}
	if len(pending) == 0 {
		return nil
	}

	// Each change is applied on its own, in the order it was decided, by one
	// project.Edit: the recipe as it stands is read, changed, checked and
	// written under one hold of its lock, so an edit made since the pull began
	// is kept. A change the recipe cannot take writes nothing, is reported and
	// stays pending on the venue, and the changes after it still apply. A
	// change is settled on the venue only once the recipe holds it.
	recipePath := c.project.Layout.RecipePath
	out := make([]RecipeChangeOutcome, 0, len(pending))
	for _, ch := range pending {
		res := RecipeChangeOutcome{Path: ch.Path}
		_, err := project.Edit(ctx, recipePath, project.LoadOptions{SkipRequiresCheck: true}, func(proj *project.KapiProject) error {
			// What the recipe says now, so a genuine disagreement can be named
			// rather than overwritten.
			if existing, ok := currentRecipeValue(proj, ch.Path); ok {
				var proposed string
				if err := json.Unmarshal(ch.Value, &proposed); err == nil && existing != "" && existing != proposed {
					res.Conflict = existing
					return errConflict
				}
			}
			value := ch.Value
			if ch.Path == targetLanguagesPath {
				var err error
				if value, res.Conflict, err = takeLanguages(proj.Defaults.TargetLanguages, ch); err != nil {
					res.Err = err
					return err
				}
				if res.Conflict != "" {
					return errConflict
				}
			}
			if _, err := project.SetField(proj, ch.Path, value); err != nil {
				res.Err = err
				return err
			}
			res.Value = string(value)
			return nil
		})
		switch {
		case res.Conflict != "" || res.Err != nil:
			// The outcome already says why; the change stays pending.
		case err != nil:
			res.Err = fmt.Errorf("write kapi.yaml: %w", err)
			slog.WarnContext(ctx, "could not apply a change to kapi.yaml from the server; it stays pending",
				"path", ch.Path, "error", err)
		default:
			// A change that matched what the recipe already said is taken too.
			res.Applied = true
			if err := c.client.MarkRecipeChangeApplied(ctx, ch.ID); err != nil {
				slog.WarnContext(ctx, "change to kapi.yaml applied here but not settled on the server",
					"path", ch.Path, "error", err)
			}
		}
		out = append(out, res)
	}
	return out
}

// targetLanguagesPath is the recipe field that lists the target languages.
const targetLanguagesPath = "defaults.target_languages"

// takeLanguages returns the target languages the recipe has once it takes ch.
// A recipe that lists what the venue had before the change takes the venue's
// list. One that was edited too takes what the change added and gives up what
// it removed, and keeps its own languages. Where the venue does not say what
// it had, a recipe with a language of its own is a conflict: nothing tells
// whether it was added here or removed there.
func takeLanguages(mine []model.LocaleID, ch apiclient.PendingRecipeChange) (value json.RawMessage, conflict string, err error) {
	var now, was []string
	if err := json.Unmarshal(ch.Value, &now); err != nil {
		return nil, "", fmt.Errorf("read the change to %s: %w", ch.Path, err)
	}
	have := make([]string, len(mine))
	for i, l := range mine {
		have[i] = string(l)
		if c, err := locale.Canonical(have[i]); err == nil {
			have[i] = string(c)
		}
	}
	if len(ch.Was) == 0 {
		if own := project.ListChangeOf(now, have).Added; len(own) > 0 {
			return nil, strings.Join(have, ", "), nil
		}
		return ch.Value, "", nil
	}
	if err := json.Unmarshal(ch.Was, &was); err != nil {
		return nil, "", fmt.Errorf("read the change to %s: %w", ch.Path, err)
	}
	if slices.Equal(have, was) {
		return ch.Value, "", nil
	}
	value, err = json.Marshal(project.ListChangeOf(was, now).Apply(have))
	return value, "", err
}

// errConflict stops an edit whose change disagrees with what the recipe
// already says, so nothing is written; the outcome names the conflict.
var errConflict = errors.New("kapi.yaml already says something else here")

// currentRecipeValue reads what the recipe says at a settable path today, for
// the paths where a disagreement is possible. It answers false for a path with
// nothing set, the ordinary case.
func currentRecipeValue(proj *project.KapiProject, path string) (string, bool) {
	if axis, ok := strings.CutPrefix(path, "defaults.coordinates."); ok {
		v, present := proj.Defaults.Coordinates[axis]
		return v, present
	}
	// A collection's channel is the other half of the coordinate surface, and
	// it is a decision in exactly the same way: a working tree that already
	// places a collection somewhere has said where its content sits, and a pull
	// that quietly moved it would relabel content the recipe governs.
	if rest, ok := strings.CutPrefix(path, "collections."); ok {
		// Split at the last dot: the field name holds none, and a collection
		// name might.
		name, field, split := strings.CutLast(rest, ".")
		if !split || field != "channel" {
			return "", false
		}
		for i := range proj.Collections {
			if proj.Collections[i].Name == name {
				return proj.Collections[i].Channel, true
			}
		}
	}
	return "", false
}
