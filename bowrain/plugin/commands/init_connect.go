package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	clivenue "github.com/neokapi/neokapi/cli/venue"

	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/config"
	"github.com/neokapi/neokapi/host/venue/project"
	"github.com/spf13/cobra"
)

// init-connect is the bowrain contribution to the built-in `kapi init` command
// (manifest capabilities.command_contributions). `kapi init` scaffolds the
// recipe + state dir; when --server is given it then dispatches this handler to
// connect the project to a Bowrain server. It is idempotent: a project that
// already declares a server: block keeps it, so re-running `kapi init` on a
// connected project only adopts the project's identity when the recipe does
// not answer to it yet.
//
// Connecting adopts the project's identity. The venue records a project's
// context under a key it holds from the moment the project exists, so the
// checkout writes that key into the recipe as its `id:` and pulls the
// project's log, rather than keeping an id of its own beside it.
//
// It is hidden from the user-facing command surface: users run `kapi init`,
// not `kapi init-connect`.

var (
	connectServer    string
	connectAnonymous bool
	connectProjectID string
	connectEmail     string
	connectWorkspace string
)

var initConnectCmd = &cobra.Command{
	Use:          "init-connect",
	Short:        "Connect an existing kapi project to a Bowrain server",
	Hidden:       true,
	SilenceUsage: true,
	RunE:         runInitConnect,
}

// venueProject is what the recipe tells a venue about itself when it
// connects: its own id when it has one, the key it records its context under,
// the name it goes by, and its languages. The venue keeps the id and the key,
// so the project is named the same way locally and there, and a second clone
// connecting with the same id is answered with the project the venue already
// holds. A recipe with no id sends none and the venue mints one; a recipe with
// neither an id nor a name sends no key, and the checkout adopts the one the
// venue mints.
func venueProject(recipe *project.Recipe, name string) client.NewProject {
	var targets []string
	for _, t := range recipe.Defaults.TargetLanguages {
		targets = append(targets, string(t))
	}
	key := recipe.Identity()
	if workspace.IsCheckoutKey(workspace.ProjectKey(key)) {
		key = ""
	}
	return client.NewProject{
		ID:            recipe.ID,
		ContextKey:    key,
		Name:          name,
		SourceLocale:  string(recipe.Defaults.SourceLanguage),
		TargetLocales: targets,
	}
}

func runInitConnect(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	out := cmd.OutOrStdout()

	// `kapi init` runs us in the project directory (KAPI_PROJECT_DIR); fall back
	// to cwd when invoked directly.
	startDir := os.Getenv("KAPI_PROJECT_DIR")
	if startDir == "" {
		startDir, _ = os.Getwd()
	}

	proj, err := project.Load(startDir)
	if err != nil {
		return fmt.Errorf("no kapi project found (run `kapi init` first): %w", err)
	}
	recipe := proj.Recipe

	// Already connected: the server block stays. A recipe that does not yet
	// answer to the project's identity adopts it.
	if recipe.HasServer() {
		fmt.Fprintf(out, "Already connected to %s\n", recipe.Server.ServerURL())
		auth, err := config.LoadAuth()
		if err != nil || auth == nil || auth.AccessToken == "" || recipe.Server.ProjectID() == "" {
			return nil
		}
		id, err := client.ProjectContextKey(ctx, recipe.Server.ServerURL(), auth.AccessToken, recipe.Server.Workspace(), recipe.Server.ProjectID())
		if err != nil {
			return fmt.Errorf("read the identity of project %s: %w", recipe.Server.ProjectID(), err)
		}
		return adoptIdentity(ctx, out, proj.RecipePath(), proj.Root, id.ContextKey)
	}

	serverURL := clivenue.ResolveServerURLOrDefault(connectServer)

	if recipe.Defaults.SourceLanguage == "" {
		recipe.Defaults.SourceLanguage = "en"
	}
	projectName := recipe.Name
	if projectName == "" {
		projectName = filepath.Base(proj.Root)
	}
	venueProj := venueProject(recipe, projectName)

	// key is the context key of the project the checkout connects to.
	var key string
	switch {
	case connectProjectID != "":
		// Attach to an existing server project by ID. Its identity is read
		// first, so the checkout adopts it rather than keeping its own.
		auth, err := config.LoadAuth()
		if err != nil || auth == nil || auth.AccessToken == "" {
			return fmt.Errorf("not signed in; run `kapi auth login --server %s` to connect to project %s", serverURL, connectProjectID)
		}
		id, err := client.ProjectContextKey(ctx, serverURL, auth.AccessToken, connectWorkspace, connectProjectID)
		if err != nil {
			return fmt.Errorf("read the identity of project %s: %w", connectProjectID, err)
		}
		key = id.ContextKey
		setServerURL(recipe, project.FormatProjectURL(serverURL, id.WorkspaceSlug, connectProjectID))
		fmt.Fprintf(out, "Linked to existing project %s on %s\n", connectProjectID, serverURL)

	case connectAnonymous:
		fmt.Fprintf(out, "Creating project on %s...\n", serverURL)
		created, err := client.CreateAnonymousProject(ctx, serverURL, venueProj, connectEmail)
		if err != nil {
			return fmt.Errorf("create anonymous project on %s: %w", serverURL, err)
		}
		key = created.ContextKey
		setServerURL(recipe, project.FormatProjectURL(serverURL, "", created.ID))
		if err := project.UpdateSyncCache(ctx, proj.Layout, func(c *project.SyncCache) {
			c.StoreClaimToken(serverURL, created.ID, created.ClaimToken)
		}); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not save claim token: %v\n", err)
		}
		fmt.Fprintf(out, "Connected to %s\n  project: %s\n  claim:   %s/claim/%s\n",
			serverURL, created.ID, strings.TrimRight(serverURL, "/"), created.ClaimToken)

	default:
		// Authenticated: requires an existing login for this server.
		auth, err := config.LoadAuth()
		if err != nil || auth == nil || auth.AccessToken == "" {
			return fmt.Errorf("not signed in; run `kapi auth login --server %s`, or pass --anonymous", serverURL)
		}
		// Target the explicit --server / BOWRAIN_SERVER_URL; fall back to the
		// server recorded at login. Under BOWRAIN_AUTH_TOKEN (CI/non-interactive)
		// auth.ServerURL is empty, so using it here posted to an empty URL.
		targetServer := serverURL
		if targetServer == "" {
			targetServer = auth.ServerURL
		}
		if targetServer == "" {
			return errors.New("server URL not configured. Pass --server or set BOWRAIN_SERVER_URL")
		}
		fmt.Fprintf(out, "Creating project on %s...\n", targetServer)
		// connectWorkspace ("" → resolve the account's workspace; non-empty →
		// create under that workspace, for users who belong to several).
		created, err := client.CreateAuthenticatedProject(ctx, targetServer, auth.AccessToken, venueProj, connectWorkspace)
		if err != nil {
			return fmt.Errorf("create project: %w", err)
		}
		key = created.ContextKey
		setServerURL(recipe, project.FormatProjectURL(targetServer, created.WorkspaceSlug, created.ID))
		fmt.Fprintf(out, "Connected to %s (workspace %s, project %s)\n", targetServer, created.WorkspaceSlug, created.ID)
	}

	// Persist the server: block into the existing recipe.
	if err := recipe.Save(proj.RecipePath()); err != nil {
		return fmt.Errorf("save recipe: %w", err)
	}
	return adoptIdentity(ctx, out, proj.RecipePath(), proj.Root, key)
}

// adoptIdentity writes the context key of the project the checkout connected
// to into the recipe (host.AdoptProjectID) and pulls the project's log. A
// venue that holds no key for the project yet changes nothing: the checkout's
// first push binds its own.
func adoptIdentity(ctx context.Context, out io.Writer, recipePath, root, key string) error {
	if key == "" {
		return nil
	}
	a := &host.App{}
	defer a.Shutdown()
	adopted, err := a.AdoptProjectID(ctx, recipePath, key)
	if err != nil {
		return err
	}
	if adopted.Written {
		fmt.Fprintf(out, "  id:      %s (the project's identity, written to the recipe)\n", adopted.ID)
	}
	if adopted.Stranded != "" {
		fmt.Fprintf(out, "  The context recorded here under %s stays on this machine; the project continues from its own log.\n", adopted.Stranded)
	}
	pulled, err := a.PullProjectContext(ctx, root)
	if err != nil {
		return fmt.Errorf("pull the project's context: %w", err)
	}
	fmt.Fprintf(out, "  context: pulled %d operations\n", pulled.Merged)
	return nil
}

func init() {
	initConnectCmd.Flags().StringVar(&connectServer, "server", "", "Bowrain server URL")
	initConnectCmd.Flags().BoolVar(&connectAnonymous, "anonymous", false, "Create the project without signing in")
	initConnectCmd.Flags().StringVar(&connectProjectID, "project", "", "Attach to an existing server project by ID")
	initConnectCmd.Flags().StringVar(&connectEmail, "email", "", "Email a link to claim an anonymous project")
	initConnectCmd.Flags().StringVar(&connectWorkspace, "workspace", "", "Create the project in this workspace (slug); defaults to your only/first workspace")
	cli.RegisterCommandFactory(func(parent *cobra.Command, _ *cli.App) { parent.AddCommand(initConnectCmd) })
}
