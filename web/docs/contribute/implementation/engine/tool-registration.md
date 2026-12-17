---
sidebar_position: 13
id: tool-registration
title: "Note: Tool metadata, schemas and registration (core/schema, core/registry)"
description: The ToolMeta and IOPort field listings, the stand-off type constants, the flow locale resolver, the ComponentSchema type and its struct tags, the registration calls for tools and tool groups, and the content-immutability backstop.
keywords: [ToolMeta, IOPort, ComponentSchema, SchemaProvider, ToolRegistry, RegisterGroup, ResolveFlowLocales, immutability backstop, implementation note]
architecture: ../../architecture/engine/tool-system.md
---

# Tool metadata, schemas and registration

Implements [the tool system](../../architecture/engine/tool-system.md).

## ToolMeta {#toolmeta}

```go
// core/schema/schema.go
type IOPort struct {
    Type     string     // overlay type, annotation type, or "target"/"source"
    Side     model.Side // source | target
    Optional bool       // consumed: degrades without it, does more with it
    Layer    string     // segmentation granularity; "" = primary
}

// PortTarget is the committed Target; PortSource is a rewritten source.
const (
    PortTarget = "target"
    PortSource = "source"
)

type ToolMeta struct {
    ID          string
    Category    string // one of the six canonical categories above
    DisplayName string
    Description string
    Tags        []string

    // Requires declares external resources the tool needs at runtime:
    // "target-language", "source-language", "memory", "terms", "credentials",
    // "retryable". A tool that declares one and does not get it cannot run.
    Requires []string

    // Accepts declares optional resources the tool uses when the run has them
    // ("memory", "target-language", "source-language"). A tool that declares
    // one and does not get it still runs.
    Accepts []string

    // Cardinality declares how many locales the tool operates on per execution.
    Cardinality LocaleCardinality

    // DefaultLocale is an optional default for monolingual and bilingual tools.
    DefaultLocale model.LocaleID

    // Consumes / Produces are the IO contract. Non-Optional consumed
    // ports are hard requirements the flow validator enforces.
    Consumes []IOPort
    Produces []IOPort

    // SideEffects lists external systems this tool reads from or writes to.
    SideEffects []SideEffect

    // Recoverable marks a transformer that vaults the originals it removes
    // and restores them later (redaction); the placement pass holds it to
    // the remote-egress rule.
    Recoverable bool

    WritesOutput          bool     // CLI adds -o/--output when true
    DefaultParallelBlocks int      // concurrency for IO-bound tools
    Aliases               []string // alternative CLI command names
    Internal              bool     // withheld from kapi exec, kapi tools and MCP; still a flow step
}
```

## Stand-off type constants {#stand-off-type-constants}

```go
// Positional layers (Block.Overlays): core/model/overlay.go
const (
    OverlaySegmentation  OverlayType = "segmentation"
    OverlayTerm          OverlayType = "term"
    OverlayEntity        OverlayType = "entity"
    OverlayCheck            OverlayType = "qa"
    OverlayAlignment     OverlayType = "alignment"
    OverlayTermCandidate OverlayType = "term-candidate"
)

// Block-scoped metadata (Block.Annotations): core/model/annotation_access.go
const (
    AnnoNote           = "note"
    AnnoAltTranslation = "alt-translation"
    AnnoMemoryMatch    = "tm-match"
    AnnoWordCount      = "word-count"
    AnnoVoice          = "voice"
    // …char-count, seg-count, comparison, repetition, entity-mapping,
    //   term-enforcement, scoping-report
)
```

## Flow locale resolution {#flow-locale-resolution}

```go
func ResolveFlowLocales(
    spec *StepsSpec,
    toolInfos map[registry.ToolID]registry.ToolInfo,
    sourceLocale string,
    projectTargets []string,
) [][]string
```

The runner passes the flow's `*StepsSpec` and a map from `registry.ToolID` to
`registry.ToolInfo`. Each `ToolInfo` contains the tool's cardinality and
default-locale metadata.

## Parameter schemas {#parameter-schemas}

Tools declare parameter schemas via the `tool.SchemaProvider` interface with
`ComponentSchema` in the `core/schema/` package:

```go
type SchemaProvider interface {
    Schema() *schema.ComponentSchema
}

type ComponentSchema struct {
    ID          string                    // "$id"
    Version     string                    // "$version"
    Title       string
    Description string
    Type        string                    // "object"
    ToolMeta    *ToolMeta                 // tool identity (see above)
    Groups      []ParameterGroup          // UI groupings ("ui:groups")
    StepMeta    *StepMeta                 // bridge step metadata, when applicable
    Properties  map[string]PropertySchema // parameter definitions
    RawJSON     json.RawMessage           // full schema access
}
```

`schema.FromStruct(cfg, meta)` generates a `ComponentSchema` by reflecting on a
Go struct. It supports struct tags for additional metadata:

```go
type PseudoConfig struct {
    ExpansionPercent int    `schema:"description=Text expansion percentage,min=0,max=200"`
    Prefix           string `schema:"description=Prefix for pseudo text"`
    Suffix           string `schema:"description=Suffix for pseudo text"`
    InternalField    string `schema:"-"` // excluded from schema
}
```

`schema.ApplyConfig()` converts `map[string]any` configuration (from flow YAML)
into a typed struct through a JSON round-trip.

## Registration {#registration}

Tools register into a `registry.ToolRegistry` with a name, factory function, and
optional parameter schema:

```go
reg.RegisterWithSchema("pseudo-translate", func() tool.Tool {
    return NewPseudoTranslateTool(&PseudoConfig{Prefix: "▒ ", Suffix: " ▒", TargetLocale: "qps"})
}, toolSchema(&PseudoConfig{Prefix: "▒ ", Suffix: " ▒"},
   toolMeta("pseudo-translate", "Pseudo Translate", schema.CategoryTranslation, ...)))
```

The factory is a zero-argument `func() tool.Tool` (`registry.ToolFactory`). It
returns a tool built from a default config and has no error return. A separate
config factory (`SetConfigFactory`) builds the tool from a config map when flow
YAML overrides the defaults.

`RegisterAll(reg)` in `core/tools/register.go` registers all built-in tools.
`aitools.RegisterAll` and `mttools.RegisterAll` (`core/ai/tools`,
`core/mt/tools`) register the model-backed tools separately. The app calls them
together with the built-in registration during startup. Each model-backed tool
registers a default offline factory and a config factory. The real provider is
resolved from the config map, which contains the credentials, when the tool is
created. Registration does not resolve it
([Model and translation providers](../../architecture/engine/model-providers.md)).

## Tool groups {#tool-groups}

```go
reg.RegisterGroup(registry.ToolGroupDef{
    Name:          "segmentation",
    Discriminator: "engine",                  // the config key that selects the member
    Default:       "srx",
    Common:        commonSchema,              // discriminator + shared options + ToolMeta
    Members:       members,                   // each: Name, Label, Description, own Schema
    ConfigFactory: NewSegmentationFromConfig, // dispatches on the discriminator
})
```

## The immutability backstop {#the-immutability-backstop}

The read views return the block's live run slices. Go cannot make these deeply
immutable without copying them. A **backstop** in `BaseTool`'s block dispatch
therefore hashes the content of the source and targets before and after each
handler. It returns an error if a handler edited a surface that its capability
forbids. This catches in-place edits made through the shared slices.

Hashing every block twice per handler is a development and test aid, so the
check is **off unless a caller enables it**:

- An executor enables it for a whole run with `flow.WithImmutabilityCheck`.
- Any dispatch path enables it per context with `tool.WithImmutabilityCheck`.
- The tool, tools and flow test suites enable it for every test.

`change.ApplyBlock` also checks every overlay span that *remains* on an edition
it rewrites. Each span must resolve **in bounds** against the new runs, on the
source and on every target. A rebase that leaves an overlay pointing outside
the runs is rejected. This check always runs.
