package commands

import (
	"fmt"

	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/host/venue/project"
	"github.com/spf13/cobra"
)

// requireProject resolves and loads the project cmd acts on, by the rule every
// kapi command follows (cli.ResolveProjectPath): -p, then KAPI_NO_PROJECT, then
// KAPI_PROJECT, then the upward walk from the working directory. With
// KAPI_NO_PROJECT set and no -p it refuses, before any server is contacted.
//
// Every command here that reads a recipe resolves it through this one function,
// once, and hands the loaded project to whatever it calls. A command that
// resolved its project and then let a helper look again from the working
// directory could push one project's recipe to another's server.
func requireProject(cmd *cobra.Command) (*project.Project, error) {
	path, err := cli.RequireProjectPath(cmd)
	if err != nil {
		return nil, err
	}
	proj, err := project.Load(path)
	if err != nil {
		return nil, fmt.Errorf("load project %s: %w", path, err)
	}
	return proj, nil
}

// requireServerProject is requireProject for a command that exchanges content
// or context with the server. With adopt set, a recipe with no id: first takes
// the identity of the server project it names (AdoptServerIdentity); a command
// that only reads leaves it unset, so it never writes the recipe.
func requireServerProject(cmd *cobra.Command, adopt bool) (*project.Project, error) {
	path, err := cli.RequireProjectPath(cmd)
	if err != nil {
		return nil, err
	}
	if adopt {
		if _, err := AdoptServerIdentity(cmd.Context(), cmd.OutOrStdout(), path); err != nil {
			return nil, err
		}
	}
	return requireProject(cmd)
}

// RefuseRedactedPush refuses to send the project at path while its recipe
// declares a redaction policy (coreproj.KapiProject.RefuseRedactedPush). A
// route that takes the server's identity into the recipe asks it first, so it
// refuses before any request.
func RefuseRedactedPush(path string) error {
	proj, err := project.Load(path)
	if err != nil {
		return fmt.Errorf("load project %s: %w", path, err)
	}
	return proj.Recipe.RefuseRedactedPush()
}

// addProjectFlag registers -p/--project on cmd and, as a persistent flag, on
// every subcommand under it.
func addProjectFlag(cmd *cobra.Command) {
	cmd.PersistentFlags().StringP("project", "p", "", "path to kapi.yaml or its directory (found from the working directory if omitted)")
}
