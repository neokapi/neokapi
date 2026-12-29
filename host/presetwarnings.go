package host

import (
	"fmt"
	"maps"
	"slices"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/termtext"
)

// hostSettings are the settings that the host reads in the preset of any tool,
// so no schema of a tool has them: the name of a saved key, and the term rules,
// which the terminology gate takes from every preset.
var hostSettings = []string{"credential", "term_rules"}

// maxKeyShown is how many characters of a key a warning shows.
const maxKeyShown = 60

// projectWarnings are the warnings about a kapi.yaml that need the tools and the
// installed plugins (project.HostWarnings).
func (a *App) projectWarnings(p *project.KapiProject) []string {
	return slices.Concat(a.presetWarnings(p), a.removedSettingWarnings(p), a.unusedKeyWarnings(p))
}

// unusedKeyWarnings reports each key of kapi.yaml that neither kapi nor an
// installed plugin has. While a plugin that the project lists is not installed in
// the version it needs, it reports none, because such a key can be a key of that
// plugin.
func (a *App) unusedKeyWarnings(p *project.KapiProject) []string {
	if a.PluginHost == nil || len(p.MissingRequires()) > 0 || !project.CheckPlugins(p, a.InstalledPluginList()).Satisfied {
		return nil
	}
	var warnings []string
	for _, path := range p.UnusedKeys() {
		warnings = append(warnings, termtext.Plain(path, maxKeyShown)+" has no effect. kapi has no setting with this name here, and no installed plugin uses it.")
	}
	return warnings
}

// removedSettingWarnings reports each setting of a format that an earlier kapi had
// and that this one ignores (format.RemovedParameterLister).
func (a *App) removedSettingWarnings(p *project.KapiProject) []string {
	var warnings []string
	look := func(at, name string, config map[string]any) {
		if len(config) == 0 {
			return
		}
		reader, err := a.FormatReg.NewReader(registry.FormatID(name))
		if err != nil {
			return // the command that reads the files reports an unknown format
		}
		lister, ok := reader.Config().(format.RemovedParameterLister)
		if !ok {
			return
		}
		for _, key := range slices.Sorted(maps.Keys(config)) {
			if slices.Contains(lister.RemovedParameters(), key) {
				warnings = append(warnings, fmt.Sprintf("%s.%s has no effect. The %s format no longer has this setting.", at, key, name))
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(p.Defaults.Formats)) {
		look("defaults.formats."+name+".config", name, p.Defaults.Formats[name].Config)
	}
	for i := range p.Collections {
		c := &p.Collections[i]
		at := "collections[" + c.Name + "]."
		if c.Format != nil {
			look(at+"format.config", c.Format.Name, c.Format.Config)
		}
		for _, item := range c.Content {
			if item.Format != nil {
				look(at+"content.format.config", item.Format.Name, item.Format.Config)
			}
		}
	}
	return warnings
}

// presetWarnings reports the mistakes in the tool presets of a project: an entry
// for a tool that kapi does not have, and a setting that the tool does not have.
// They are warnings, so an earlier kapi can load a kapi.yaml that has a tool or
// a setting of a later one.
func (a *App) presetWarnings(p *project.KapiProject) []string {
	warnings := a.presetWarningsAt("defaults.tools", p.Defaults.Tools)
	for _, locale := range slices.Sorted(maps.Keys(p.Defaults.Locales)) {
		warnings = append(warnings, a.presetWarningsAt("defaults.locales."+locale+".tools", p.Defaults.Locales[locale].Tools)...)
	}
	return warnings
}

func (a *App) presetWarningsAt(at string, presets map[string]map[string]any) []string {
	var warnings []string
	for _, name := range slices.Sorted(maps.Keys(presets)) {
		tool := registry.ToolID(name)
		if !a.ToolReg.Has(tool) {
			if !a.pluginHasTool(name) {
				warnings = append(warnings, fmt.Sprintf("%s.%s is not a known tool. %s", at, termtext.Plain(name, maxKeyShown), a.toolHint(name)))
			}
			continue
		}
		s := a.ToolReg.Schema(tool)
		if s == nil {
			continue
		}
		settings, complete := s.SettingNames()
		if !complete {
			continue
		}
		settings = append(settings, hostSettings...)
		for _, key := range slices.Sorted(maps.Keys(presets[name])) {
			if slices.Contains(settings, key) {
				continue
			}
			hint := fmt.Sprintf("`kapi tools schema %s` prints the settings.", name)
			if near, ok := project.ClosestKey(key, settings); ok {
				hint = fmt.Sprintf("Did you mean %s?", near)
			}
			warnings = append(warnings, fmt.Sprintf("%s.%s.%s is not a setting of %s. %s", at, name, termtext.Plain(key, maxKeyShown), name, hint))
		}
	}
	return warnings
}

// toolPlaces returns the tool with this name, and each setting of a tool with this
// name (project.ToolPlaces). When translate has the setting, it is the only one: a
// person who writes a setting of several tools beside the languages means it.
func (a *App) toolPlaces(key string) (tool string, settings []string) {
	if a.ToolReg.Has(registry.ToolID(key)) || a.pluginHasTool(key) {
		tool = key
	}
	names := a.ToolReg.Names()
	slices.Sort(names)
	for _, name := range names {
		s := a.ToolReg.Schema(name)
		if s == nil {
			continue
		}
		if known, _ := s.SettingNames(); slices.Contains(known, key) || name == "translate" && slices.Contains(hostSettings, key) {
			if name == "translate" {
				return tool, []string{"translate." + key}
			}
			settings = append(settings, string(name)+"."+key)
		}
	}
	return tool, settings
}

// toolHint is the second sentence of a warning about a tool that kapi does not
// have: the tool that was meant, else the command that lists them.
func (a *App) toolHint(name string) string {
	meant := ""
	if to, ok := registry.RenamedTool(registry.ToolID(name)); ok {
		meant = string(to)
	}
	var names []string
	for _, info := range a.ToolReg.ListWithSchemas() {
		names = append(names, string(info.Name))
		if meant == "" && slices.Contains(info.Aliases, name) {
			meant = string(info.Name)
		}
	}
	slices.Sort(names)
	if near, ok := project.ClosestKey(name, names); ok && meant == "" {
		meant = near
	}
	if meant == "" {
		return "`kapi tools list` prints the tools."
	}
	return fmt.Sprintf("Did you mean %s?", meant)
}

// pluginHasTool reports whether an installed plugin declares a tool with this
// name.
func (a *App) pluginHasTool(name string) bool {
	if a.PluginHost == nil {
		return false
	}
	for _, p := range a.PluginHost.Plugins() {
		for _, t := range p.Manifest.Capabilities.Tools {
			if t.Name == name {
				return true
			}
		}
	}
	return false
}
