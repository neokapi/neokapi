package host

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// A project created on a venue is born there with its identity: the venue
// mints the key its context is recorded under and opens its log. A checkout
// that connects to it adopts that key as its recipe's id, so the checkout and
// the venue record one project's context under one key, and a pull continues
// the venue's log. A checkout never mints a second identity for a project
// that already has one.

// IDAdoption reports what AdoptProjectID did to the recipe.
type IDAdoption struct {
	// ID is the identity the recipe carries after the call.
	ID string `json:"id"`
	// Written is true when the call wrote ID into the recipe.
	Written bool `json:"written"`
	// Replaced is the id the recipe carried before, when the call replaced
	// one that nothing was recorded under.
	Replaced string `json:"replaced,omitempty"`
	// Stranded is the identity the recipe answered to before, when context
	// is recorded under it on this machine. That context stays under the old
	// key; the venue's log is what the project continues from.
	Stranded string `json:"stranded,omitempty"`
}

// IdentityConflictError refuses an adoption that would re-key a project whose
// recipe already carries another identity with context recorded under it.
type IdentityConflictError struct {
	Recipe, Venue string
}

func (e *IdentityConflictError) Error() string {
	return fmt.Sprintf(
		"this checkout records its context under %s, and the project it connects to records its context under %s. "+
			"Connect a checkout of that project instead, or connect this one to a new project", e.Recipe, e.Venue)
}

// AdoptProjectID gives the recipe at recipePath the identity key, the context
// key of the project the checkout connects to, through the recipe's one locked
// save. A recipe already answering to key is left alone. A recipe with no id
// takes key as its id. A recipe whose id is another one takes key only while
// nothing is recorded under its own id on this machine, which is the case for
// an id `kapi init` minted a moment before the connection; otherwise the
// adoption is refused with an *IdentityConflictError and nothing is written.
// An empty key, from a venue that holds no key for the project yet, changes
// nothing: the checkout's first push binds its own.
func (a *App) AdoptProjectID(ctx context.Context, recipePath, key string) (IDAdoption, error) {
	proj, err := project.LoadWithOptions(recipePath, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return IDAdoption{}, fmt.Errorf("load project: %w", err)
	}
	current := proj.Identity()
	if key == "" || key == current {
		return IDAdoption{ID: current}, nil
	}
	if !strings.HasPrefix(key, project.IDPrefix) {
		// A venue project keyed by a recipe's name before recipes carried
		// ids. The recipe answers to it by that name.
		return IDAdoption{}, fmt.Errorf(
			"the project this checkout connects to records its context under the name %q; set `name: %s` in kapi.yaml and connect again", key, key)
	}
	if err := project.ValidateID(key); err != nil {
		return IDAdoption{}, err
	}
	recorded, err := a.recordsUnder(ctx, workspace.ProjectKey(current))
	if err != nil {
		return IDAdoption{}, err
	}
	out := IDAdoption{ID: key, Written: true}
	switch {
	case proj.ID == "":
		raw, err := json.Marshal(key)
		if err != nil {
			return IDAdoption{}, err
		}
		if _, err := project.SetField(proj, "id", raw); err != nil {
			return IDAdoption{}, err
		}
		if err := project.SaveContext(ctx, recipePath, proj); err != nil {
			return IDAdoption{}, err
		}
		if recorded {
			out.Stranded = current
		}
	case recorded:
		return IDAdoption{}, &IdentityConflictError{Recipe: proj.ID, Venue: key}
	default:
		// Nothing is recorded under the id the recipe carries, so replacing
		// it strands nothing (project.SetField refuses only that).
		out.Replaced = proj.ID
		if _, err := project.Edit(ctx, recipePath, project.LoadOptions{SkipRequiresCheck: true}, func(p *project.KapiProject) error {
			if p.ID != out.Replaced {
				return fmt.Errorf("kapi.yaml: %w", project.ErrRecipeChanged)
			}
			p.ID = key
			return nil
		}); err != nil {
			return IDAdoption{}, err
		}
	}
	return out, nil
}

// recordsUnder reports whether this machine's workspace holds an operation of
// the project keyed by key that travels with its context: anything beyond the
// registration and the other kinds that stay on the machine.
func (a *App) recordsUnder(ctx context.Context, key workspace.ProjectKey) (bool, error) {
	if key == "" {
		return false, nil
	}
	ws, err := a.Workspace(ctx)
	if err != nil {
		return false, err
	}
	ops, err := ws.Select(ctx, workspace.OpQuery{Project: key})
	if err != nil {
		return false, err
	}
	for _, op := range ops {
		if !slices.Contains(projector.LocalKinds, op.Kind) {
			return true, nil
		}
	}
	return false, nil
}
