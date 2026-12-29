package host

import (
	"fmt"
	"sync"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/preset"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
)

var (
	builtinPresetReg     *preset.PresetRegistry
	builtinPresetRegOnce sync.Once
)

// builtinPresetRegistry returns the process-wide built-in preset registry,
// built once. The registry of preset definitions is static (RegisterBuiltins),
// so the five reader-config sites no longer each rebuild it per call.
func builtinPresetRegistry() *preset.PresetRegistry {
	builtinPresetRegOnce.Do(func() {
		reg := preset.NewPresetRegistry()
		preset.RegisterBuiltins(reg)
		builtinPresetReg = reg
	})
	return builtinPresetReg
}

// resolveFormatRef parses a format ref ("name[@engine][@version][:preset]")
// and returns the registry format name plus the merged preset config — nil
// when the ref names no preset. An engine in the ref, or one the recipe pins
// for the format, selects that engine's format (formatRefName); the preset
// is resolved against the format the ref names. The preset registry is the
// cached built-in one.
func (a *App) resolveFormatRef(fmtRef string) (string, map[string]any, error) {
	ref := preset.ParseFormatRef(fmtRef)
	name, err := a.formatRefName(ref)
	if err != nil {
		return "", nil, err
	}
	if !ref.IsPreset() {
		return name, nil, nil
	}
	resolver := preset.NewConfigResolver(builtinPresetRegistry(), a.SchemaReg)
	cfg, err := resolver.ResolveFormatConfig(preset.ParseFormatRef(name).Name, ref.Preset, nil, nil)
	if err != nil {
		return "", nil, fmt.Errorf("resolve format config: %w", err)
	}
	return name, cfg, nil
}

// NewConfiguredReader creates a reader for a format ref (optionally carrying a
// preset) and applies the merged preset config through applyFormatConfig, which
// strips the reserved output.* writer keys — the step the MCP copy skipped, so
// reserved keys reached the reader. It returns the reader and the registry
// format name.
func (a *App) NewConfiguredReader(fmtRef string) (format.DataFormatReader, string, error) {
	registryName, cfg, err := a.resolveFormatRef(fmtRef)
	if err != nil {
		return nil, "", err
	}
	reader, err := a.FormatReg.NewReader(registry.FormatID(registryName))
	if err != nil {
		return nil, "", fmt.Errorf("no reader for format %q: %w", fmtRef, err)
	}
	if err := applyFormatConfig(reader, cfg); err != nil {
		return nil, "", fmt.Errorf("apply format config: %w", err)
	}
	return reader, registryName, nil
}

// underPreset returns cfg, the project's configuration for the format of fmtRef,
// with the configuration of the preset in fmtRef over it. fmtRef is the reference
// that --format sets, and a preset in it takes priority over kapi.yaml. A
// reference that does not resolve leaves cfg as it is, and NewConfiguredReader
// returns the error for it.
func (a *App) underPreset(cfg map[string]any, fmtRef string) map[string]any {
	_, over, err := a.resolveFormatRef(fmtRef)
	if err != nil || len(over) == 0 {
		return cfg
	}
	return preset.DeepMerge(cfg, over)
}

// configureRunReader applies to the reader of a run the configuration of a preset
// (presetCfg) and the project's configuration for the format and the content
// item. See applyInPriority for their order.
func (a *App) configureRunReader(reader format.DataFormatReader, presetCfg map[string]any, formatName string, item *project.ContentItem) error {
	return a.applyInPriority(func() error {
		if err := applyFormatConfig(reader, presetCfg); err != nil {
			return fmt.Errorf("apply format config: %w", err)
		}
		return nil
	}, func(pctx *project.ProjectContext) error {
		if err := pctx.ConfigureReaderFor(reader, formatName, item); err != nil {
			return fmt.Errorf("apply project format config: %w", err)
		}
		return nil
	})
}

// configureRunWriter is configureRunReader for the writer of a run: the shared
// output options and the format's own serialization keys.
func (a *App) configureRunWriter(writer format.DataFormatWriter, presetCfg map[string]any, formatName string, item *project.ContentItem) error {
	return a.applyInPriority(func() error {
		if err := applyWriterOutputConfig(writer, presetCfg); err != nil {
			return fmt.Errorf("apply writer output config: %w", err)
		}
		return nil
	}, func(pctx *project.ProjectContext) error {
		if err := pctx.ConfigureWriterFor(writer, formatName, item); err != nil {
			return fmt.Errorf("apply project writer config: %w", err)
		}
		return nil
	})
}

// applyInPriority runs applyPreset, and applyProject in a project. The one that
// takes priority runs last: a preset that --format sets over the project, and the
// project over a preset in a format reference of its own.
func (a *App) applyInPriority(applyPreset func() error, applyProject func(*project.ProjectContext) error) error {
	inProject := func() error {
		if a.ProjectContext == nil {
			return nil
		}
		return applyProject(a.ProjectContext)
	}
	first, last := applyPreset, inProject
	if a.FormatFlag != "" {
		first, last = inProject, applyPreset
	}
	if err := first(); err != nil {
		return err
	}
	return last()
}

// mergedFormatConfig returns the format config the project declares for a
// content item: defaults.formats[<format>].config overlaid by the item's own
// format.config (item wins per key). nil when nothing is configured.
func mergedFormatConfig(proj *project.KapiProject, formatName string, item *project.ContentItem) map[string]any {
	if proj == nil {
		return nil
	}
	return project.MergeFormatConfig(proj.Defaults.Formats, formatName, item)
}

// applyFormatConfig applies a merged config map onto a reader's typed
// config, stripping the reserved output.* writer options first (readers
// normalize BOM/charset/newlines at parse time; the output options only
// concern writers). A nil/empty map is a no-op; readers without a Config are
// skipped. It needs only the config facet of a reader, so it takes
// format.Configurable rather than the full DataFormatReader.
func applyFormatConfig(reader format.Configurable, cfg map[string]any) error {
	return project.ApplyReaderConfig(reader, cfg)
}

// applyWriterOutputConfig applies a merged config map onto a writer: the
// reserved output.* options (output.bom, output.newline, output.encoding) that
// every writer embedding format.BaseFormatWriter understands, plus the
// format-specific serialization keys for a writer exposing its typed config.
func applyWriterOutputConfig(writer format.DataFormatWriter, cfg map[string]any) error {
	return project.ApplyWriterConfig(writer, cfg)
}
