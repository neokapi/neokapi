package commands

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/config"
	"github.com/neokapi/neokapi/host/venue/project"
)

// identityLookupTimeout bounds the one request AdoptServerIdentity makes, so a
// server that does not answer delays a command by no more than this.
const identityLookupTimeout = 10 * time.Second

// AdoptServerIdentity gives a recipe with no id: the context key of the server
// project its server: block names, the way `kapi init --server` does when it
// connects a checkout. A project created in the web app or over the API has a
// key of its own, and its context log holds operations under that key, so a
// checkout that records its context under its name cannot read that log.
//
// It runs before the command opens the checkout's stores, because the
// checkout is bound to its key when it opens. It changes nothing for a recipe
// that has an id, for a server URL that names no workspace project, for an
// unclaimed project, when no one is signed in, and when the server cannot be
// asked: a push then reports the context it could not read, with what to set.
// A recipe that took the key is reported to out.
func AdoptServerIdentity(ctx context.Context, out io.Writer, recipePath string) error {
	proj, err := project.Load(recipePath)
	if err != nil {
		return nil // the command's own load reports the recipe
	}
	server := proj.Recipe.Server
	if proj.Recipe.ID != "" || server.Workspace() == "" || server.ProjectID() == "" {
		return nil
	}
	if project.LoadSyncCache(proj.Layout).ClaimToken != "" {
		return nil
	}
	auth, err := config.LoadAuth()
	if err != nil || auth == nil || auth.AccessToken == "" {
		return nil
	}
	lookup, cancel := context.WithTimeout(ctx, identityLookupTimeout)
	defer cancel()
	id, err := client.ProjectContextKey(lookup, server.ServerURL(), auth.AccessToken, server.Workspace(), server.ProjectID())
	if err != nil || !strings.HasPrefix(id.ContextKey, coreproj.IDPrefix) {
		return nil
	}
	a := &host.App{}
	defer a.Shutdown()
	adopted, err := a.AdoptProjectID(ctx, proj.RecipePath(), id.ContextKey)
	if err != nil {
		return fmt.Errorf("take the identity of server project %s: %w", server.ProjectID(), err)
	}
	if adopted.Written && out != nil {
		fmt.Fprintf(out, "Wrote id: %s to %s, the key the server project records its context under.\n",
			adopted.ID, proj.RecipePath())
		if adopted.Stranded != "" {
			fmt.Fprintf(out, "The context recorded here under %s stays on this machine; the project continues from the server's log.\n",
				adopted.Stranded)
		}
	}
	return nil
}
