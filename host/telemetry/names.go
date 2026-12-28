package telemetry

import (
	_ "embed"
	"encoding/json"
	"slices"
	"sync"
)

// Names lists the names that kapi ships and may send. kapi/usagenames writes
// them to names.json from the command tree, the registries and the manifests of
// our plugins. A name that is not in the list belongs to a project, to another
// plugin or to a person, and is never sent.
type Names struct {
	// Commands are the built-in commands, as dotted paths ("memory.import").
	Commands []string `json:"commands"`
	// Options are the options of the built-in commands, without dashes.
	Options []string `json:"options"`
	// Formats are the ids of the built-in formats.
	Formats []string `json:"formats"`
	// Flows are the ids of the built-in flows.
	Flows []string `json:"flows"`
	// MCPTools are the tools that kapi mcp serves itself.
	MCPTools []string `json:"mcp_tools"`
	// Plugins are the names in the manifests of our own plugins, by plugin.
	Plugins map[string]PluginNames `json:"plugins"`
}

// PluginNames lists what one of our plugins adds to kapi.
type PluginNames struct {
	Commands []string `json:"commands,omitempty"`
	MCPTools []string `json:"mcp_tools,omitempty"`
}

// ShippedNames returns the lists in names.json.
var ShippedNames = sync.OnceValue(func() Names {
	var n Names
	if err := json.Unmarshal(namesJSON, &n); err != nil {
		panic("telemetry: names.json: " + err.Error()) // embedded, and read by a test
	}
	return n
})

//go:embed names.json
var namesJSON []byte

// OtherPlugin replaces every name that a plugin outside our own list adds.
const OtherPlugin = "plugin"

// PluginCommand returns the name under which a plugin's command is sent:
// "bowrain.push" for a command of ours, OtherPlugin for any other.
func PluginCommand(plugin, command string) string {
	return pluginName(plugin, command, ShippedNames().Plugins[plugin].Commands)
}

// PluginMCPTool is PluginCommand for a tool that a plugin adds to kapi mcp.
func PluginMCPTool(plugin, tool string) string {
	return pluginName(plugin, tool, ShippedNames().Plugins[plugin].MCPTools)
}

func pluginName(plugin, name string, ours []string) string {
	if slices.Contains(ours, name) {
		return plugin + "." + name
	}
	return OtherPlugin
}

// withPlugins adds to own the names of our plugins that names selects, and the
// name that stands for every other plugin.
func withPlugins(own []string, names func(PluginNames) []string) []string {
	out := slices.Clone(own)
	for plugin, p := range ShippedNames().Plugins {
		for _, name := range names(p) {
			out = append(out, plugin+"."+name)
		}
	}
	return append(out, OtherPlugin)
}
