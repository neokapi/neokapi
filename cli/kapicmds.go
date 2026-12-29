package cli

import (
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/neokapi/neokapi/core/i18n"
	"github.com/neokapi/neokapi/host/config"
	clii18n "github.com/neokapi/neokapi/host/i18n"
)

// KapiRootShort / KapiRootLong are the canonical root help strings for the
// kapi CLI. They live here (rather than in kapi/cmd/kapi) so the cli/i18n
// generator, which cannot import the kapi module, emits them into
// commands.json under the cli.commands.kapi.* scopes.
const (
	KapiRootShort = "neokapi on your machine"
	KapiRootLong  = `kapi is neokapi on your machine. It reads any format into one content model,
checks the content against the project's rules, and writes edits back
faithfully. It stores the project's context, such as its terms and its voice,
which its checks and AI tools apply.`
)

// KapiCommandSet constructs the full built-in command set of the kapi CLI,
// in registration order. kapi/cmd/kapi attaches these to its root command;
// the cli/i18n generator walks the same set to extract help strings, so the
// two can never drift. Plugin-contributed commands attach through the command
// factories and the plugin host, outside this set.
func KapiCommandSet(a *App) []*cobra.Command {
	var cmds []*cobra.Command

	// Porcelain (#1078 C1): `kapi up` brings the project up to date against its
	// ship gates; `kapi translate` / `kapi pseudo-translate` run the guardrailed
	// built-in flows over ad-hoc files; the bare `kapi run` remains as the
	// custom-flow surface.
	cmds = append(cmds, NewUpCmd(a))
	cmds = append(cmds, NewTranslateCmd(a), NewPseudoTranslateCmd(a))

	// Primary commands.
	runCmd := NewRunCmd(a)
	runCmd.GroupID = "advanced"
	cmds = append(cmds, runCmd)
	cmds = append(cmds, NewExtractCmd(a, ExtractCmdOptions{}))
	cmds = append(cmds, NewMergeCmd(a, MergeCmdOptions{}))

	// .kpz project snapshot hand-off (AD-025 §5): pack the working state
	// into a portable .kpz and rehydrate it elsewhere.
	cmds = append(cmds, NewPackCmd(a), NewUnpackCmd(a))
	// resolve settles a version of a .kpz document that did not land.
	cmds = append(cmds, NewResolveCmd(a))

	// Toolbox: format-aware cat / grep / sed, registered as hidden proxies
	// for the kcat / kgrep / ksed multi-call binaries.
	cmds = append(cmds, NewToolboxProxies(a)...)
	cmds = append(cmds, NewInspectCmd(a))
	// apply is the write sibling of inspect: land a typed change-set (content +
	// asset edits) through one reviewed write path.
	cmds = append(cmds, NewApplyCmd(a))
	cmds = append(cmds,
		NewExplainCmd(a),
		NewStatusCmd(a),
		NewCheckCmd(a),
		NewFixCmd(a),
		NewRulesCmd(a),
		NewHookCmd(a),
		NewInitCmd(a),
		NewConnectCmd(a),
		NewOpenCmd(a),
		NewAddCmd(a),
		NewRmCmd(a),
		NewLsCmd(a),
	)

	// Management commands.
	cmds = append(cmds,
		NewFlowsCmd(a),
		NewToolsCmd(a),
		NewFormatsCmd(a),
		NewPluginCmd(a),
		NewModelsCmd(a),
		NewContextCmd(a),
		NewStoreCmd(a),
		NewTermsCmd(a),
		NewMemoryCmd(a),
		NewVoiceCmd(a),
		NewCredentialsCmd(a),
		NewConfigCmd(a),
		NewTrustCmd(a),
		NewStateCmd(a),
		NewTelemetryCmd(a),
		NewVersionCmd(a, "kapi"),
		NewUpdateCmd(a),
		NewCompletionCmd(a),
	)

	// Top-level tool commands (declarative opt-in via the tool registry).
	cmds = append(cmds, NewToolCommands(a)...)

	mcpCmd := NewMCPCmd(a, "kapi")
	mcpCmd.GroupID = "advanced"
	cmds = append(cmds, mcpCmd)

	// Verbs folded into others this release: each prints its replacement and fails.
	cmds = append(cmds, NewRetiredVerbCmds()...)

	return cmds
}

// HelpTranslator resolves the Translator that localizes command help at
// construction time. Cobra renders --help before any hook runs, so the
// --lang flag cannot participate here: help honors KAPI_LANG, the config
// file's `language` key, and the POSIX env chain, while --lang still
// localizes metadata in command output (tools/formats listings). The config
// load is best-effort: a missing or unreadable config file leaves the env
// chain in charge. The commands of the plugins app discovered are translated
// from the plugins' own catalogs; App.Init reports a catalog it cannot read.
func HelpTranslator(app *App) i18n.Translator {
	cfg := config.NewAppConfig()
	_ = cfg.Load()
	return clii18n.Resolve(i18n.ResolveOptions{
		ConfigLanguage: cfg.Language(),
		PluginDirs:     app.PluginDirs(),
	})
}

// LocalizeCommandHelp rewrites Short/Long/Example and every flag's usage on
// every command in the tree rooted at root through t, using the scopes the
// cli/i18n generator emits: cli.commands.<full.command.path>.{short,long,
// example} and cli.commands.<full.command.path>.flags.<flag>.usage. The first
// path segment is always "kapi" regardless of the root command's name, so
// catalogs stay valid across binaries built on the shared CLI base. Misses
// fall back to the English source (gettext semantics), so commands no
// catalog holds (new built-ins, a plugin without translations) stay English.
func LocalizeCommandHelp(root *cobra.Command, t i18n.Translator) {
	if root == nil || t == nil || t.Locale() == "en" {
		return
	}
	localizeCommand(root, "kapi", t)
}

func localizeCommand(c *cobra.Command, path string, t i18n.Translator) {
	scope := "cli.commands." + path
	if c.Short != "" {
		c.Short = t.T(i18n.Scope(scope+".short"), c.Short)
	}
	if c.Long != "" {
		c.Long = helpText(t, i18n.Scope(scope+".long"), c.Long)
	}
	if c.Example != "" {
		c.Example = helpText(t, i18n.Scope(scope+".example"), c.Example)
	}
	VisitLocalizableFlags(c, func(f *pflag.Flag) {
		if f.Usage == "" {
			return
		}
		f.Usage = t.T(i18n.Scope(scope+".flags."+f.Name+".usage"), f.Usage)
	})
	for _, sub := range c.Commands() {
		name := sub.Name()
		if name == "" || strings.ContainsAny(name, ". ") {
			// A command name with a path-separator character would corrupt
			// the scope; leave such commands (none exist today) untouched.
			continue
		}
		localizeCommand(sub, path+"."+name, t)
	}
}

// VisitLocalizableFlags calls fn for each flag whose usage text belongs to c:
// the flags registered on c itself, plus its own persistent flags. A flag
// inherited from an ancestor is skipped, because the same *pflag.Flag is shared
// down the tree and its usage is keyed under the command that declared it.
// Hidden flags and cobra's generated --help are skipped: neither is printed.
// A flag with no usage text is still visited, because it is still a flag the
// reference documents; a caller that only wants text to translate skips it.
//
// The help inventory generator, the runtime localizer and the reference
// dataset all walk flags through this function, so the key a catalog carries
// is the key each of them asks for.
func VisitLocalizableFlags(c *cobra.Command, fn func(*pflag.Flag)) {
	if c == nil {
		return
	}
	c.LocalFlags().VisitAll(func(f *pflag.Flag) {
		if f.Hidden || f.Name == "help" {
			return
		}
		fn(f)
	})
}

// helpText translates a multi-line help string (Long / Example), guarding
// against translations that lost their line structure. The project content memory's
// plain-text fast path normalizes whitespace on stored variants
// (memory.NormalizeText), so a content memory-leveraged catalog can carry a Long whose
// line breaks were collapsed to spaces, which renders as one unreadable
// paragraph. Until the content memory round-trips line structure, prefer the English
// source over a structurally damaged translation.
func helpText(t i18n.Translator, scope i18n.Scope, source string) string {
	tr := t.T(scope, source)
	if strings.Contains(source, "\n") && !strings.Contains(tr, "\n") {
		return source
	}
	return tr
}
