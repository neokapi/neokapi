package host

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/dataroot"
	"github.com/neokapi/neokapi/core/plugin/manifest"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host/pluginhost"
	"github.com/neokapi/neokapi/host/pluginhost/registry"
	"github.com/spf13/pflag"
)

// The server a recipe connects to, and the plugin that serves it.
//
// The recipe's server block is decoded by the plugin that declares its key.
// With no such plugin installed, or with one that declares an older key, the
// block stays in the recipe undecoded and project.Venue reports no binding. A
// command that read only project.Venue would take a connected project for a
// local one. The functions here read the block by its key as well, and say
// which plugin to install.

// serverBinding returns the server proj connects to, whether or not an
// installed plugin decodes the block.
func serverBinding(proj *project.KapiProject) (project.VenueBinding, bool) {
	if venue, ok := proj.Venue(); ok {
		return venue, true
	}
	for _, hint := range pluginHints {
		node, ok := proj.Extras[hint.RecipeKey]
		if !ok {
			continue
		}
		var block struct {
			URL      string `yaml:"url"`
			Converge string `yaml:"converge"`
		}
		// A malformed block still connects the project; the plugin reports
		// what is wrong with it.
		_ = node.Decode(&block)
		return project.VenueBinding{Key: hint.RecipeKey, URL: block.URL, Converge: block.Converge}, true
	}
	return project.VenueBinding{}, false
}

// recipeServerBinding is serverBinding for the recipe at path. A recipe that
// does not load reports none: the command that runs reports the load failure.
func recipeServerBinding(path string) (project.VenueBinding, bool) {
	proj, err := project.LoadWithOptions(path, project.LoadOptions{SkipRequiresCheck: true})
	if err != nil {
		return project.VenueBinding{}, false
	}
	return serverBinding(proj)
}

// ServesServer reports whether an installed plugin serves a project on a
// server, which connecting one with `kapi init --server` needs.
func (a *App) ServesServer() bool {
	return a.PluginHost != nil && a.PluginHost.CommandRoute(serverUpCommand) != nil
}

// serverPluginProblem says why no installed plugin serves command for a
// recipe whose server block is key, and what to install. It is empty when one
// does.
func (a *App) serverPluginProblem(command, key string) string {
	if a.PluginHost != nil {
		if route := a.PluginHost.CommandRoute(command); route != nil {
			return unreadBlockProblem(key, route.Plugin)
		}
	}
	hint, ok := pluginHintForKey(key)
	if !ok {
		return fmt.Sprintf("no installed plugin reads the `%s:` block of kapi.yaml", key)
	}
	return fmt.Sprintf("the %s plugin, which reads the `%s:` block of kapi.yaml, is not installed. %s",
		hint.Plugin, key, pluginInstallAdvice(hint))
}

// unreadBlockProblem says that p cannot serve a project whose server block is
// key: its manifest declares recipe keys and key is not among them, so it
// finds no server in the recipe. It is empty when p reads the block.
func unreadBlockProblem(key string, p *pluginhost.Plugin) string {
	other, reads := readsRecipeKey(p.Manifest, key)
	if reads {
		return ""
	}
	instead := ""
	if other != "" {
		instead = fmt.Sprintf(" (it reads `%s:`)", other)
	}
	return fmt.Sprintf("the installed %s plugin %s does not read the `%s:` block of kapi.yaml%s. %s",
		p.Name(), p.Version(), key, instead, pluginUpdateAdvice(p))
}

// unservedError refuses a command that works with the project's server, for
// the reason problem gives. verb is the command the person ran.
func unservedError(verb, problem string) error {
	return WithExitCode(ExitUsage, fmt.Errorf("`kapi %s` works with the server this project connects to, and %s", verb, problem))
}

// readsRecipeKey reports whether a plugin's manifest declares the top-level
// recipe key. When it does not, other is the key it declares for the server
// block, if any. A manifest that declares no top-level key says nothing about
// what the plugin reads, and is taken to read key.
func readsRecipeKey(m *manifest.Manifest, key string) (other string, reads bool) {
	declared := false
	for _, ext := range m.Capabilities.SchemaExtensions {
		if ext.Scope != "project" {
			continue
		}
		declared = true
		if ext.Name == key {
			return "", true
		}
		if ext.Venue {
			other = ext.Name
		}
	}
	return other, !declared
}

// pluginHintForKey returns the hint for the plugin that owns a recipe key.
func pluginHintForKey(key string) (PluginHint, bool) {
	for _, h := range pluginHints {
		if h.RecipeKey == key {
			return h, true
		}
	}
	return PluginHint{}, false
}

// pluginInstallAdvice says how to install a plugin released with kapi, at the
// version released with this one.
func pluginInstallAdvice(hint PluginHint) string {
	formula := hint.Formula
	version, ok := releaseOf(KapiVersion())
	if !ok {
		return fmt.Sprintf("Install it with `kapi plugin install %s` or `brew install %s`", hint.Plugin, formula)
	}
	if isPrerelease(version) {
		formula += "-beta"
	}
	return fmt.Sprintf("Install version %s, released with this kapi: `%s` or `brew install %s`",
		version, pluginInstallCommand(hint.Plugin, version), formula)
}

// pluginInstallCommand is the command that installs one version of a plugin.
// A prerelease is on the beta channel.
func pluginInstallCommand(plugin, version string) string {
	cmd := "kapi plugin install " + plugin + "@" + version
	if isPrerelease(version) {
		cmd += " --channel beta"
	}
	return cmd
}

// releasePattern matches a release number at the start of a version: the
// version itself, or the tag a build past a release is described from
// (1.5.0-rc9-39-g0d4983380).
var releasePattern = regexp.MustCompile(`^v?(\d+\.\d+\.\d+(?:-(?:rc|beta|alpha)\.?\d+)?)(?:-\d+-g[0-9a-f]+)?(?:-dirty)?$`)

// releaseOf is the release a kapi version is, or was built from. ok is false
// for a build that names none.
func releaseOf(version string) (release string, ok bool) {
	if registry.IsDevelopmentVersion(version) {
		return "", false
	}
	m := releasePattern.FindStringSubmatch(version)
	if m == nil {
		return "", false
	}
	return m[1], true
}

func isPrerelease(version string) bool { return strings.Contains(version, "-") }

// CheckServerPlugin refuses a plugin command that works with the project's
// server, when the project the arguments name connects to one and the plugin
// does not read the recipe's server block. The plugin would report that the
// recipe names no server. It also stops a development build that would send the
// plugin to a person's own workspace (dataroot.CheckBuild). Commands that use
// no project (PluginHint.ServerVerbs leaves them out) and requests for help
// pass.
func (a *App) CheckServerPlugin(route *pluginhost.CommandRoute, args []string) error {
	hint, ok := PluginHintFor(route.Plugin.Name())
	if !ok || !slices.Contains(hint.ServerVerbs, route.Command.Name) {
		return nil
	}
	flag, help := scanProjectFlag(args)
	if help {
		return nil
	}
	path, err := project.ResolveRecipePath(flag)
	if errors.Is(err, dataroot.ErrDevBuild) {
		// The plugin opens the workspace in its own process, which can be a
		// published build. kapi stops here for a development build of its own.
		return err
	}
	if _, reads := readsRecipeKey(route.Plugin.Manifest, hint.RecipeKey); reads {
		return nil
	}
	if err != nil || path == "" {
		return nil // the plugin reports a project it cannot find
	}
	binding, ok := recipeServerBinding(path)
	if !ok {
		return nil
	}
	if problem := unreadBlockProblem(binding.Key, route.Plugin); problem != "" {
		return unservedError(route.Command.Name, problem)
	}
	return nil
}

// scanProjectFlag reads -p/--project out of arguments kapi has not parsed,
// and reports whether they ask for help. Flags it does not know pass.
func scanProjectFlag(args []string) (projectFlag string, help bool) {
	fs := pflag.NewFlagSet("plugin", pflag.ContinueOnError)
	fs.ParseErrorsAllowlist.UnknownFlags = true
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	p := fs.StringP(projectFlagName, "p", "", "")
	h := fs.BoolP("help", "h", false, "")
	// What was read before an argument that does not parse still counts.
	_ = fs.Parse(args)
	return *p, *h
}
