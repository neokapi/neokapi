---
sidebar_position: 3
title: Tool Authoring with Parameter Schemas
description: "How to build a neokapi tool with a JSON Schema parameter definition so the CLI and desktop UI can auto-generate configuration forms: embedding BaseTool, setting handler functions, and registering with the tool registry."
keywords: [tool authoring, BaseTool, parameter schema, JSON Schema, Go, neokapi, pipeline stage]
---

# Creating Tools with Parameter Schemas

You build a tool on `tool.BaseTool` and declare its parameters in a config struct.
The CLI and the desktop UI generate configuration forms from that schema and
validate user input against it.

## Tool basics {#tool-basics}

Every tool is built on `tool.BaseTool`. For Blocks (the unit of text) a
tool sets exactly one capability-typed handler, and the view it receives bounds
what it may write ([the tool system](architecture/engine/tool-system.md)): `Annotate(BlockView)` reads source and target and
writes only overlays, annotations, and properties; `Produce(VariantView)`
writes the target; `Transform(BlockView)` returns an edit plan that the
framework applier uses to rewrite the source. Each view
carries only the writes its handler may make: an annotator has no target setter
to call, and a transformer holds no source setter. Other
Part types (Data, Media, Layer, Group) use the untyped `Handle*Fn` fields. Parts
you don't handle pass through unchanged; a handler returns an `error` (and may
call `v.Drop()` to remove the block from the stream).

```go
package mytool

import (
    "strings"

    "github.com/neokapi/neokapi/core/model"
    "github.com/neokapi/neokapi/core/tool"
)

func NewMyTool(cfg *MyToolConfig) *tool.BaseTool {
    t := &tool.BaseTool{
        ToolName:        "my-tool",
        ToolDescription: "Does something useful",
        Cfg:             cfg,
    }
    // A tool declares its capability by which block handler it sets: the
    // parameter type bounds what it may write ([the tool system](architecture/engine/tool-system.md)):
    //   Annotate(BlockView):  read-only: overlays / annotations / properties
    //   Produce(VariantView): writes the target; source stays read-only
    //   Transform(BlockView): edit producer: returns an EditPlan the
    //                         framework applier applies to the source
    // This tool writes a target, so it sets Produce.
    t.Produce = func(v tool.VariantView) error {
        if !v.Translatable() {
            return nil // pass through
        }
        conf := t.Cfg.(*MyToolConfig)
        text := v.SourceText()
        if conf.Uppercase {
            text = strings.ToUpper(text)
        }
        v.SetTargetText(model.LocaleID(conf.TargetLocale), text)
        return nil
    }
    return t
}
```

## Declaring a parameter schema with struct tags {#declaring-a-parameter-schema-with-struct-tags}

Define a config struct with exported fields. The `schema` struct tag controls how each field appears in the generated schema:

```go
type MyToolConfig struct {
    TargetLocale string `json:"target_locale" schema:"description=Target locale for output"`
    Uppercase    bool   `json:"uppercase"    schema:"description=Convert text to uppercase,default=false"`
    MaxLength    int    `json:"maxLength"    schema:"description=Maximum output length (0 = unlimited),default=0"`
    Mode         string `json:"mode"         schema:"description=Processing mode,enum=fast|thorough|balanced,default=balanced"`
}
```

### Supported struct tag keys {#supported-struct-tag-keys}

| Key           | Example                     | Purpose                          |
| ------------- | --------------------------- | -------------------------------- |
| `description` | `description=Target locale` | Human-readable field description |
| `default`     | `default=true`              | Default value                    |
| `enum`        | `enum=fast\|thorough`       | Allowed values (pipe-separated)  |
| `min`         | `min=0`                     | Minimum numeric value            |
| `max`         | `max=100`                   | Maximum numeric value            |
| `widget`      | `widget=regexBuilder`       | UI widget hint                   |
| `placeholder` | `placeholder=en`            | Input placeholder text           |
| `group`       | `group=validation`          | Parameter group ID               |

### Go type to JSON Schema type mapping {#go-type-to-json-schema-type-mapping}

| Go type                      | JSON Schema type |
| ---------------------------- | ---------------- |
| `bool`                       | `boolean`        |
| `string`                     | `string`         |
| `int`, `int64`, `uint`, etc. | `integer`        |
| `float32`, `float64`         | `number`         |
| `[]T`                        | `array`          |
| `map`, `struct`              | `object`         |

`schema.FromStruct()` skips interface, function and channel fields.

## How schema.FromStruct() works {#how-schemafromstruct-works}

The `schema.FromStruct()` function uses Go reflection to inspect a config struct and produce a `ComponentSchema`:

```go
import "github.com/neokapi/neokapi/core/schema"

s := schema.FromStruct(&MyToolConfig{}, schema.ToolMeta{
    ID:          "my-tool",
    Category:    "transform",
    DisplayName: "My Tool",
})
```

The function:

1. Iterates over exported struct fields
2. Maps Go types to JSON Schema types
3. Parses `schema` struct tags for metadata (description, default, enum, widget, etc.)
4. Extracts `group` tags to build `ui:groups` for the UI
5. Uses `json` struct tags for field names, falling back to the field name in snake_case (`FillIfTargetIsEmpty` becomes `fill_if_target_is_empty`). Config keys are snake_case; a `json` tag must be too
6. Generates a `ComponentSchema` with `toolMeta` metadata

### Parameter groups {#parameter-groups}

Fields with a `group` tag are organized into collapsible sections in the UI:

```go
type CheckConfig struct {
    CheckLeadingWS  bool `schema:"description=Check leading whitespace,default=true,group=whitespace"`
    CheckTrailingWS bool `schema:"description=Check trailing whitespace,default=true,group=whitespace"`
    CheckEmptyTarget bool `schema:"description=Check empty translations,default=true,group=content"`
}
```

This produces two collapsible groups ("Whitespace" and "Content") in the generated form.

## Registering with RegisterWithSchema() {#registering-with-registerwithschema}

Use `RegisterWithSchema()` instead of `Register()` to include the schema in the
registry, and pair it with `SetConfigFactory()` so a YAML step's `config:` map
is passed to the tool. The plain factory builds a tool with default config; the
config factory receives the step's map and the run's target language, decodes
the map into the config struct, and builds the tool from that. Without it, a
step's `config:` is discarded, because the registry can then call only the
plain factory. The framework's own tools are tested against this invariant:

```go
import (
    "bytes"
    "encoding/json"

    "github.com/neokapi/neokapi/core/registry"
    "github.com/neokapi/neokapi/core/schema"
    "github.com/neokapi/neokapi/core/tool"
)

func RegisterAll(reg *registry.ToolRegistry) {
    reg.RegisterWithSchema("my-tool", func() tool.Tool {
        return NewMyTool(&MyToolConfig{})
    }, toolSchema(&MyToolConfig{}, "my-tool", "My Tool", "transform"))

    // Called for a YAML step (or `kapi exec my-tool --flag ...`): the map holds
    // the step's config keys, targetLang the run's --target-lang.
    reg.SetConfigFactory("my-tool", func(config map[string]any, targetLang string) (tool.Tool, error) {
        cfg := &MyToolConfig{TargetLocale: targetLang}
        if err := decodeConfig(config, cfg); err != nil {
            return nil, err
        }
        return NewMyTool(cfg), nil
    })
}

// decodeConfig maps config keys onto the struct by its json tags and rejects
// keys the struct does not declare.
func decodeConfig(config map[string]any, into any) error {
    raw, err := json.Marshal(config)
    if err != nil {
        return err
    }
    dec := json.NewDecoder(bytes.NewReader(raw))
    dec.DisallowUnknownFields()
    return dec.Decode(into)
}

// Helper to reduce boilerplate
func toolSchema(cfg any, id, displayName, category string) *schema.ComponentSchema {
    return schema.FromStruct(cfg, schema.ToolMeta{
        ID:          id,
        Category:    category,
        DisplayName: displayName,
    })
}
```

Once registered with a schema:

- `kapi tools` shows the tool with its description and category
- The web UI renders a dynamic configuration form (via `FilterConfigEditor` / `SchemaConfigEditor`)
- The CLI can validate tool config before execution
- `reg.Schema("my-tool")` returns the schema for programmatic access

## Full example: creating a custom tool {#full-example-creating-a-custom-tool}

This tool wraps text in a prefix and a suffix, and declares both as parameters:

```go
package wraptext

import (
    "bytes"
    "encoding/json"
    "fmt"

    "github.com/neokapi/neokapi/core/model"
    "github.com/neokapi/neokapi/core/registry"
    "github.com/neokapi/neokapi/core/schema"
    "github.com/neokapi/neokapi/core/tool"
)

// Config
type WrapTextConfig struct {
    Prefix       string `json:"prefix"       schema:"description=Text prepended to each block,default=["`
    Suffix       string `json:"suffix"       schema:"description=Text appended to each block,default=]"`
    TargetLocale string `json:"target_locale" schema:"description=Target locale,placeholder=en"`
    SourceOnly   bool   `json:"sourceOnly"   schema:"description=Wrap source text only,default=false"`
}

func (c *WrapTextConfig) ToolName() string { return "wrap-text" }
func (c *WrapTextConfig) Reset()           { c.Prefix = "["; c.Suffix = "]" }

// Tool
func NewWrapTextTool(cfg *WrapTextConfig) *tool.BaseTool {
    t := &tool.BaseTool{
        ToolName:        "wrap-text",
        ToolDescription: "Wraps block text with prefix and suffix",
        Cfg:             cfg,
    }
    // It can rewrite the source (SourceOnly), so it sets Transform. A
    // transformer is a read-only edit producer: it returns an EditPlan and the
    // framework applier performs the rewrite, applying the edits and rebasing
    // surviving run-anchored overlays. The structured Edits (here two pure
    // insertions) are what lets the applier rebase rather than drop overlays.
    t.Transform = func(v tool.BlockView) (tool.EditPlan, error) {
        conf := t.Cfg.(*WrapTextConfig)
        text := v.SourceText()
        wrapped := fmt.Sprintf("%s%s%s", conf.Prefix, text, conf.Suffix)
        var plan tool.EditPlan
        if conf.SourceOnly {
            n := len([]rune(text))
            plan.NewRuns = []model.Run{{Text: &model.TextRun{Text: wrapped}}}
            plan.Edits = []model.RunEdit{
                {Start: 0, End: 0, NewLen: len([]rune(conf.Prefix))}, // insert prefix
                {Start: n, End: n, NewLen: len([]rune(conf.Suffix))}, // append suffix
            }
        } else {
            plan.SetTarget(model.LocaleID(conf.TargetLocale),
                []model.Run{{Text: &model.TextRun{Text: wrapped}}})
        }
        return plan, nil
    }
    return t
}

// Registration
func Register(reg *registry.ToolRegistry) {
    s := schema.FromStruct(&WrapTextConfig{}, schema.ToolMeta{
        ID:          "wrap-text",
        Category:    "transform",
        DisplayName: "Wrap Text",
    })
    reg.RegisterWithSchema("wrap-text", func() tool.Tool {
        return NewWrapTextTool(&WrapTextConfig{Prefix: "[", Suffix: "]"})
    }, s)
    // Without this, the `config:` block of a YAML step is never passed to the tool.
    reg.SetConfigFactory("wrap-text", func(config map[string]any, targetLang string) (tool.Tool, error) {
        cfg := &WrapTextConfig{TargetLocale: targetLang}
        cfg.Reset()
        raw, err := json.Marshal(config)
        if err != nil {
            return nil, err
        }
        dec := json.NewDecoder(bytes.NewReader(raw))
        dec.DisallowUnknownFields()
        if err := dec.Decode(cfg); err != nil {
            return nil, fmt.Errorf("wrap-text: %w", err)
        }
        return NewWrapTextTool(cfg), nil
    })
}
```

Use the tool from the CLI:

```bash
kapi exec wrap-text input.json --target-lang fr --prefix ">> " --suffix " <<"
```

Or in a YAML flow:

```yaml
steps:
  - tool: wrap-text
    config:
      prefix: ">> "
      suffix: " <<"
```

The run's `--target-lang` is passed to the tool through the config factory's
`targetLang` argument, so the step declares no locale of its own.

`kapi exec` offers `--target-lang` from the tool's locale contract, and
`--source-lang` on every tool. `wrap-text` declares no `Cardinality`, so it is
treated as bilingual and takes a target language. A tool that works on the
source alone declares `Cardinality: schema.Monolingual`, and its command offers
no `--target-lang`. A monolingual tool that also works on a target when the run
names one adds `Accepts: []string{schema.AcceptsTargetLanguage}`, and one whose
result depends on the source language adds `schema.AcceptsSourceLanguage`. See
[locale cardinality](/contribute/architecture/engine/tool-system#locale-cardinality).

## Related {#related}

- [The tool system](/contribute/architecture/engine/tool-system): the handler views, locale cardinality and side effects.
- [YAML Flow Authoring](/contribute/flow-authoring): placing a tool in a flow.
- [Interface Reference](/contribute/interfaces): the `Tool` and `BaseTool` definitions.
- [Testing Strategy](/contribute/testing): how tools are tested.
