package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	clivenue "github.com/neokapi/neokapi/cli/venue"
	"github.com/neokapi/neokapi/host"

	"github.com/charmbracelet/huh"
	"github.com/neokapi/neokapi/bowrain/plugin/commands/output"
	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/preset"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host/skills"
	"github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/config"
	"github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/host/venue/schema"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var (
	initServerURL   string
	initProjectID   string
	initProjectName string
	initSource      string
	initTargets     string
	initAnonymous   bool
	initEmail       string
	initPreset      string
)

var initCmd = &cobra.Command{
	Use:   "init",
	Short: "Set up a new project",
	Long: `Set up a new bowrain project in the current directory.

Creates a kapi.yaml with collections proposed from the files in the
tree, the same way 'kapi init' does, and wires the project for the coding
agents that work in it: an MCP entry that starts 'kapi mcp' and one short
skill. kapi keeps a cache for this checkout in .kapi/, ignored by version
control and safe to delete.

In interactive mode (default when stdin is a terminal), presents a guided setup
wizard. Use flags for non-interactive CI/CD usage.

The server URL is determined from (first match wins):
  1. --server flag
  2. KAPI_SERVER_URL environment variable / server.url in ~/.config/kapi-server/kapi-server.yaml
  3. Existing auth state (from kapi auth login)
  4. The hosted service (https://app.bowrain.cloud), used only when init
     contacts a server (sign-in, --anonymous, --email, --project); a plain
     init with nothing configured writes a kapi.yaml with no server: block

Use --anonymous to create a project without signing in.
Use --email to create a project and email a link to claim it.`,
	RunE: runInit,
}

func runInit(cmd *cobra.Command, args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get current directory: %w", err)
	}

	// Fail fast if a recipe already exists in cwd, before any server calls or
	// prompts. A `.kapi/` without one is a leftover cache and is no reason to
	// refuse.
	if existing, err := existingRecipePath(cwd); err == nil && existing != "" {
		return fmt.Errorf("kapi.yaml already exists at %s", existing)
	}

	var result *output.InitOutput

	// Non-interactive: flags provided or stdin is not a TTY.
	if initAnonymous || initEmail != "" || initServerURL != "" || initProjectID != "" || !isTTY() {
		result, err = runInitNonInteractive(cmd.Context(), cwd)
	} else {
		result, err = runInitInteractive(cmd, cwd)
	}
	if err != nil {
		return err
	}

	return output.Print(cmd, *result)
}

func isTTY() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// existingRecipePath returns the path of a kapi.yaml recipe already present
// in dir, or "" if none. An error is returned only on read failures.
func existingRecipePath(dir string) (string, error) {
	p := filepath.Join(dir, coreproj.RecipeFileName)
	if _, err := os.Stat(p); err == nil {
		return p, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	return "", nil
}

// resolveServerURL resolves the server URL using the init --server flag as the
// explicit override, then falling back to the shared resolution chain.
func resolveServerURL() string {
	return clivenue.ResolveServerURLFrom(initServerURL)
}

// parseTargetLocales splits a comma-separated locale string into a slice.
func parseTargetLocales(s string) []model.LocaleID {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	locales := make([]model.LocaleID, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			locales = append(locales, model.LocaleID(p))
		}
	}
	return locales
}

// newRecipeFromFlags builds a default recipe with source/target from CLI flags.
func newRecipeFromFlags(sourceLocale string) *project.Recipe {
	r := &project.Recipe{
		Version: coreproj.CurrentVersion,
	}
	switch {
	case sourceLocale != "":
		r.Defaults.SourceLanguage = model.LocaleID(sourceLocale)
	case initSource != "":
		r.Defaults.SourceLanguage = model.LocaleID(initSource)
	}
	if initTargets != "" {
		r.Defaults.TargetLanguages = parseTargetLocales(initTargets)
	}
	// Every project is born with a stable identity, as `kapi init` scaffolds
	// one, so what it records and the venue it connects to are keyed on the
	// id rather than on a name the user is free to edit.
	r.ID = coreproj.NewID()
	return r
}

// setServerURL sets the server URL on a recipe, allocating ServerSpec when
// needed, and declares the bowrain plugin dependency. An empty url leaves
// Server unset.
func setServerURL(r *project.Recipe, url string) {
	if url == "" {
		return
	}
	if r.Server == nil {
		r.Server = &project.ServerSpec{}
	}
	r.Server.URL = url
	requireBowrain(r)
}

// requireBowrain declares the bowrain plugin dependency on a recipe that carries
// a server: block. The framework treats server: as an inert Extras key unless
// the bowrain extension is registered; declaring the requirement makes a plain
// kapi binary refuse to load the recipe with an actionable error instead of
// silently ignoring the server connection. Idempotent; gates on presence of the
// bowrain extension (any version).
func requireBowrain(r *project.Recipe) {
	if r.Requires == nil {
		r.Requires = coreproj.RequiresMap{}
	}
	if _, ok := r.Requires[schema.Group]; !ok {
		r.Requires[schema.Group] = "*"
	}
}

func runInitNonInteractive(ctx context.Context, cwd string) (*output.InitOutput, error) {
	recipe := newRecipeFromFlags("")

	// If --project is specified, use it directly (requires auth).
	if initProjectID != "" {
		auth, serverURL, err := initSignIn(clivenue.ResolveServerURLOrDefault(initServerURL))
		if err != nil {
			return nil, err
		}
		// The project exists, so it has its identity already: the recipe
		// takes it rather than the id a new recipe is minted with.
		id, err := client.ProjectContextKey(ctx, serverURL, auth.AccessToken, "", initProjectID)
		if err != nil {
			return nil, fmt.Errorf("read the identity of project %s: %w", initProjectID, err)
		}
		switch {
		case strings.HasPrefix(id.ContextKey, coreproj.IDPrefix):
			recipe.ID = id.ContextKey
		case id.ContextKey != "":
			// Keyed by a recipe's name, before recipes carried ids.
			recipe.ID, recipe.Name = "", id.ContextKey
		}
		setServerURL(recipe, project.FormatProjectURL(serverURL, id.WorkspaceSlug, initProjectID))
		fmt.Printf("Connecting to Bowrain Server: %s\n", serverURL)
		fmt.Printf("Project ID: %s\n", initProjectID)
		out, err := finishInit(ctx, cwd, recipe)
		if err != nil || id.ContextKey == "" {
			return out, err
		}
		a := &host.App{}
		defer a.Shutdown()
		if _, err := a.PullProjectContext(ctx, cwd); err != nil {
			return nil, fmt.Errorf("pull the project's context: %w", err)
		}
		return out, nil
	}

	// Anonymous mode: --anonymous or --email.
	if initAnonymous || initEmail != "" {
		serverURL := clivenue.ResolveServerURLOrDefault(initServerURL)
		projectName := initProjectName
		if projectName == "" {
			projectName = filepath.Base(cwd)
		}
		return runInitAnonymous(ctx, cwd, recipe, serverURL, projectName, initEmail)
	}

	// Default non-interactive: use auth if available, otherwise set server URL if provided.
	// A named server takes the sign-in made for it, and refuses another
	// server's; with none named, the sign-in's own server is the one.
	serverURL := resolveServerURL()
	var auth *config.StoredAuth
	var err error
	if serverURL != "" {
		auth, serverURL, err = initSignIn(serverURL)
	} else if auth, err = config.LoadAuth(); err == nil {
		serverURL = auth.ServerURL
	} else {
		err = errInitNotSignedIn
	}
	if errors.Is(err, errInitNotSignedIn) {
		// No auth available: set server URL in the recipe if provided, so
		// the project is pre-configured for later auth + push.
		if serverURL != "" {
			setServerURL(recipe, project.FormatProjectURL(serverURL, "", ""))
		}
		return finishInit(ctx, cwd, recipe)
	}
	if err != nil {
		return nil, err
	}

	// Authenticated: create project on server (defaults to personal workspace).
	projectName := initProjectName
	if projectName == "" {
		projectName = filepath.Base(cwd)
	}
	return runInitCreateAuthenticated(ctx, cwd, recipe, auth, serverURL, "", projectName)
}

// errInitNotSignedIn is initSignIn's answer when no sign-in is stored.
var errInitNotSignedIn = errors.New("not authenticated with server (run: kapi auth login)")

// initSignIn is the sign-in for server (config.SignInFor) and the server's
// normalised URL. A sign-in made for another server is refused, naming
// both, before any request.
func initSignIn(server string) (*config.StoredAuth, string, error) {
	auth, normalized, err := config.SignInFor(server)
	switch {
	case errors.Is(err, config.ErrNotSignedIn):
		return nil, "", errInitNotSignedIn
	case errors.Is(err, config.ErrNoSignInForServer):
		other := "another server"
		if stored, lerr := config.LoadAuth(); lerr == nil {
			other = config.NormalizeServerURL(stored.ServerURL)
		}
		return nil, "", fmt.Errorf("authenticated with different server (%s), please login to %s first", other, config.NormalizeServerURL(server))
	case err != nil:
		return nil, "", err
	}
	return auth, normalized, nil
}

func runInitInteractive(cmd *cobra.Command, cwd string) (*output.InitOutput, error) {
	ctx := cmd.Context()

	// Check if already logged in. The wizard's server-touching choices
	// (sign in, email claim, anonymous) target the hosted service unless a
	// server is configured; "Local only" ignores it.
	stored, authErr := config.LoadAuth()
	serverURL := clivenue.ResolveServerURLOrDefault(initServerURL)

	if authErr == nil && stored.ServerURL != "" {
		// Already logged in: select workspace first, then project details.
		wsSlug, err := selectWorkspace(ctx, stored.ServerURL, stored.AccessToken)
		if err != nil {
			return nil, err
		}

		dirName := filepath.Base(cwd)
		var projectName, sourceLocale string

		err = huh.NewForm(
			huh.NewGroup(
				huh.NewNote().Title(fmt.Sprintf("Bowrain: %s (signed in as %s)", stored.ServerURL, stored.User.Email)),
				huh.NewInput().
					Title("Project name").
					Value(&projectName).
					Placeholder(dirName),
			),
			huh.NewGroup(
				localeInput("Source locale", &sourceLocale),
			),
		).Run()
		if err != nil {
			return nil, err
		}

		if projectName == "" {
			projectName = dirName
		}

		recipe := newRecipeFromFlags(sourceLocale)
		return runInitCreateAuthenticated(ctx, cwd, recipe, stored, stored.ServerURL, wsSlug, projectName)
	}

	// Not logged in: show menu.
	options := []huh.Option[string]{
		huh.NewOption(fmt.Sprintf("Sign in to Bowrain (%s)", serverURL), "signin"),
		huh.NewOption("Email me a claim link", "email"),
		huh.NewOption("Continue without signing in", "anonymous"),
		huh.NewOption("Local only (no server)", "local"),
	}

	var choice string
	err := huh.NewForm(
		huh.NewGroup(
			huh.NewSelect[string]().
				Title("How would you like to set up your project?").
				Options(options...).
				Value(&choice),
		),
	).Run()
	if err != nil {
		return nil, err
	}

	switch choice {
	case "signin":
		return runInitSignIn(cmd, cwd, serverURL)
	case "email":
		return runInitEmailClaim(ctx, cwd, serverURL)
	case "anonymous":
		return runInitAnonymousInteractive(ctx, cwd, serverURL)
	case "local":
		return runInitLocal(ctx, cwd)
	default:
		return nil, fmt.Errorf("unexpected choice: %s", choice)
	}
}

// runInitSignIn performs the device auth flow, then creates the project.
func runInitSignIn(cmd *cobra.Command, cwd, serverURL string) (*output.InitOutput, error) {
	stored, err := performLogin(cmd, serverURL)
	if err != nil {
		return nil, err
	}

	// Select workspace first, then project details.
	wsSlug, err := selectWorkspace(cmd.Context(), stored.ServerURL, stored.AccessToken)
	if err != nil {
		return nil, err
	}

	dirName := filepath.Base(cwd)
	var projectName, sourceLocale string

	err = huh.NewForm(
		huh.NewGroup(
			huh.NewInput().
				Title("Project name").
				Value(&projectName).
				Placeholder(dirName),
		),
		huh.NewGroup(
			localeInput("Source locale", &sourceLocale),
		),
	).Run()
	if err != nil {
		return nil, err
	}

	if projectName == "" {
		projectName = dirName
	}

	recipe := newRecipeFromFlags(sourceLocale)
	return runInitCreateAuthenticated(cmd.Context(), cwd, recipe, stored, stored.ServerURL, wsSlug, projectName)
}

// runInitEmailClaim creates an anonymous project and sends the claim email.
func runInitEmailClaim(ctx context.Context, cwd, serverURL string) (*output.InitOutput, error) {
	dirName := filepath.Base(cwd)
	var projectName, sourceLocale, email string

	err := huh.NewForm(
		huh.NewGroup(
			huh.NewInput().
				Title("Project name").
				Value(&projectName).
				Placeholder(dirName),
		),
		huh.NewGroup(
			localeInput("Source locale", &sourceLocale),
		),
		huh.NewGroup(
			huh.NewInput().
				Title("Your email address").
				Value(&email).
				Placeholder("you@example.com"),
		),
	).Run()
	if err != nil {
		return nil, err
	}

	if projectName == "" {
		projectName = dirName
	}
	if email == "" {
		return nil, errors.New("email address is required")
	}

	recipe := newRecipeFromFlags(sourceLocale)
	return runInitAnonymous(ctx, cwd, recipe, serverURL, projectName, email)
}

// runInitAnonymousInteractive creates an anonymous project (no email).
func runInitAnonymousInteractive(ctx context.Context, cwd, serverURL string) (*output.InitOutput, error) {
	dirName := filepath.Base(cwd)
	var projectName, sourceLocale string

	err := huh.NewForm(
		huh.NewGroup(
			huh.NewInput().
				Title("Project name").
				Value(&projectName).
				Placeholder(dirName),
		),
		huh.NewGroup(
			localeInput("Source locale", &sourceLocale),
		),
	).Run()
	if err != nil {
		return nil, err
	}

	if projectName == "" {
		projectName = dirName
	}

	recipe := newRecipeFromFlags(sourceLocale)
	return runInitAnonymous(ctx, cwd, recipe, serverURL, projectName, "")
}

func runInitLocal(ctx context.Context, cwd string) (*output.InitOutput, error) {
	dirName := filepath.Base(cwd)
	var projectName, sourceLocale string

	err := huh.NewForm(
		huh.NewGroup(
			huh.NewInput().
				Title("Project name").
				Value(&projectName).
				Placeholder(dirName),
		),
		huh.NewGroup(
			localeInput("Source locale", &sourceLocale),
		),
	).Run()
	if err != nil {
		return nil, err
	}

	if projectName == "" {
		projectName = dirName
	}

	_ = projectName // Project name is used only for server creation; local projects derive from directory.
	recipe := newRecipeFromFlags(sourceLocale)
	return finishInit(ctx, cwd, recipe)
}

// runInitAnonymous creates an anonymous project on the server.
// If email is non-empty, the server sends a claim email.
func runInitAnonymous(ctx context.Context, cwd string, recipe *project.Recipe, serverURL, projectName, email string) (*output.InitOutput, error) {
	if recipe.Defaults.SourceLanguage == "" {
		recipe.Defaults.SourceLanguage = "en"
	}

	fmt.Printf("Creating project on %s...\n", serverURL)

	created, err := client.CreateAnonymousProject(ctx, serverURL, venueProject(recipe, projectName), email)
	if err != nil {
		return nil, fmt.Errorf("create anonymous project: %w", err)
	}
	projectID, claimToken := created.ID, created.ClaimToken

	setServerURL(recipe, project.FormatProjectURL(serverURL, "", projectID))

	out, err := finishInit(ctx, cwd, recipe)
	if err != nil {
		return nil, err
	}

	// Store claim token in the sync cache (gitignored), not in the recipe.
	proj, err := project.Load(cwd)
	if err == nil {
		if saveErr := project.UpdateSyncCache(ctx, proj.Layout, func(c *project.SyncCache) {
			c.StoreClaimToken(serverURL, projectID, claimToken)
		}); saveErr != nil {
			fmt.Fprintf(os.Stderr, "Warning: could not save claim token to sync cache: %v\n", saveErr)
		}
	} else {
		fmt.Fprintf(os.Stderr, "Warning: could not load project to save claim token: %v\n", err)
	}

	out.ClaimURL = strings.TrimRight(serverURL, "/") + "/claim/" + claimToken
	if email != "" {
		out.ClaimEmail = email
	}

	return out, nil
}

// runInitCreateAuthenticated creates a project on the server using existing auth.
func runInitCreateAuthenticated(ctx context.Context, cwd string, recipe *project.Recipe, auth *config.StoredAuth, serverURL, workspace, projectName string) (*output.InitOutput, error) {
	if recipe.Defaults.SourceLanguage == "" {
		recipe.Defaults.SourceLanguage = "en"
	}

	fmt.Printf("Creating project on %s...\n", serverURL)

	created, err := client.CreateAuthenticatedProject(
		ctx, serverURL, auth.AccessToken, venueProject(recipe, projectName), workspace)
	if err != nil {
		return nil, fmt.Errorf("create project: %w", err)
	}

	setServerURL(recipe, project.FormatProjectURL(serverURL, created.WorkspaceSlug, created.ID))

	return finishInit(ctx, cwd, recipe)
}

// selectWorkspace prompts the user to pick a workspace if multiple are
// available. If only one workspace exists it is returned automatically.
func selectWorkspace(ctx context.Context, serverURL, token string) (string, error) {
	workspaces, err := client.ListWorkspaces(ctx, serverURL, token)
	if err != nil {
		// Non-fatal: server may not support workspaces yet.
		return "", nil
	}
	if len(workspaces) == 0 {
		return "", nil
	}

	options := make([]huh.Option[string], 0, len(workspaces)+1)
	for _, ws := range workspaces {
		label := ws.Name
		if ws.Type == "personal" {
			label += " (personal)"
		}
		options = append(options, huh.NewOption(label, ws.Slug))
	}
	options = append(options, huh.NewOption("Create new workspace", "_create_"))

	var selected string
	err = huh.NewForm(
		huh.NewGroup(
			huh.NewSelect[string]().
				Title("Which workspace?").
				Options(options...).
				Value(&selected),
		),
	).Run()
	if err != nil {
		return "", err
	}

	if selected == "_create_" {
		return createWorkspace(ctx, serverURL, token)
	}
	return selected, nil
}

// createWorkspace prompts for a workspace name, derives a slug, creates it
// on the server, and returns the new workspace's slug.
func createWorkspace(ctx context.Context, serverURL, token string) (string, error) {
	var name string
	err := huh.NewForm(
		huh.NewGroup(
			huh.NewInput().
				Title("Workspace name").
				Value(&name).
				Validate(func(s string) error {
					if strings.TrimSpace(s) == "" {
						return errors.New("name is required")
					}
					return nil
				}),
		),
	).Run()
	if err != nil {
		return "", err
	}

	slug := toSlug(name)

	fmt.Printf("Creating workspace %q (%s)...\n", name, slug)
	ws, err := client.CreateWorkspace(ctx, serverURL, token, name, slug)
	if err != nil {
		return "", fmt.Errorf("create workspace: %w", err)
	}
	fmt.Printf("Workspace created: %s\n", ws.Slug)
	return ws.Slug, nil
}

// toSlug converts a name to a URL-friendly slug.
func toSlug(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	// Replace non-alphanumeric runs with a single hyphen.
	var b strings.Builder
	prevHyphen := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevHyphen = false
		} else if !prevHyphen {
			b.WriteByte('-')
			prevHyphen = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// localeSelect returns a filterable huh.Select field populated with BCP-47
// well-known locales. English is pre-selected as the default.
func localeInput(title string, value *string) huh.Field {
	locales := locale.WellKnownLocales()
	options := make([]huh.Option[string], 0, len(locales))
	for _, l := range locales {
		label := fmt.Sprintf("%s (%s)", l.DisplayName, l.Code)
		options = append(options, huh.NewOption(label, l.Code))
	}

	*value = "en"

	return huh.NewSelect[string]().
		Title(title).
		Description("Type / to filter").
		Options(options...).
		Value(value).
		Height(5)
}

func finishInit(ctx context.Context, cwd string, recipe *project.Recipe) (*output.InitOutput, error) {
	// Apply framework preset if specified.
	if initPreset != "" {
		if err := applyFrameworkPreset(recipe, initPreset); err != nil {
			return nil, err
		}
	}

	if initProjectName != "" && recipe.Name == "" {
		recipe.Name = initProjectName
	}

	proposed, err := proposeCollections(ctx, cwd, recipe)
	if err != nil {
		return nil, err
	}

	proj, err := project.InitProject(ctx, cwd, recipe)
	if err != nil {
		return nil, fmt.Errorf("initialize project: %w", err)
	}

	out := &output.InitOutput{
		Root:      proj.Root,
		ConfigDir: proj.RecipePath(),
	}
	for _, p := range proposed {
		out.Collections = append(out.Collections, p.Path)
	}
	out.AgentFiles = wireAgents(cwd, recipe)

	if recipe.HasServer() {
		out.Server = recipe.Server.ServerURL()
		out.ProjectID = recipe.Server.ProjectID()
		out.Workspace = recipe.Server.Workspace()
	}

	return out, nil
}

// proposeCollections gives a recipe that has no collections the ones `kapi
// init` proposes from the files in the tree, and returns them.
func proposeCollections(ctx context.Context, cwd string, recipe *project.Recipe) ([]host.ProposedCollection, error) {
	if len(recipe.Collections) > 0 {
		return nil, nil
	}
	a := &host.App{}
	a.InitRegistries()
	source := string(recipe.Defaults.SourceLanguage)
	if source == "" {
		source = "en"
	}
	proposed, err := host.ProposeCollections(ctx, cwd, host.ProposeOptions{
		Formats:      a.FormatReg,
		SourceLocale: source,
		Targets:      len(recipe.Defaults.TargetLanguages) > 0,
	})
	if err != nil {
		return nil, fmt.Errorf("propose collections: %w", err)
	}
	for _, p := range proposed {
		recipe.Collections = append(recipe.Collections, coreproj.Collection{
			Path:   p.Path,
			Format: &coreproj.FormatSpec{Name: p.Format},
			Target: p.Target,
		})
	}
	for _, glob := range host.ProposedExcludes(proposed) {
		if !slices.Contains(recipe.Defaults.Exclude, glob) {
			recipe.Defaults.Exclude = append(recipe.Defaults.Exclude, glob)
		}
	}
	return proposed, nil
}

// wireAgents writes the same agent wiring `kapi init` writes and returns one
// line per file for the output. A file it cannot write is reported on stderr
// and does not undo the init.
func wireAgents(cwd string, recipe *project.Recipe) []string {
	var targets []string
	for _, t := range recipe.Defaults.TargetLanguages {
		targets = append(targets, string(t))
	}
	res, err := cli.WriteAgentWiring(cli.AgentWiringOptions{
		Root:    cwd,
		Hosts:   cli.DetectAgentHosts(cwd),
		Recipe:  coreproj.RecipeFileName,
		Skills:  skills.Wiring(),
		Retired: skills.Retired,
		Tools:   cli.MCPToolSets(targets),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: agent wiring: %v\n", err)
		return nil
	}
	var lines []string
	for _, f := range res.Files {
		lines = append(lines, fmt.Sprintf("%s %s (%s)", f.Kind, f.Path, f.Action))
		for _, note := range f.Notes {
			fmt.Fprintln(os.Stderr, note)
		}
	}
	return lines
}

func applyFrameworkPreset(recipe *project.Recipe, presetName string) error {
	reg := preset.NewPresetRegistry()
	preset.RegisterBuiltins(reg)

	fp := reg.GetFrameworkPreset(presetName)
	if fp == nil {
		available := reg.ListFrameworkPresets()
		names := make([]string, len(available))
		for i, p := range available {
			names[i] = p.Name
		}
		return fmt.Errorf("unknown framework preset %q (available: %s)", presetName, strings.Join(names, ", "))
	}

	recipe.Preset = presetName

	// Apply mappings as bare content entries on the recipe.
	for _, m := range fp.Mappings {
		entry := coreproj.Collection{
			Path:   m.Local,
			Target: m.TargetPath,
		}
		if m.Format != "" {
			entry.Format = &coreproj.FormatSpec{Name: m.Format}
		}
		recipe.Collections = append(recipe.Collections, entry)
	}

	// Apply exclude patterns.
	recipe.Defaults.Exclude = append(recipe.Defaults.Exclude, fp.Exclude...)

	// Apply format preset overrides as Defaults.Formats entries.
	if len(fp.FormatPresets) > 0 && recipe.Defaults.Formats == nil {
		recipe.Defaults.Formats = make(map[string]coreproj.FormatDefaults)
	}
	for format, cfg := range fp.FormatPresets {
		recipe.Defaults.Formats[format] = coreproj.FormatDefaults{
			Config: cfg,
		}
	}

	// Per-flow defaults from framework presets are not yet expressible on
	// KapiProject (its Flows map holds StepsSpec definitions, not configs).
	// Tracked in #839: re-introduce per-flow config when the framework gains a
	// FlowDefaults map.

	return nil
}

func init() {
	output.AddFlags(initCmd)
	initCmd.Flags().StringVar(&initServerURL, "server", "", "server URL")
	initCmd.Flags().StringVar(&initProjectID, "project", "", "connect to an existing project by ID")
	initCmd.Flags().StringVar(&initProjectName, "name", "", "Project name (default: current directory name)")
	initCmd.Flags().StringVar(&initSource, "source", "", "Source locale (default: en)")
	initCmd.Flags().StringVar(&initTargets, "targets", "", "Target locales, comma-separated (e.g., nb,fr)")
	initCmd.Flags().BoolVar(&initAnonymous, "anonymous", false, "Create a project without signing in")
	initCmd.Flags().StringVar(&initEmail, "email", "", "Create a project and email a link to claim it")
	initCmd.Flags().StringVar(&initPreset, "preset", "", "apply a framework preset (e.g., nextjs, react-intl, angular)")

	cli.RegisterCommandFactory(func(parent *cobra.Command, _ *cli.App) { parent.AddCommand(initCmd) })
}
