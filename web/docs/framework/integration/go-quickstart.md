---
sidebar_position: 1
slug: /framework/go-quickstart
title: Use neokapi from Go
description: "Generate a test message catalog in Go and check that JSON keys and placeholders survive the text change."
keywords: [neokapi, go library, quickstart, framework, content model, JSON, pseudo-translation]
---

# Use neokapi from Go

You want to see whether your storefront can display longer labels before you
have translations. Generate a test catalog in the `qps` pseudo-locale. Load it
in your app and check that the labels fit and the greeting still shows the
customer's name.

In the JSON below, `account.greeting` identifies the message. Your app supplies
a value for `{name}` when it displays the greeting. Only the words around the
placeholder should change.

## Run the example {#install}

From a checkout of neokapi, run the
[preview example](https://github.com/neokapi/neokapi/tree/main/examples/go-preview)
at the repository root.

```bash
CGO_ENABLED=0 go run ./examples/go-preview
```

You can also copy the program below into `main.go` in an empty directory.
Use a Go toolchain compatible with the framework's
[go.mod](https://github.com/neokapi/neokapi/blob/main/go.mod).
These commands create a standalone module and run the program with the Go
implementations of its dependencies. The preview needs no project or model
provider.

```bash
go mod init example.com/preview
go mod tidy
CGO_ENABLED=0 go run .
```

## Make a preview catalog {#a-complete-program}

The program passes an in-memory catalog to the JSON reader and writes the
result to standard output. The file name identifies the input in diagnostics.
You can pass an open file or a response body to `preview` in place of the
string reader.

```go
// Command go-preview prints a test catalog for checking a storefront layout.
package main

import (
	"context"
	"io"
	"log"
	"os"
	"strings"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/tools"
)

const catalog = `{
  "nav": {"home": "Home"},
  "account": {"greeting": "Hi, {name}!"}
}
`

func main() {
	if err := preview(context.Background(), strings.NewReader(catalog), os.Stdout); err != nil {
		log.Fatal(err)
	}
}

func preview(ctx context.Context, in io.Reader, out io.Writer) error {
	reg := registry.NewFormatRegistry()
	formats.RegisterAll(reg)
	runner := flow.NewFileRunner(flow.FileRunnerConfig{
		FormatReg:    reg,
		SourceLocale: "en",
	})

	const locale = "qps"
	pseudo, err := tools.NewPseudoTranslateFromConfig(nil, locale)
	if err != nil {
		return err
	}
	return runner.RunStream(ctx, "preview", []tool.Tool{pseudo},
		in, "messages.json", "json", out, locale)
}
```

Compare the output with the input.

```json
{
  "nav": {"home": "▒ Ĥöḿé ▒"},
  "account": {"greeting": "▒ Ĥî, {name}! ▒"}
}
```

The keys keep their spelling and nesting. The markers around each value make
the test messages visible. The app can still substitute a name for `{name}`.
If the greeting clips, inspect the width of its container. If the name appears
as literal braces, check how the app formats the message.

## How the preview works {#what-each-piece-is}

1. The [format registry](/framework/formats) supplies a reader and a writer for
   `json`. The reader extracts each message as a [block](/framework/content-model)
   and records the surrounding JSON structure.
2. The [tool](/framework/tools) adds a `qps` edition to each message in this
   catalog. It accents letters and adds markers. To test extra width, replace
   `nil` in the tool configuration with `map[string]any{"expansion_percent": 30}`.
3. The writer uses the selected edition when it reconstructs the JSON. Pass
   the same locale to the tool and the runner so the writer selects the text
   you generated.

Try the [storefront lab](/learn/mart-formats) to see how this works for
prices and plural messages. The [format evidence](/format-maturity) describes
what each writer preserves.

## Choose an entry point {#running-flows-instead-of-wiring-channels}

| What you have | What to use |
| --- | --- |
| Input and output streams in the same format | `FileRunner.RunStream`, as above. Supply the format ID. |
| An input path and an output path in the same format | `FileRunner.RunFile`. The runner detects the input format and uses its writer. |
| An export to a different format | `FileRunner.RunFileWithReaderWriter`. Supply the reader and writer explicitly. Changing the output extension alone keeps the input format with `RunFile`. |
| Documents already extracted into parts | [`BatchExecutor.Execute`](/framework/pipeline#configuring-the-executor). Supply tool factories and collect the results in input order. |

## Inspect the stream and export XLIFF {#where-to-go-next}

The [XLIFF example](https://github.com/neokapi/neokapi/tree/main/examples/go-quickstart)
shows how to connect the stages yourself. It prints each block's source and
target before writing `messages.xlf` in your working directory. Run it in a
checkout where that output path is free.

```bash
CGO_ENABLED=0 go run ./examples/go-quickstart
```

The file pairs `en-US` sources with synthetic `fr-FR` targets. The XLIFF 2
writer maps a draft to `state="translated"`. These strings are test data.
See [Pipeline](/framework/pipeline) for how the stages exchange parts.
