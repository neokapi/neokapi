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
