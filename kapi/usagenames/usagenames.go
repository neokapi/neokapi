package usagenames

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/plugin/manifest"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/telemetry"

	// The MCP tools that the kapi binary adds register themselves on import.
	_ "github.com/neokapi/neokapi/kapi/mcptools"
)

// File is the path of the lists below the repository root.
const File = "host/telemetry/names.json"

// manifests are the manifests of our own plugins, below the repository root.
var manifests = []string{"bowrain/plugin/cmd/kapi-bowrain/manifest.json", "plugins/*/manifest.json"}

// Write writes the lists to File below root.
func Write(root string) error {
	data, err := JSON(root)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, File), data, 0o644)
}

// JSON returns the content of File for the programs and manifests below root.
func JSON(root string) ([]byte, error) {
	names, err := collect(root)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(names); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func collect(root string) (telemetry.Names, error) {
	app := &cli.App{}
	app.InitRegistries()
	kapi := &cobra.Command{Use: "kapi"}
	cli.AddPersistentFlags(app, kapi)
	kapi.AddCommand(cli.KapiCommandSet(app)...)

	commands, options := map[string]bool{}, map[string]bool{}
	walk(kapi, "", commands, options)

	names := telemetry.Names{
		Commands: slices.Sorted(maps.Keys(commands)),
		Options:  slices.Sorted(maps.Keys(options)),
		Flows:    slices.Sorted(maps.Keys(host.BuiltinFlowNames())),
		Plugins:  map[string]telemetry.PluginNames{},
	}
	formats := map[string]bool{}
	for _, id := range slices.Concat(app.FormatReg.ReaderNames(), app.FormatReg.WriterNames()) {
		formats[string(id)] = true
	}
	names.Formats = slices.Sorted(maps.Keys(formats))

	tools, err := host.MCPToolNames(context.Background(), app)
	if err != nil {
		return names, fmt.Errorf("list the MCP tools: %w", err)
	}
	names.MCPTools = tools

	for _, pattern := range manifests {
		paths, err := filepath.Glob(filepath.Join(root, pattern))
		if err != nil {
			return names, err
		}
		if len(paths) == 0 {
			return names, fmt.Errorf("no plugin manifest matches %s", pattern)
		}
		for _, path := range paths {
			if err := addPlugin(names.Plugins, path); err != nil {
				return names, err
			}
		}
	}
	return names, nil
}

// walk records the dotted path of every command below cmd and the name of
// every option, the hidden ones included.
func walk(cmd *cobra.Command, path string, commands, options map[string]bool) {
	if path != "" {
		commands[path] = true
	}
	add := func(f *pflag.Flag) { options[f.Name] = true }
	cmd.Flags().VisitAll(add)
	cmd.PersistentFlags().VisitAll(add)
	for _, sub := range cmd.Commands() {
		walk(sub, strings.TrimPrefix(path+"."+sub.Name(), "."), commands, options)
	}
}

// addPlugin records the commands and MCP tools in the manifest at path. A
// plugin that adds neither has no entry.
func addPlugin(plugins map[string]telemetry.PluginNames, path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	m, err := manifest.Parse(data)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	var p telemetry.PluginNames
	for _, c := range m.Capabilities.Commands {
		p.Commands = append(p.Commands, c.Name)
		p.Commands = append(p.Commands, subcommands(c.Name, c.Subcommands)...)
	}
	for _, t := range m.Capabilities.MCPTools {
		p.MCPTools = append(p.MCPTools, t.Name)
	}
	if len(p.Commands)+len(p.MCPTools) == 0 {
		return nil
	}
	slices.Sort(p.Commands)
	slices.Sort(p.MCPTools)
	plugins[m.Plugin] = p
	return nil
}

func subcommands(path string, subs []manifest.Subcommand) []string {
	var out []string
	for _, s := range subs {
		sub := path + "." + s.Name
		out = append(append(out, sub), subcommands(sub, s.Subcommands)...)
	}
	return out
}
