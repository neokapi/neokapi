---
sidebar_position: 3
title: Write a tool
description: "Write a neokapi tool in Go: choose a handler, declare the settings, register the tool, test it, and run it with kapi exec and in a flow."
keywords: [tool, tool authoring, custom check, BaseTool, Annotate, Produce, Transform, parameter schema, ToolRegistry, RegisterWithSchema, SetConfigFactory, Go, neokapi]
---

# Write a tool

A tool works on each text of a document while the document passes through a flow. The
example on this page is a check that reports a text with too many exclamation marks.

You may not need Go:

| You want to | Use |
| --- | --- |
| Find or require a pattern in the text | The built-in [pattern check](/reference/checks/pattern-check) |
| Change or filter texts with a few lines of code | The [script step](/contribute/script-step), in JavaScript |
| Run a program you already have | The [`external-command`](/reference/tools/external-command) tool |
| Add tools to kapi from a repository of your own | A [plugin](/contribute/plugins) |
| Add a tool to neokapi, or to your own Go program | This page |

## Choose a handler {#tool-basics}

You build a tool on `tool.BaseTool` and set one handler for blocks. A block is one text,
such as a paragraph or a label. What the tool may write depends on the handler:

| Handler | Use it to | It may write |
| --- | --- | --- |
| `Annotate(tool.BlockView) error` | Check or describe a text | Findings, notes and properties |
| `Produce(tool.VariantView) error` | Write a translation | The target, and what `Annotate` may write |
| `Transform(tool.BlockView) (tool.EditPlan, error)` | Rewrite the original | Nothing by itself. It returns an edit plan, and the framework applies it |

Everything your tool does not handle passes through unchanged. To read other parts of the
stream, such as media or the start of a group, set one of the `Handle…Fn` fields too.

## The tool {#full-example-creating-a-custom-tool}

```go
package calm

import (
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/tool"
)

// Config holds the settings of the calm-check tool.
type Config struct {
	Max int `json:"max" schema:"title=Exclamation marks,description=How many one text may have,default=1,min=0"`
}

func (c *Config) ToolName() string { return "calm-check" }
func (c *Config) Reset()           { c.Max = 1 }
func (c *Config) Validate() error  { return nil }

// New returns a tool that reports a text with too many exclamation marks.
func New(cfg *Config) *tool.BaseTool {
	t := &tool.BaseTool{
		ToolName:        "calm-check",
		ToolDescription: "Reports a text with too many exclamation marks",
		Cfg:             cfg,
	}
	t.Annotate = func(b tool.BlockView) error {
		limit := t.Cfg.(*Config).Max
		n := strings.Count(b.SourceText(), "!")
		if !b.Translatable() || n <= limit {
			return nil
		}
		check.Annotate(b, "calm-check", []check.Finding{{
			Category: "punctuation",
			Message:  fmt.Sprintf("Exclamation marks: %d. Limit: %d.", n, limit),
		}})
		return nil
	}
	return t
}
```

`Translatable()` is false for text that has to stay as it is, such as code. A finding
reports by default. Set `Fails: true` to make it fail a check.

## Register it {#registering-with-registerwithschema}

```go
// Register adds the tool to a registry under its name.
func Register(reg *registry.ToolRegistry) {
	defaults := &Config{}
	defaults.Reset()
	reg.RegisterWithSchema("calm-check",
		func() tool.Tool { return New(defaults) },
		schema.FromStruct(defaults, schema.ToolMeta{
			ID:          "calm-check",
			DisplayName: "Calm check",
			Category:    schema.CategoryQuality,
			Cardinality: schema.Monolingual,
			Produces:    []schema.IOPort{schema.Port(model.OverlayCheck, model.SideSource)},
		}))

	// The settings of a flow step and the flags of `kapi exec` arrive here.
	reg.SetConfigFactory("calm-check", func(config map[string]any, _ string) (tool.Tool, error) {
		cfg := &Config{}
		cfg.Reset()
		if err := schema.ApplyConfig(config, cfg); err != nil {
			return nil, fmt.Errorf("calm-check: %w", err)
		}
		return New(cfg), nil
	})
}
```

| Part | Without it |
| --- | --- |
| `SetConfigFactory` | The tool always runs with its defaults, and the settings of a step are lost |
| `Produces` with `model.OverlayCheck` | `kapi exec` prints no findings |
| `Cardinality: schema.Monolingual` | The tool counts as one that compares two languages, and takes `--target-lang` |

A tool that writes or reads a translation gets the language of the run as the second
argument of the config factory. [The tool system](/contribute/architecture/engine/tool-system#locale-cardinality)
describes the kinds of tools and what each one declares.

To build the tool into kapi, call `Register` from `RegisterAll` in
[`core/tools/register.go`](https://github.com/neokapi/neokapi/blob/main/core/tools/register.go).
In a Go program of your own, call it on the registry you create with
`registry.NewToolRegistry()`.

## Test it {#test-it}

```go
func TestCalmCheck(t *testing.T) {
	reg := registry.NewToolRegistry()
	Register(reg)
	calm, err := reg.NewToolWithConfig("calm-check", map[string]any{"max": 0}, "")
	require.NoError(t, err)

	b := &model.Block{ID: "greeting", SourceLocale: "en", Translatable: true}
	b.SetSourceText("Your report is ready!")
	_, err = calm.(*tool.BaseTool).ApplyContext(t.Context(), &model.Part{Type: model.PartBlock, Resource: b})
	require.NoError(t, err)

	findings := check.Findings(tool.NewBlockView(b))
	require.Len(t, findings, 1)
	assert.Equal(t, "Exclamation marks: 1. Limit: 0.", findings[0].Message)
}
```

The test takes the tool from the registry, so it also covers the settings.
[Testing Strategy](/contribute/testing) describes the tests of the built-in tools.

## Run it {#run-it}

kapi makes a flag of each setting:

```text
$ kapi exec calm-check page.md --max 1
  outcome  rule                    location           message
  REPORTS  calm-check.punctuation  page.md:welcome/p  Exclamation marks: 2. Limit: 1.

0 failing, 1 reported · score 99/100
```

In a [flow](/contribute/flow-authoring), the settings go under `config`:

```yaml
flows:
  tidy:
    steps:
      - tool: calm-check
        config:
          max: 0
```

## Settings {#declaring-a-parameter-schema-with-struct-tags}

Each exported field of the config struct is a setting, except one with `schema:"-"`. Its
`json` tag is the name in `kapi.yaml`, in snake_case. The `schema` tag describes it for the
command line, for the forms in the apps, and for the [Tool Reference](/tools).

### Keys of the schema tag {#supported-struct-tag-keys}

| Key | Example | What it sets |
| --- | --- | --- |
| `title` | `title=Exclamation marks` | The label in a form |
| `description` | `description=How many one text may have` | The help text |
| `default` | `default=1` | The value that is shown as the default |
| `enum` | `enum=fast\|thorough` | The allowed values |
| `min`, `max` | `min=0` | The range of a number |
| `group` | `group=whitespace` | The section of the form it belongs to |
| `widget` | `widget=regexBuilder` | A special form field |
| `placeholder` | `placeholder=en` | The example text in an empty field |
| `path` | `path=file` | The setting is a file or a `directory`, so an agent may use only the folders you allow |
| `showIf` | `showIf=mode:fast` | The form shows the field only when another one has this value |
| `order` | `order=2` | The place in the form |

`default` is for display only. Set the same value in `Reset`.

### Types {#go-type-to-json-schema-type-mapping}

| Go | Schema |
| --- | --- |
| `bool` | `boolean` |
| `string` | `string` |
| `int`, `int64`, `uint` | `integer` |
| `float32`, `float64` | `number` |
| `[]T` | `array` |
| `map`, `struct` | `object` |

Fields with an interface, a function or a channel are left out.

## When one text at a time is not enough {#overriding-process}

To collect something over a whole document, or to send out more parts than come in, embed
`tool.BaseTool` in a type of your own and write its `Process` method. Watch `ctx` on every
receive and every send, or a cancelled run hangs:

```go
type Counter struct{ tool.BaseTool }

func (c *Counter) Process(ctx context.Context, in <-chan *model.Part, out chan<- *model.Part) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part, ok := <-in:
			if !ok {
				return nil // The document has ended.
			}
			select {
			case out <- part:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}
```

Leave `out` open: the executor closes it. A tool that needs the results of earlier runs in a
project implements [`SessionTool`](/contribute/interfaces#sessiontool-random-access-to-project-block-state).

## Related {#related}

- [YAML Flow Authoring](/contribute/flow-authoring): put tools in order.
- [Interface Reference](/contribute/interfaces): the Go interfaces behind this page.
- [The tool system](/contribute/architecture/engine/tool-system): what each handler may do, and why.
