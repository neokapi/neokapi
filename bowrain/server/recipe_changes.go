package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/venue"

	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// RecipeChangeStore is the three calls the recipe-change handlers make. A
// narrow interface rather than the whole store, so what these endpoints touch
// is legible from here.
type RecipeChangeStore interface {
	ProposeRecipeChange(ctx context.Context, ch *bstore.PendingRecipeChange) error
	PendingRecipeChanges(ctx context.Context, projectID string) ([]*bstore.PendingRecipeChange, error)
	MarkRecipeChangeApplied(ctx context.Context, projectID, changeID string) error
}

// ApproveAxisRequest approves one axis of a project's context space.
//
// Approving an axis is a separate decision from approving an artefact that sits
// on it: an axis changes the shape of the context space, an artefact changes
// what governs one point in it. Only the first edits the recipe.
//
// Collection is required for the STRUCTURAL axes and refused for the rest.
// product and channel are derived from a collection's `channel:`, so approving
// one is a statement about a particular collection, and which one is not
// derivable: a scan reads a corpus of pasted text, links and uploads, never the
// project's collections. The person approving says which.
type ApproveAxisRequest struct {
	Axis       string `json:"axis"`
	Value      string `json:"value"`
	Collection string `json:"collection,omitempty"`
}

// HandleApproveAxis records an approved axis as a pending recipe change.
//
// It does not declare the axis. Nothing here makes a coordinate real: the row
// waits for a pull to write `defaults.coordinates.<axis>` into kapi.yaml, where
// git reviews it, and the axis exists once that lands and a push carries
// content at it. The recipe remains the only thing that mints a coordinate.
func (s *Server) HandleApproveAxis(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageVoice); err != nil {
		return err
	}
	if s.RecipeChangeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "kapi.yaml changes not configured"})
	}

	var req ApproveAxisRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: err.Error()})
	}
	axis := strings.ToLower(strings.TrimSpace(req.Axis))
	value := strings.ToLower(strings.TrimSpace(req.Value))
	if axis == "" || value == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "axis and value are required"})
	}

	projectID := c.Param("id")
	if projectID == "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{Error: "project id is required"})
	}
	wsID, _ := c.Get("workspace_id").(string)

	structural := axis == project.ProductAxis || axis == project.ChannelAxis
	collection := strings.TrimSpace(req.Collection)
	if !structural && collection != "" {
		return c.JSON(http.StatusBadRequest, ErrorResponse{
			Error: axis + " is a declared axis: it is set on the project's default point and inherited by every collection, so naming one is a narrower claim than the axis makes",
		})
	}

	// The two paths a coordinate can be written at. A declared axis is one
	// value on the project's default point; a structural one is a collection
	// sitting somewhere, spelled as the `channel:` both axes derive from.
	path := "defaults.coordinates." + axis
	if structural {
		if collection == "" {
			return c.JSON(http.StatusConflict, ErrorResponse{
				Error: axis + " is derived from a collection's channel, not declared: name the collection this applies to",
			})
		}
		ref, cerr := s.channelRefFor(c.Request().Context(), projectID, collection, axis, value)
		if cerr != nil {
			return refusedOr(c, http.StatusConflict, cerr)
		}
		path, value = "collections."+collection+".channel", ref
	}

	raw, err := json.Marshal(value)
	if err != nil {
		return serverErr(c, fmt.Errorf("encode axis value: %w", err))
	}

	ch := &bstore.PendingRecipeChange{
		WorkspaceID: wsID,
		ProjectID:   projectID,
		Path:        path,
		Value:       raw,
		CreatedBy:   recipeChangeActor(c),
	}
	if err := s.RecipeChangeStore.ProposeRecipeChange(c.Request().Context(), ch); err != nil {
		return serverErr(c, fmt.Errorf("propose kapi.yaml change %s: %w", ch.Path, err))
	}
	return c.JSON(http.StatusOK, ch)
}

// channelRefFor composes the `product/channel` a collection would move to when
// one of the two structural axes is approved for it.
//
// Both halves are needed and only one is being approved, so the other comes
// from where the collection sits TODAY — the point the server holds because a
// push reconciled it (store.Collection.Context), which is the same index the
// context-profiles board is built from. Approving a channel for a collection
// that has no product yet is refused rather than guessed: `channel:` cannot
// express a channel alone, and inventing a product would put the collection
// somewhere nobody chose.
func (s *Server) channelRefFor(ctx context.Context, projectID, collection, axis, value string) (string, error) {
	at, err := s.collectionPoint(ctx, projectID, collection)
	if err != nil {
		return "", err
	}
	product, channel := at[project.ProductAxis], at[project.ChannelAxis]
	switch axis {
	case project.ProductAxis:
		product = value
	case project.ChannelAxis:
		channel = value
	}
	if product == "" {
		return "", refusal.Newf("collection %q sits at no product, and a channel is a surface OF a product: approve the product for it first", collection)
	}
	if channel == "" {
		// A product with no channel is a coherent point — the collection sits
		// at the product's default surface — but `channel:` has no spelling for
		// it, so the axis is written with the collection's own name as the
		// surface it ships on. It is the one name that is already the person's.
		channel = collection
	}
	return product + "/" + channel, nil
}

// collectionPoint reads where a named collection currently sits, across the
// project's streams. A collection the venue does not hold is refused: a recipe
// change naming one would not apply, and finding that out on someone's laptop
// days later is the failure this check exists to move forward.
func (s *Server) collectionPoint(ctx context.Context, projectID, collection string) (map[string]string, error) {
	if s.ContentStore == nil {
		return nil, refusal.New("collections are not readable here, so the point cannot be resolved")
	}
	streams := []string{"main"}
	list, err := s.ContentStore.ListStreams(ctx, projectID, false)
	if err != nil {
		return nil, fmt.Errorf("list the project's streams: %w", err)
	}
	for _, st := range list {
		if st != nil && st.Name != "" && st.Name != "main" {
			streams = append(streams, st.Name)
		}
	}
	var known []string
	for _, stream := range streams {
		cols, err := s.ContentStore.ListCollections(ctx, projectID, stream)
		if err != nil {
			return nil, fmt.Errorf("list the collections of stream %s: %w", stream, err)
		}
		for _, col := range cols {
			if col == nil || col.Name == "" {
				continue
			}
			if col.Name == collection {
				return col.Context, nil
			}
			known = append(known, col.Name)
		}
	}
	sort.Strings(known)
	if len(known) == 0 {
		return nil, refusal.New("this project declares no collections yet: push one before placing it")
	}
	return nil, refusal.Newf("no collection named %q (declared: %s)", collection, strings.Join(slices.Compact(known), ", "))
}

// recipeChangeActor is the signed-in user recorded on a proposal, so a recipe
// line that lands in someone's working tree names who decided it.
func recipeChangeActor(c *echo.Context) string {
	actor, _ := c.Get("user_id").(string)
	return actor
}

// HandleListPendingRecipeChanges answers what a project's working tree has not
// yet taken. The pull reads this, applies each through the same setRecipeField
// the local fix loop uses, and marks them applied.
func (s *Server) HandleListPendingRecipeChanges(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.RecipeChangeStore == nil {
		return c.JSON(http.StatusOK, []*bstore.PendingRecipeChange{})
	}
	changes, err := s.pendingRecipeChanges(c.Request().Context(), c.Param("id"))
	if err != nil {
		return serverErr(c, err)
	}
	return c.JSON(http.StatusOK, changes)
}

// pendingRecipeChanges lists the changes that wait for a working tree of the
// project. Once a push has written the project's governance, a change to a
// setting the recipe owns is in force from the moment it is made. One the
// project no longer runs by has then been followed by a push whose kapi.yaml
// says otherwise, and it is left out: a pull that wrote it would undo what
// that push decided.
func (s *Server) pendingRecipeChanges(ctx context.Context, projectID string) ([]*bstore.PendingRecipeChange, error) {
	changes, err := s.RecipeChangeStore.PendingRecipeChanges(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("list pending kapi.yaml changes: %w", err)
	}
	out := []*bstore.PendingRecipeChange{}
	if len(changes) == 0 || s.ContentStore == nil {
		return append(out, changes...), nil
	}
	owner, err := s.projectSettingsOwner(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("read who owns the project's settings: %w", err)
	}
	if owner != venue.ContextOwnerRecipe {
		return append(out, changes...), nil
	}
	proj, err := s.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("read the project: %w", err)
	}
	for _, ch := range changes {
		var inForce any
		switch ch.Path {
		case recipePathTargetLanguages:
			inForce = append([]model.LocaleID{}, proj.TargetLanguages...)
		case recipePathConverge:
			inForce = platstore.NormalizeConvergePolicy(proj.ConvergePolicy)
		default:
			out = append(out, ch)
			continue
		}
		value, err := json.Marshal(inForce)
		if err != nil {
			return nil, fmt.Errorf("encode %s: %w", ch.Path, err)
		}
		if bytes.Equal(value, ch.Value) {
			out = append(out, ch)
		}
	}
	return out, nil
}

// HandleMarkRecipeChangeApplied settles one of the path project's changes once
// a working tree has taken it. Marking an already-applied change is a no-op: a
// retried pull must converge rather than fail. A change of another project is
// 404.
func (s *Server) HandleMarkRecipeChangeApplied(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermManageVoice); err != nil {
		return err
	}
	if s.RecipeChangeStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "kapi.yaml changes not configured"})
	}
	err := s.RecipeChangeStore.MarkRecipeChangeApplied(c.Request().Context(), projectParam(c), c.Param("changeID"))
	if errors.Is(err, bstore.ErrRecipeChangeNotFound) {
		return apiErr(c, http.StatusNotFound, "kapi.yaml change not found")
	}
	if err != nil {
		return serverErr(c, fmt.Errorf("mark kapi.yaml change applied: %w", err))
	}
	return c.NoContent(http.StatusNoContent)
}
