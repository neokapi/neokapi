package source

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/neokapi/neokapi/core/project"
)

// RecipeChangeOutcome is what a pull did with one recipe change an approval
// made on the venue.
type RecipeChangeOutcome struct {
	Path string
	// Applied is true when the working tree's recipe now says this.
	Applied bool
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
func (c *BowrainSourceConnector) applyPendingRecipeChanges(ctx context.Context) []RecipeChangeOutcome {
	if c.client == nil || c.project == nil {
		return nil
	}

	pending, err := c.client.PendingRecipeChanges(ctx)
	if err != nil {
		slog.WarnContext(ctx, "could not read pending recipe changes; pulling content only", "error", err)
		return nil
	}
	if len(pending) == 0 {
		return nil
	}

	// The changes are applied under one hold of the recipe's lock
	// (project.Edit). An edit made to the recipe since the pull began is kept
	// beside them. They are settled on the venue only once the recipe holds
	// them, so a recipe that cannot be written leaves them pending.
	var out []RecipeChangeOutcome
	var settle []settledChange
	recipePath := c.project.Layout.RecipePath
	_, err = project.Edit(ctx, recipePath, project.LoadOptions{SkipRequiresCheck: true}, func(proj *project.KapiProject) error {
		out, settle = nil, nil
		for _, ch := range pending {
			res := RecipeChangeOutcome{Path: ch.Path}

			// What the recipe says now, so a genuine disagreement can be named
			// rather than overwritten.
			if existing, ok := currentRecipeValue(proj, ch.Path); ok {
				var proposed string
				if err := json.Unmarshal(ch.Value, &proposed); err == nil && existing != "" && existing != proposed {
					res.Conflict = existing
					out = append(out, res)
					continue
				}
			}

			if _, err := project.SetField(proj, ch.Path, ch.Value); err != nil {
				res.Err = err
				out = append(out, res)
				continue
			}
			// A change that matched what the recipe already said is taken
			// too, and settled with the rest.
			res.Applied = true
			out = append(out, res)
			settle = append(settle, settledChange{ID: ch.ID, Path: ch.Path})
		}
		return nil
	})
	if err != nil {
		slog.WarnContext(ctx, "could not write the recipe; the venue's recipe changes stay pending", "error", err)
		if out == nil {
			for _, ch := range pending {
				out = append(out, RecipeChangeOutcome{Path: ch.Path})
			}
		}
		for i := range out {
			if out[i].Err == nil && out[i].Conflict == "" {
				out[i].Applied = false
				out[i].Err = fmt.Errorf("write recipe: %w", err)
			}
		}
		return out
	}

	for _, ch := range settle {
		if err := c.client.MarkRecipeChangeApplied(ctx, ch.ID); err != nil {
			slog.WarnContext(ctx, "recipe change applied locally but not settled on the venue",
				"path", ch.Path, "error", err)
		}
	}
	return out
}

// settledChange names a venue recipe change the working tree's recipe
// now holds, to settle once the recipe is written.
type settledChange struct {
	ID   string
	Path string
}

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
