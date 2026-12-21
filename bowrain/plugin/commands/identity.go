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
// unclaimed project, when the sign-in does not name the recipe's server
// (config.SignInFor), and when the server cannot be asked: a push then reports
// the context it could not read, with what to set. It reports whether it wrote
// the recipe, and says so to out.
//
// It writes the recipe, so only a command that sends to or reads from the
// server for the project calls it: never a plan, a dry run, a status, a
// listing or a pull from a published bundle.
func AdoptServerIdentity(ctx context.Context, out io.Writer, recipePath string) (bool, error) {
	proj, err := project.Load(recipePath)
	if err != nil {
		return false, nil // the command's own load reports the recipe
	}
	server := proj.Recipe.Server
	if proj.Recipe.ID != "" || server == nil || server.Workspace() == "" || server.ProjectID() == "" {
		return false, nil
	}
	if project.LoadSyncCache(proj.Layout).ClaimToken != "" {
		return false, nil
	}
	auth, serverURL, err := config.SignInFor(server.ServerURL())
	if err != nil {
		return false, nil
	}
	lookup, cancel := context.WithTimeout(ctx, identityLookupTimeout)
	defer cancel()
	id, err := client.ProjectContextKey(lookup, serverURL, auth.AccessToken, server.Workspace(), server.ProjectID())
	if err != nil || !strings.HasPrefix(id.ContextKey, coreproj.IDPrefix) {
		return false, nil
	}
	a := &host.App{}
	defer a.Shutdown()
	adopted, err := a.AdoptProjectID(ctx, proj.RecipePath(), id.ContextKey)
	if err != nil {
		return false, fmt.Errorf("take the identity of server project %s: %w", server.ProjectID(), err)
	}
	if adopted.Written && out != nil {
		fmt.Fprintf(out, "Wrote id: %s to %s, the key the server project records its context under.\n",
			adopted.ID, proj.RecipePath())
		if adopted.Stranded != "" {
			fmt.Fprintf(out, "The context recorded here under %s stays on this machine; the project continues from the server's log.\n",
				adopted.Stranded)
		}
	}
	return adopted.Written, nil
}
