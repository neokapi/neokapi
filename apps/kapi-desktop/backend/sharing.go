package backend

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/output"
	"github.com/neokapi/neokapi/host/venue/config"
	"github.com/neokapi/neokapi/host/venue/schema"
)

// Where a project's context reaches.
//
// The context lives in this machine account's workspace, which every clone and
// worktree of the project on this machine reads. A `server:` block connects
// the project to a server, which then keeps the context, and `kapi pull`,
// `push` and `up` exchange it. The Share page reads both here.

// sharingTimeout caps one read of a project's sharing, and syncTimeout one
// sync, which reaches a remote and may wait on the network.
const (
	sharingTimeout = 15 * time.Second
	syncTimeout    = 2 * time.Minute
)

// errNoCheckout refuses a sync, or a read of the checkout's state, in a tab
// with no recipe.
var errNoCheckout = errors.New("this tab has the project's context and no checkout of it; open the project's folder to name where its context is shared")

// projectSharingAt reads where the project at recipe shares its context. A
// recipe that cannot be read reports the workspace alone, which is where its
// context stays until the recipe is fixed.
func (a *App) projectSharingAt(ctx context.Context, recipe string, proj *project.KapiProject, workspaceDir string) *ProjectSharing {
	out := &ProjectSharing{Kind: project.ContextBackendLocal, From: "default", Workspace: workspaceDir}
	if recipe != "" {
		if info, err := host.ResolveContextBackend(recipe); err == nil {
			out.Kind, out.Location, out.From = info.Kind, info.Location, info.From
			if info.Kind != project.ContextBackendLocal {
				out.Status = a.hostEngine().ContextSyncStatus(ctx, filepath.Dir(recipe))
			}
		}
	}
	if proj != nil {
		if venue, ok := proj.Venue(); ok && venue.URL != "" {
			out.VenueURL = venue.URL
			out.VenueHost = venueHost(venue.URL)
		}
	}
	return out
}

// venueHost is the server host a project URL names, without its scheme.
func venueHost(url string) string {
	server := schema.ParseProjectURL(url).ServerURL
	if i := strings.Index(server, "://"); i >= 0 {
		server = server[i+3:]
	}
	return server
}

// signedInTo reports whether the stored sign-in names the server a project
// URL is on, and who it signs in.
func signedInTo(projectURL string) (bool, string) {
	server, user, ok := config.StoredSignIn()
	if !ok || server == "" || server != config.NormalizeServerURL(schema.ParseProjectURL(projectURL).ServerURL) {
		return false, ""
	}
	if user.Name != "" {
		return true, user.Name
	}
	return true, user.Email
}

// workspaceLocation is the workspace directory on this machine.
func (a *App) workspaceLocation(ctx context.Context) (string, error) {
	ws, err := a.hostEngine().Workspace(ctx)
	if err != nil {
		return "", err
	}
	return ws.Describe().Location, nil
}

// ShareView is the Share page: the place a project's rules are shared
// through and how far apart this machine and that place were at the last
// sync. Sharing.Kind is local while the rules stay on this machine, and
// server once the recipe connects the project to a server.
type ShareView struct {
	Sharing *ProjectSharing `json:"sharing"`
	// Rules counts the rules in force at the project's own point, the count
	// the Overview shows. Nil when they could not be counted.
	Rules *int `json:"rules,omitempty"`
	// VenuePlugin reports whether an installed plugin serves a project on a
	// server, which connecting a project to one needs.
	VenuePlugin bool `json:"bowrain_plugin"`
	// SignedIn reports whether a sign-in on this Mac names the server the
	// recipe connects to, read without the keychain. SignedInAs is the name,
	// or else the email, that sign-in carries.
	SignedIn   bool   `json:"signed_in,omitempty"`
	SignedInAs string `json:"signed_in_as,omitempty"`
	// Error is what reading the recipe reported, such as a `context:` block
	// the recipe no longer takes. The page then shows the rules on this
	// machine, where the context stays until the recipe is fixed.
	Error string `json:"error,omitempty"`
}

// ShareView reads the Share page for a tab from the recipe and the last
// sync, without reaching the server. A tab holding the context alone shows
// it on this machine, since sharing is named in a recipe and that tab has
// none.
func (a *App) ShareView(tabID string) (*ShareView, error) {
	op := a.getOpenProject(tabID)
	if op == nil {
		return nil, fmt.Errorf("project tab %q not found", tabID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), sharingTimeout)
	defer cancel()
	location, err := a.workspaceLocation(ctx)
	if err != nil {
		return nil, err
	}
	a.mu.RLock()
	path := op.Path
	a.mu.RUnlock()
	out := &ShareView{
		Sharing: &ProjectSharing{Kind: project.ContextBackendLocal, From: "default", Workspace: location},
	}
	if op.contextOnly || path == "" {
		return out, nil
	}
	out.VenuePlugin = a.hostEngine().ServesServer()
	recipe := path
	info, err := host.ResolveContextBackend(recipe)
	if err != nil {
		out.Error = err.Error()
		return out, nil
	}
	out.Sharing.Kind, out.Sharing.Location, out.Sharing.From = info.Kind, info.Location, info.From
	if info.Kind != project.ContextBackendLocal {
		out.Sharing.Status = a.hostEngine().ContextSyncStatus(ctx, filepath.Dir(recipe))
		out.Sharing.VenueURL = info.Location
		out.Sharing.VenueHost = venueHost(info.Location)
		out.SignedIn, out.SignedInAs = signedInTo(info.Location)
	}
	if n, err := a.mapRuleCount(ctx, op); err == nil {
		out.Rules = &n
	} else {
		a.logger.Printf("count the rules of %s: %v", path, err)
	}
	return out, nil
}

// SyncProjectContext pulls what other machines shared through the Bowrain
// project a tab's recipe connects to, and pushes what this machine recorded:
// the sync `kapi context sync` runs. A place that cannot be reached returns
// the host's error as it is, with nothing changed here.
func (a *App) SyncProjectContext(tabID string) (*host.ContextSyncResult, error) {
	a.actionUsed("sync_context")
	op := a.getOpenProject(tabID)
	if op == nil {
		return nil, fmt.Errorf("project tab %q not found", tabID)
	}
	a.mu.RLock()
	path := op.Path
	a.mu.RUnlock()
	if op.contextOnly || path == "" {
		return nil, errNoCheckout
	}
	ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
	defer cancel()
	res, err := a.hostEngine().SyncProjectContext(ctx, host.ContextSyncRequest{Project: path})
	if err != nil {
		return nil, output.ErrorWithItsReport(err)
	}
	if syncMoved(res) {
		a.emitEvent("workspace:changed", nil)
	}
	return &res, nil
}

// syncMoved reports a sync that merged or pushed something, which changes
// what the home lists: the merged operations, and how far apart this machine
// and the place are.
func syncMoved(res host.ContextSyncResult) bool {
	return (res.Pull != nil && res.Pull.Merged > 0) || (res.Push != nil && res.Push.Pushed > 0)
}

// checkoutRecipe is the recipe path of a tab with a checkout.
func (a *App) checkoutRecipe(tabID string) (string, error) {
	op := a.getOpenProject(tabID)
	if op == nil {
		return "", fmt.Errorf("project tab %q not found", tabID)
	}
	a.mu.RLock()
	path, contextOnly := op.Path, op.contextOnly
	a.mu.RUnlock()
	if contextOnly || path == "" {
		return "", errNoCheckout
	}
	return path, nil
}
