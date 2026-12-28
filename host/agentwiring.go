package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/version"
	"github.com/neokapi/neokapi/host/skills"
)

// Wiring a project up for the coding agents that work in it.
//
// A project has a voice, terms and a check gate long before anyone tells an
// assistant they exist. The rules files (host/rulesfiles.go) say so in
// prose; this says so in the files an agent host reads as configuration: the
// MCP server entry that starts `kapi mcp` for this project, and the short kapi
// skill in the directory the host scans for skills. The skill names four
// habits and leaves everything else to `kapi help <topic>`, which answers from
// the binary the agent is actually running.

// Three rules hold for every file written here.
//
// PROJECT SCOPE ONLY. Every path is under the project root. Nothing under the
// user's home directory and nothing machine-wide is read or written, because a
// project is the thing being wired and a person's own configuration is theirs.

// A COMMAND, AND NOTHING ELSE. An MCP entry carries the kapi binary, the `mcp`
// verb and the project it answers for. No shell, no environment, no
// credentials: these files are loaded as configuration by a program that runs
// what they say, and they are committed and shared with everyone on the
// project.

// AN EXISTING ENTRY IS LEFT ALONE. A config file that already names a server
// called kapi is read and not written, because someone chose what is in it.
// The one exception is an entry exactly as kapi writes it, differing only in
// its tool sets: that entry is kapi's own, and it follows the recipe. A skill
// file is kapi's own while its text is what kapi wrote (host/skillfile.go): it is
// refreshed, or removed when this binary does not ship it. A skill file a person
// changed, and any other file in the directory, is left in place and reported.

// AgentHost names one coding-agent host a project can be wired for.
type AgentHost string

const (
	// AgentHostClaudeCode is Claude Code: `.mcp.json` at the project root, and
	// project skills under `.claude/skills/`.
	AgentHostClaudeCode AgentHost = "claude-code"
	// AgentHostCursor is Cursor: `.cursor/mcp.json`.
	AgentHostCursor AgentHost = "cursor"
	// AgentHostVSCode is Visual Studio Code: `.vscode/mcp.json`, whose servers
	// sit under `servers` rather than `mcpServers`.
	AgentHostVSCode AgentHost = "vscode"
	// AgentHostCodex is Codex: `.codex/config.toml`, the repository's own layer
	// of the configuration Codex reads, whose servers sit under `mcp_servers`.
	// Codex loads that layer for a repository the person has trusted, so the
	// entry starts answering the first time they open the project there.
	AgentHostCodex AgentHost = "codex"
	// AgentHostAgents is the cross-client skills convention, `.agents/skills/`,
	// which several hosts scan alongside their own directory.
	AgentHostAgents AgentHost = "agents"
)

// agentHostOrder is every host kapi supports, in the order a result lists them.
var agentHostOrder = []AgentHost{
	AgentHostClaudeCode, AgentHostCursor, AgentHostVSCode, AgentHostCodex, AgentHostAgents,
}

// AgentHosts returns every host kapi can wire a project for.
func AgentHosts() []AgentHost {
	out := make([]AgentHost, len(agentHostOrder))
	copy(out, agentHostOrder)
	return out
}

// agentHostDirs are the directories whose presence at a project root says the
// host is already in use here. Claude Code is absent on purpose: it is wired
// whether or not the project has met it, which is what makes a fresh `kapi
// init` enough on its own.
var agentHostDirs = map[AgentHost]string{
	AgentHostCursor: ".cursor",
	AgentHostVSCode: ".vscode",
	AgentHostCodex:  ".codex",
	AgentHostAgents: ".agents",
}

// AgentWiringAction is what writing one file did.
type AgentWiringAction string

const (
	// AgentWiringCreated: the file did not exist and now holds kapi's entry.
	AgentWiringCreated AgentWiringAction = "created"
	// AgentWiringUpdated: an existing file gained kapi's entry, or a file the
	// skill ships was refreshed.
	AgentWiringUpdated AgentWiringAction = "updated"
	// AgentWiringUnchanged: the file already held exactly this.
	AgentWiringUnchanged AgentWiringAction = "unchanged"
	// AgentWiringKept: the file already names a server called kapi, or is a
	// skill file kapi does not replace, so it was read and left as it is.
	AgentWiringKept AgentWiringAction = "kept"
)

// AgentWiringKind says what an entry is, because the two answer different
// questions for whoever reads the output: a server an agent host starts, or
// guidance it loads.
type AgentWiringKind string

const (
	// AgentWiringMCP is an MCP configuration file.
	AgentWiringMCP AgentWiringKind = "mcp"
	// AgentWiringSkill is one skill's directory.
	AgentWiringSkill AgentWiringKind = "skill"
)

// AgentWiringFile is one file, or one skill directory, the wiring touched.
type AgentWiringFile struct {
	// Kind says whether this is an MCP configuration file or a skill.
	Kind AgentWiringKind `json:"kind"`
	// Host is the agent host this file is read by.
	Host AgentHost `json:"host"`
	// Path is project-relative and slash-separated, so it reads the same on
	// every machine.
	Path string `json:"path"`
	// Action is what happened to it.
	Action AgentWiringAction `json:"action"`
	// Refreshed reports an updated file that already had kapi's own entry or
	// skill. An updated file without it had neither before.
	Refreshed bool `json:"-"`
	// Outdated reports a refreshed file a person should have kapi update: an
	// older release wrote it, or the settings of the project changed since. It
	// is false where a development build is one of the two versions.
	Outdated bool `json:"-"`
	// Detail says what is in it, for a line a person reads: the server command
	// for a config file, the file count for a skill directory.
	Detail string `json:"detail,omitempty"`
	// Removed lists, for a skill directory, the files an earlier kapi copied
	// there that this run removed, relative to the skill directory.
	Removed []string `json:"removed,omitempty"`
	// Kept lists, for a skill directory, the files in it that kapi did not
	// write and left in place, relative to the skill directory.
	Kept []string `json:"kept,omitempty"`
	// Notes are the lines a person reads about a skill file kapi left as it
	// is: one that was changed since kapi wrote it, or that a newer kapi wrote.
	Notes []string `json:"notes,omitempty"`
}

// AgentWiringResult reports what WriteAgentWiring did.
type AgentWiringResult struct {
	// Hosts are the hosts that were wired, in agentHostOrder.
	Hosts []AgentHost `json:"hosts,omitempty"`
	// Files lists every file and skill directory touched, in the order they
	// were written.
	Files []AgentWiringFile `json:"files,omitempty"`
}

// AgentWiringOptions configures WriteAgentWiring.
type AgentWiringOptions struct {
	// Context is the context the writes run under; nil is context.Background.
	Context context.Context
	// Root is the project root. Every path written is under it.
	Root string
	// Hosts are the hosts to wire. Empty writes nothing at all.
	Hosts []AgentHost
	// Recipe is the project's recipe file. Only its name is used, because the
	// entry that carries it is committed and read relative to Root. Empty
	// means the conventional name.
	Recipe string
	// Skills is the skill tree to copy into each host's skills directory: one
	// directory per skill, each holding a SKILL.md, every file Markdown, which
	// takes the mark kapi writes at its end (skills.Stamp). nil writes no
	// skill, which is what a caller with no embedded copy passes.
	Skills fs.FS
	// Retired reports whether a file found in a skill directory is one an
	// earlier kapi copied there, judged by its content. Such a file is removed;
	// any other file the binary does not ship is kept and reported. nil keeps
	// every such file.
	Retired func(body []byte) bool
	// Tools are the `kapi mcp --tools` sets the entry names. Empty writes no
	// flag, which serves the default set.
	Tools []string
	// DryRun reports what a write would do and writes and removes nothing.
	DryRun bool
}

// ErrUnknownAgentHost reports a host name kapi does not wire.
var ErrUnknownAgentHost = errors.New("unknown agent host")

// agentHostNone is the spelling that opts out, and agentHostAll the one that
// asks for every host kapi supports.
const (
	agentHostNone = "none"
	agentHostAll  = "all"
)

// ParseAgentHosts reads the `--agents` value into the hosts it names.
//
// An empty value asks for detection (DetectAgentHosts), which is what a caller
// that passed no flag gets; explicit reports which of the two happened, so the
// caller does not have to compare the result with the default to find out.
func ParseAgentHosts(spec string) (hosts []AgentHost, explicit bool, err error) {
	spec = strings.TrimSpace(spec)
	switch spec {
	case "":
		return nil, false, nil
	case agentHostNone:
		return nil, true, nil
	case agentHostAll:
		return AgentHosts(), true, nil
	}

	known := map[AgentHost]bool{}
	for _, h := range agentHostOrder {
		known[h] = true
	}
	seen := map[AgentHost]bool{}
	for part := range strings.SplitSeq(spec, ",") {
		name := AgentHost(strings.ToLower(strings.TrimSpace(part)))
		if name == "" {
			continue
		}
		if !known[name] {
			return nil, false, fmt.Errorf("%w %q: kapi wires %s, or %s for every one of them, or %s",
				ErrUnknownAgentHost, name, agentHostNames(), agentHostAll, agentHostNone)
		}
		seen[name] = true
	}
	for _, h := range agentHostOrder {
		if seen[h] {
			hosts = append(hosts, h)
		}
	}
	return hosts, true, nil
}

// agentHostNames renders the host names for a message.
func agentHostNames() string {
	names := make([]string, 0, len(agentHostOrder))
	for _, h := range agentHostOrder {
		names = append(names, string(h))
	}
	return strings.Join(names, ", ")
}

// DetectAgentHosts reports the hosts a project at root is wired for when the
// caller names none: Claude Code, plus every other host that already keeps a
// directory here.
//
// Claude Code is unconditional because its project MCP file sits at the root
// and it reads project skills from a directory kapi creates, so there is no
// prior directory to detect and a project that has never been opened in it
// would otherwise get nothing. The others are wired where they are in use,
// since writing `.vscode/` into a repository whose author does not use VS Code
// adds a directory nobody asked for.
func DetectAgentHosts(root string) []AgentHost {
	hosts := []AgentHost{AgentHostClaudeCode}
	for _, h := range agentHostOrder {
		dir, ok := agentHostDirs[h]
		if !ok {
			continue
		}
		if info, err := rootpath.Stat(root, filepath.Join(root, dir)); err == nil && info.IsDir() {
			hosts = append(hosts, h)
		}
	}
	return hosts
}

// mcpServerName is the key kapi's entry takes in an MCP configuration file.
const mcpServerName = "kapi"

// mcpServerEntry is one stdio MCP server as every host spells it: a type, a
// command and its arguments. The JSON hosts get nothing else.
//
// EnvVars names the variables a host forwards from its own environment to the
// server by name. Only Codex has that key (`env_vars`); it is left out of the
// JSON hosts' entries, whose `env` takes values rather than names.
type mcpServerEntry struct {
	Type    string   `json:"type"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	EnvVars []string `json:"-"`
}

// mcpToolsFlag is the `kapi mcp` flag that names the tool sets served.
const mcpToolsFlag = "--tools"

// kapiMCPEntry is the entry kapi writes for a project: `kapi mcp` for its
// recipe, with the tool sets named when there are any, and the root variables
// (RootEnvVars) for a host that forwards variables by name.
func kapiMCPEntry(recipe string, tools []string) mcpServerEntry {
	args := []string{"mcp", "--project", recipe}
	if len(tools) > 0 {
		args = append(args, mcpToolsFlag, strings.Join(tools, ","))
	}
	return mcpServerEntry{Type: "stdio", Command: "kapi", Args: args, EnvVars: slices.Clone(RootEnvVars)}
}

// isKapiWrittenEntry reports whether held is an entry exactly as kapi writes
// it for this recipe, whatever tool sets it names and whichever release's root
// variables it forwards. Such an entry is refreshed to the current one; any
// other entry called kapi is someone's choice and is kept, including one
// forwarding a variable kapi never named.
func isKapiWrittenEntry(held mcpServerEntry, recipe string) bool {
	if held.Command != "kapi" || (held.Type != "" && held.Type != "stdio") {
		return false
	}
	base := []string{"mcp", "--project", recipe}
	if len(held.Args) < len(base) || !slices.Equal(held.Args[:len(base)], base) {
		return false
	}
	for _, name := range held.EnvVars {
		if !slices.Contains(RootEnvVars, name) {
			return false
		}
	}
	rest := held.Args[len(base):]
	return len(rest) == 0 || (len(rest) == 2 && rest[0] == mcpToolsFlag && rest[1] != "")
}

// decodeKapiShaped decodes an entry that carries a type, a command and its
// arguments and no other key, which is every entry kapi writes. An entry with
// anything more (an environment, a working directory) is someone's own.
func decodeKapiShaped(raw json.RawMessage, into *mcpServerEntry) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return false
	}
	for k := range fields {
		if k != "type" && k != "command" && k != "args" {
			return false
		}
	}
	return json.Unmarshal(raw, into) == nil
}

// entryRecipe returns the recipe an entry of kapi's shape names, so a refresh
// compares against the entry kapi would write for that same recipe.
func entryRecipe(entry mcpServerEntry) string {
	if len(entry.Args) >= 3 {
		return entry.Args[2]
	}
	return ""
}

// The environment each host hands a stdio server decides whether an MCP entry
// must name kapi's root variables (RootEnvVars):
//
//   - Codex: a fixed set (see codexEnvVarsKey) plus the names under
//     `env_vars`. Measured; the entry names the roots.
//   - Claude Code: `.mcp.json` entries take an `env` map of values and expand
//     `${VAR}` from the shell that started Claude Code. Inheritance of the
//     rest of that environment is unverified. Nothing is written, since a
//     value here would be one machine's path in a committed file.

// MCP entry environments, continued:
//
//   - Cursor: `.cursor/mcp.json` takes `env` (values, `${env:NAME}` expansion)
//     and `envFile`. Third-party guides describe an isolated server
//     environment, unverified. Nothing is written, for the same reason.
//   - VS Code: `.vscode/mcp.json` takes `env` (values, `${input:…}` and
//     `${workspaceFolder}` expansion). Inheritance not verified. Nothing is
//     written.

// mcpConfigFile is one host's MCP configuration: where it lives under the
// project root, and the key its servers sit under. Claude Code and Cursor read
// `mcpServers`; VS Code reads `servers`. The comment above records what each
// host hands a stdio server for an environment.
type mcpConfigFile struct {
	path       string
	serversKey string
}

var agentMCPConfigs = map[AgentHost]mcpConfigFile{
	AgentHostClaudeCode: {path: ".mcp.json", serversKey: "mcpServers"},
	AgentHostCursor:     {path: ".cursor/mcp.json", serversKey: "mcpServers"},
	AgentHostVSCode:     {path: ".vscode/mcp.json", serversKey: "servers"},
}

// agentSkillDirs are the directories each host scans for project skills.
var agentSkillDirs = map[AgentHost]string{
	AgentHostClaudeCode: ".claude/skills",
	AgentHostAgents:     ".agents/skills",
}

// WriteAgentWiring puts the project's kapi wiring into the files each named
// host reads, and reports what it wrote.
//
// It is idempotent: a second run over an unchanged project writes nothing and
// reports every file as unchanged or kept.
func WriteAgentWiring(opts AgentWiringOptions) (*AgentWiringResult, error) {
	if opts.Root == "" {
		return nil, errors.New("agent wiring: name the project root")
	}
	// The recipe's own name, and never a path to it. The entry is committed
	// and shared with everyone on the project, so a directory that resolves on
	// one machine has no business in it; the recipe sits at the project root,
	// which is the directory every one of these files is read relative to.
	recipe := filepath.Base(opts.Recipe)
	if opts.Recipe == "" {
		recipe = project.RecipeFileName
	}
	entry := kapiMCPEntry(recipe, opts.Tools)
	w := projectWrites{ctx: opts.Context, dry: opts.DryRun, root: opts.Root}

	res := &AgentWiringResult{}
	for _, host := range agentHostOrder {
		if !slices.Contains(opts.Hosts, host) {
			continue
		}
		res.Hosts = append(res.Hosts, host)

		if cfg, ok := agentMCPConfigs[host]; ok {
			file, err := upsertMCPServerEntry(w, filepath.Join(opts.Root, filepath.FromSlash(cfg.path)), cfg.serversKey, entry)
			if err != nil {
				return nil, err
			}
			file.Kind, file.Host, file.Path = AgentWiringMCP, host, cfg.path
			res.Files = append(res.Files, file)
		}

		if host == AgentHostCodex {
			file, err := upsertCodexMCPServerEntry(w, filepath.Join(opts.Root, filepath.FromSlash(codexMCPConfigPath)), entry)
			if err != nil {
				return nil, err
			}
			file.Kind, file.Host, file.Path = AgentWiringMCP, host, codexMCPConfigPath
			res.Files = append(res.Files, file)
		}

		dir, ok := agentSkillDirs[host]
		if !ok || opts.Skills == nil {
			continue
		}
		files, err := writeSkillTree(w, filepath.Join(opts.Root, filepath.FromSlash(dir)), opts.Skills, opts.Retired)
		if err != nil {
			return nil, err
		}
		for i := range files {
			files[i].Kind, files[i].Host = AgentWiringSkill, host
			files[i].Path = path.Join(dir, files[i].Path)
		}
		res.Files = append(res.Files, files...)
	}
	return res, nil
}

// MCPToolSets returns the `kapi mcp --tools` sets kapi init writes into a
// project's MCP entry: the default writing set alone, which needs no flag, or
// the writing and translation sets when the recipe declares target languages.
// Either way the agent reaches the structured edit path, which the writing set
// holds (host/mcp_sets.go).
func MCPToolSets(targetLanguages []string) []string {
	if len(targetLanguages) == 0 {
		return nil
	}
	return []string{"writing", "translation"}
}

// AgentWiringStatus is how one host is wired for a project, as its files
// stand.
type AgentWiringStatus struct {
	// Wired reports that the host's MCP configuration names a server called
	// kapi that runs `kapi mcp` for this project's recipe, whoever wrote it.
	Wired bool `json:"wired"`
	// Files are the files and skill directories that carry the wiring,
	// relative to the project root, each one present on disk.
	Files []string `json:"files,omitempty"`
}

// ReadAgentWiring reports, for every host kapi wires, whether a project at
// root is wired for it, reading the files WriteAgentWiring writes and writing
// nothing. skills is the tree WriteAgentWiring would copy, so a skill
// directory counts only when it is one kapi writes; nil reads no skill
// directory. A file that cannot be read reads as not wired.
func ReadAgentWiring(root, recipe string, skills fs.FS) map[AgentHost]AgentWiringStatus {
	name := filepath.Base(recipe)
	if recipe == "" {
		name = project.RecipeFileName
	}
	var shipped []string
	if skills != nil {
		if entries, err := fs.ReadDir(skills, "."); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					shipped = append(shipped, e.Name())
				}
			}
		}
	}
	out := make(map[AgentHost]AgentWiringStatus, len(agentHostOrder))
	for _, host := range agentHostOrder {
		var st AgentWiringStatus
		configPath := ""
		var args []string
		if cfg, ok := agentMCPConfigs[host]; ok {
			configPath = cfg.path
			args = jsonMCPServerArgs(root, filepath.Join(root, filepath.FromSlash(cfg.path)), cfg.serversKey)
		} else if host == AgentHostCodex {
			configPath = codexMCPConfigPath
			args = codexMCPServerArgs(root, filepath.Join(root, filepath.FromSlash(codexMCPConfigPath)))
		}
		if args != nil && ServesRecipe(args, name, filepath.Join(root, name)) {
			st.Wired = true
			st.Files = append(st.Files, configPath)
		}
		if dir, ok := agentSkillDirs[host]; ok {
			for _, skill := range shipped {
				rel := path.Join(dir, skill)
				if info, err := rootpath.Stat(root, filepath.Join(root, filepath.FromSlash(rel))); err == nil && info.IsDir() {
					st.Files = append(st.Files, rel)
				}
			}
		}
		out[host] = st
	}
	return out
}

// ServesRecipe reports whether the arguments of an MCP server entry run
// `kapi mcp` for the recipe, named as the entry kapi writes names it or by its
// absolute path.
func ServesRecipe(args []string, name, abs string) bool {
	if len(args) == 0 || args[0] != "mcp" {
		return false
	}
	for i := 1; i+1 < len(args); i++ {
		if args[i] != "--project" && args[i] != "-p" {
			continue
		}
		if v := args[i+1]; v == name || filepath.Clean(v) == filepath.Clean(abs) {
			return true
		}
	}
	return false
}

// jsonMCPServerArgs is the arguments of the server called kapi in a JSON MCP
// configuration, nil when the file names none or cannot be read.
func jsonMCPServerArgs(root, path, serversKey string) []string {
	raw, err := rootpath.ReadFile(root, path)
	if err != nil {
		return nil
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	var servers map[string]struct {
		Args []string `json:"args"`
	}
	if json.Unmarshal(doc[serversKey], &servers) != nil {
		return nil
	}
	entry, ok := servers[mcpServerName]
	if !ok {
		return nil
	}
	return append([]string{}, entry.Args...)
}

// codexMCPServerArgs is the arguments of the server called kapi in a Codex
// configuration, nil when the file names none or cannot be read.
func codexMCPServerArgs(root, path string) []string {
	raw, err := rootpath.ReadFile(root, path)
	if err != nil {
		return nil
	}
	var doc map[string]any
	if toml.Unmarshal(raw, &doc) != nil {
		return nil
	}
	servers, _ := doc[codexMCPServersTable].(map[string]any)
	table, _ := servers[mcpServerName].(map[string]any)
	if table == nil {
		return nil
	}
	args, ok := codexStringList(table["args"])
	if !ok {
		return nil
	}
	return append([]string{}, args...)
}

// upsertMCPServerEntry adds kapi's server to an MCP configuration file without
// disturbing anything else in it.
//
// The file is decoded as raw JSON members rather than into a struct, so every
// key kapi does not know about survives the round trip. A file that already
// names a server called kapi is left byte for byte as it is: whatever it says,
// someone put it there.
func upsertMCPServerEntry(w projectWrites, path, serversKey string, entry mcpServerEntry) (AgentWiringFile, error) {
	out := AgentWiringFile{Detail: describeMCPEntry(entry)}

	raw, err := w.read(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		doc, merr := marshalMCPConfig(map[string]json.RawMessage{}, serversKey, map[string]json.RawMessage{}, entry)
		if merr != nil {
			return out, merr
		}
		if werr := w.write(path, doc); werr != nil {
			return out, werr
		}
		out.Action = AgentWiringCreated
		return out, nil
	case err != nil:
		return out, fmt.Errorf("read %s: %w", path, err)
	}

	var doc map[string]json.RawMessage
	if jerr := json.Unmarshal(raw, &doc); jerr != nil {
		return out, fmt.Errorf("%s contains JSON kapi could not read, so it was left alone: %w", path, jerr)
	}
	servers := map[string]json.RawMessage{}
	if held, ok := doc[serversKey]; ok {
		if jerr := json.Unmarshal(held, &servers); jerr != nil {
			return out, fmt.Errorf("%s contains a %s that is not an object, so it was left alone: %w", path, serversKey, jerr)
		}
	}
	if raw, held := servers[mcpServerName]; held {
		var current mcpServerEntry
		if !decodeKapiShaped(raw, &current) || !isKapiWrittenEntry(current, entryRecipe(entry)) {
			out.Action = AgentWiringKept
			out.Detail = "already has a server called " + mcpServerName
			return out, nil
		}
		if slices.Equal(current.Args, entry.Args) && current.Type == entry.Type {
			out.Action = AgentWiringUnchanged
			return out, nil
		}
		out.Refreshed, out.Outdated = true, true
	}

	updated, merr := marshalMCPConfig(doc, serversKey, servers, entry)
	if merr != nil {
		return out, merr
	}
	if werr := w.write(path, updated); werr != nil {
		return out, werr
	}
	out.Action = AgentWiringUpdated
	return out, nil
}

// marshalMCPConfig renders the document with kapi's server added under
// serversKey.
func marshalMCPConfig(doc map[string]json.RawMessage, serversKey string, servers map[string]json.RawMessage, entry mcpServerEntry) ([]byte, error) {
	encoded, err := json.Marshal(entry)
	if err != nil {
		return nil, fmt.Errorf("encode the kapi MCP server entry: %w", err)
	}
	servers[mcpServerName] = encoded
	block, err := json.Marshal(servers)
	if err != nil {
		return nil, fmt.Errorf("encode the MCP server list: %w", err)
	}
	doc[serversKey] = block
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode the MCP configuration: %w", err)
	}
	return append(out, '\n'), nil
}

// codexMCPConfigPath is the repository's own layer of the configuration Codex
// reads, and codexMCPServersTable the table its servers sit in.
const (
	codexMCPConfigPath   = ".codex/config.toml"
	codexMCPServersTable = "mcp_servers"
)

// upsertCodexMCPServerEntry adds kapi's server to the project's Codex
// configuration.
//
// The file is TOML, and it is a person's to edit: it carries their sandbox,
// hook and model settings for this repository beside its servers. So the entry
// is appended as text and the rest of the file is never rewritten, which leaves
// comments, ordering and spacing exactly as they were. Reading it back as TOML
// answers the one question that has to be settled before writing, which is
// whether a server called kapi is already there.
func upsertCodexMCPServerEntry(w projectWrites, path string, entry mcpServerEntry) (AgentWiringFile, error) {
	out := AgentWiringFile{Detail: describeMCPEntry(entry)}
	block := codexMCPServerBlock(entry)

	raw, err := w.read(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if werr := w.write(path, []byte(block)); werr != nil {
			return out, werr
		}
		out.Action = AgentWiringCreated
		return out, nil
	case err != nil:
		return out, fmt.Errorf("read %s: %w", path, err)
	}

	var doc map[string]any
	if terr := toml.Unmarshal(raw, &doc); terr != nil {
		return out, fmt.Errorf("%s contains TOML kapi could not read, so it was left alone: %w", path, terr)
	}
	if servers, ok := doc[codexMCPServersTable].(map[string]any); ok {
		if table, held := servers[mcpServerName]; held {
			current, isKapi := codexEntry(table)
			old := codexMCPServerBlock(current)
			switch {
			case !isKapi || !isKapiWrittenEntry(current, entryRecipe(entry)) || !strings.Contains(string(raw), old):
				out.Action = AgentWiringKept
				out.Detail = "already has a server called " + mcpServerName
			case old == block:
				out.Action = AgentWiringUnchanged
			default:
				if werr := w.write(path, []byte(strings.Replace(string(raw), old, block, 1))); werr != nil {
					return out, werr
				}
				out.Action, out.Refreshed, out.Outdated = AgentWiringUpdated, true, true
			}
			return out, nil
		}
	}

	held := string(raw)
	if held != "" && !strings.HasSuffix(held, "\n") {
		held += "\n"
	}
	if held != "" {
		held += "\n"
	}
	if werr := w.write(path, []byte(held+block)); werr != nil {
		return out, werr
	}
	out.Action = AgentWiringUpdated
	return out, nil
}

// codexEntry reads a Codex server table holding a command, its arguments and
// the variables it forwards (or none, as an earlier kapi wrote), and nothing
// else: the shape kapi writes.
func codexEntry(table any) (mcpServerEntry, bool) {
	fields, ok := table.(map[string]any)
	if !ok {
		return mcpServerEntry{}, false
	}
	command, ok := fields["command"].(string)
	if !ok {
		return mcpServerEntry{}, false
	}
	args, ok := codexStringList(fields["args"])
	if !ok {
		return mcpServerEntry{}, false
	}
	entry := mcpServerEntry{Type: "stdio", Command: command, Args: args}
	known := 2
	if raw, held := fields[codexEnvVarsKey]; held {
		known++
		if entry.EnvVars, ok = codexStringList(raw); !ok {
			return mcpServerEntry{}, false
		}
	}
	if len(fields) != known {
		return mcpServerEntry{}, false
	}
	return entry, true
}

// codexStringList reads a TOML array of strings.
func codexStringList(raw any) ([]string, bool) {
	list, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(list))
	for _, a := range list {
		s, ok := a.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// codexEnvVarsKey is the server-table key naming the variables Codex forwards
// from its own environment to the server. Codex starts a stdio server with a
// fixed set (HOME, PATH, USER, LOGNAME, SHELL, LANG, TERM, TMPDIR and the
// macOS text-encoding variable, measured on codex-cli 0.155.1) and drops every
// other variable not listed here.
const codexEnvVarsKey = "env_vars"

// codexMCPServerBlock renders kapi's server as the table Codex reads. Codex
// takes a server with a `command` as a stdio server, so the entry carries the
// command, its arguments and, when the entry forwards any, the variables under
// `env_vars`. An entry an earlier kapi wrote forwards none and renders without
// the key, so the text on disk is reproduced and can be replaced.
func codexMCPServerBlock(entry mcpServerEntry) string {
	quote := func(items []string) string {
		quoted := make([]string, 0, len(items))
		for _, item := range items {
			quoted = append(quoted, strconv.Quote(item))
		}
		return strings.Join(quoted, ", ")
	}
	block := fmt.Sprintf("[%s.%s]\ncommand = %s\nargs = [%s]\n",
		codexMCPServersTable, mcpServerName, strconv.Quote(entry.Command), quote(entry.Args))
	if len(entry.EnvVars) > 0 {
		block += fmt.Sprintf("%s = [%s]\n", codexEnvVarsKey, quote(entry.EnvVars))
	}
	return block
}

// describeMCPEntry renders the entry as the command line it launches, which is
// the whole of what the file asks a host to run.
func describeMCPEntry(entry mcpServerEntry) string {
	return strings.TrimSpace(entry.Command + " " + strings.Join(entry.Args, " "))
}

// writeSkillTree copies the skill tree into a host's skills directory and
// reports one entry per skill.
//
// A file kapi wrote is replaced with the one this binary ships, because a copy
// that lags the binary documents commands the binary may no longer have. A file
// a person changed is left as it is (skillFileStateOf). A file an earlier kapi
// copied there and this one no longer ships is removed; any other file is left
// where it is.
func writeSkillTree(w projectWrites, dir string, tree fs.FS, retired func([]byte) bool) ([]AgentWiringFile, error) {
	names, err := fs.ReadDir(tree, ".")
	if err != nil {
		return nil, fmt.Errorf("read the embedded skill tree: %w", err)
	}
	var out []AgentWiringFile
	for _, name := range names {
		if !name.IsDir() {
			continue
		}
		sub, serr := fs.Sub(tree, name.Name())
		if serr != nil {
			return nil, fmt.Errorf("read the embedded skill %s: %w", name.Name(), serr)
		}
		file, werr := writeOneSkill(w, filepath.Join(dir, name.Name()), sub, retired)
		if werr != nil {
			return nil, werr
		}
		file.Path = name.Name()
		out = append(out, file)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// writeOneSkill copies one skill's files into dir, clears out what an earlier
// kapi left there, and reports what changed.
func writeOneSkill(w projectWrites, dir string, skill fs.FS, retired func([]byte) bool) (AgentWiringFile, error) {
	var (
		out       AgentWiringFile
		count     int
		created   int
		updated   int
		leftAlone int
	)
	shipped := map[string]bool{}
	err := fs.WalkDir(skill, ".", func(rel string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() {
			return nil
		}
		shipped[rel] = true
		body, rerr := fs.ReadFile(skill, rel)
		if rerr != nil {
			return fmt.Errorf("read the embedded skill file %s: %w", rel, rerr)
		}
		count++
		target := filepath.Join(dir, filepath.FromSlash(rel))
		held, herr := w.read(target)
		switch {
		case errors.Is(herr, fs.ErrNotExist):
			created++
		case herr != nil:
			return fmt.Errorf("read %s: %w", target, herr)
		default:
			switch state := skillFileStateOf(held, body, retired); state {
			case skillFileCurrent:
				return nil
			case skillFileNewer, skillFileChanged:
				leftAlone++
				out.Notes = append(out.Notes, keptSkillFileNote(state, w.rel(target)))
				return nil
			case skillFileOlder:
				out.Outdated = true
			}
			updated++
		}
		return w.write(target, stampSkillFile(body))
	})
	if err != nil {
		return out, err
	}

	// A SKILL.md that stays may link to the files beside it, so they stay too.
	if leftAlone > 0 {
		retired = nil
	}
	out.Removed, out.Kept, err = sweepSkillDir(w, dir, shipped, retired)
	if err != nil {
		return out, err
	}

	out.Detail = fmt.Sprintf("%d files", count)
	if count == 1 {
		out.Detail = "1 file"
	}
	switch {
	case created > 0:
		out.Action = AgentWiringCreated
	case updated > 0 || len(out.Removed) > 0:
		out.Action, out.Refreshed = AgentWiringUpdated, true
		out.Outdated = out.Outdated || (len(out.Removed) > 0 && !version.IsDevBuild())
	case leftAlone > 0:
		out.Action = AgentWiringKept
	default:
		out.Action = AgentWiringUnchanged
	}
	return out, nil
}

// sweepSkillDir removes the files under dir that an earlier kapi copied there
// and this binary does not ship, and lists the ones it leaves because kapi did
// not write them. Directories the sweep empties are removed too.
func sweepSkillDir(w projectWrites, dir string, shipped map[string]bool, retired func([]byte) bool) (removed, kept []string, err error) {
	var dirs []string
	werr := w.walkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		rel, rerr := filepath.Rel(dir, p)
		if rerr != nil {
			return rerr
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." {
				dirs = append(dirs, p)
			}
			return nil
		}
		if shipped[rel] {
			return nil
		}
		body, rerr := w.read(p)
		if rerr != nil {
			return fmt.Errorf("read %s: %w", p, rerr)
		}
		if retired != nil && (retired(body) || stamped(body)) {
			if rmErr := w.remove(p); rmErr != nil {
				return fmt.Errorf("remove %s: %w", p, rmErr)
			}
			removed = append(removed, rel)
			return nil
		}
		kept = append(kept, rel)
		return nil
	})
	if werr != nil {
		return nil, nil, werr
	}
	if w.dry {
		return removed, kept, nil
	}
	// Deepest first, so a directory is tried after everything under it.
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, d := range dirs {
		w.removeEmptyDir(d)
	}
	return removed, kept, nil
}

// stamped reports a file kapi wrote and nobody changed since.
func stamped(body []byte) bool {
	_, _, owned := skills.Unstamp(body)
	return owned
}

// rel is path relative to the project root, slash-separated.
func (w projectWrites) rel(path string) string { return relSlash(w.root, path) }

// walkDir walks the tree at dir beneath root through an os.Root opened on
// root, so a directory link that leads out of root is not entered; fn
// receives each path joined to root.
func (w projectWrites) walkDir(dir string, fn fs.WalkDirFunc) error {
	r, rel, err := w.openRoot(dir)
	if err != nil {
		return err
	}
	defer r.Close()
	return fs.WalkDir(r.FS(), filepath.ToSlash(rel), func(p string, d fs.DirEntry, err error) error {
		return fn(filepath.Join(w.root, filepath.FromSlash(p)), d, err)
	})
}

// removeEmptyDir removes dir when it holds nothing. os.Root removes a
// directory only when it is empty, and refuses a name that leads out of root.
func (w projectWrites) removeEmptyDir(dir string) {
	r, rel, err := w.openRoot(dir)
	if err != nil {
		return
	}
	defer r.Close()
	_ = r.Remove(rel)
}

// openRoot opens an os.Root on root and returns p's name in it. p must lie
// beneath root as written.
func (w projectWrites) openRoot(p string) (*os.Root, string, error) {
	if w.root == "" {
		return nil, "", errNoWiringRoot
	}
	rel, err := filepath.Rel(w.root, p)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, "", fmt.Errorf("%s lies outside the project", p)
	}
	r, err := os.OpenRoot(w.root)
	if err != nil {
		return nil, "", err
	}
	return r, rel, nil
}

// errNoWiringRoot is the error of a wiring run that names no directory to
// write under.
var errNoWiringRoot = errors.New("agent wiring: no project root to write under")

// projectWrites writes and removes the files of one wiring run, beneath
// root. A dry run does neither, so the run reports what it would do and the
// tree stays as it is. Every read, write and removal goes through rootpath or
// an os.Root opened on root, so a symbolic link in the project that leads out
// of root is refused rather than followed.
type projectWrites struct {
	// ctx is the context the writes run under; nil is context.Background.
	ctx  context.Context
	dry  bool
	root string
}

// read reads one file.
func (w projectWrites) read(path string) ([]byte, error) {
	if w.root == "" {
		return nil, errNoWiringRoot
	}
	f, err := rootpath.OpenRegular(w.root, path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// write writes one file, creating the directories above it.
func (w projectWrites) write(path string, body []byte) error {
	if w.dry {
		return nil
	}
	return w.create(path, body)
}

// writeFile writes one file into a directory that exists.
func (w projectWrites) writeFile(path string, body []byte) error {
	return w.write(path, body)
}

// create writes one file beneath root through a file home rooted there
// (commitWithin): staged and renamed, never cut in place, so a file that is a
// hard link to another one leaves that other file alone.
func (w projectWrites) create(path string, body []byte) error {
	if w.root == "" {
		return errNoWiringRoot
	}
	ctx := w.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if err := commitWithin(ctx, w.root, path, func(out io.Writer) error {
		_, err := out.Write(body)
		return err
	}); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// remove removes one file.
func (w projectWrites) remove(path string) error {
	if w.dry {
		return nil
	}
	if w.root == "" {
		return errNoWiringRoot
	}
	return rootpath.Remove(w.root, path)
}
