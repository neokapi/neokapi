package cli

import (
	"github.com/neokapi/neokapi/core/model"
	"github.com/spf13/cobra"
)

// newCatCmd builds the cat command. Used as the standalone `kcat` root and,
// via newToolboxProxies, behind the detached `kapi kcat` subcommand.
func newCatCmd(a *App) *cobra.Command {
	var (
		number    bool
		showIDs   bool
		targetLoc string
		recursive bool
	)

	cmd := &cobra.Command{
		Use:     "cat [flags] [FILE...]",
		Short:   "Print the text/content inside files, block by block",
		GroupID: "advanced",
		Long: `Print the human-readable text extracted from each file, one block per line,
regardless of the underlying format. A Word .docx, a JSON catalog and an XLIFF
file all print as their plain prose, with the markup and structure stripped.

Inside a kapi project (the one found from the working directory, or the one
set in KAPI_PROJECT), a file of the project is read with the format and the
format settings that kapi.yaml has for its collection, as a run reads it.

With no FILE, or when FILE is "-", standard input is read.`,
		Example: `  kcat report.docx
  kcat -n locales/en.JSON
  kcat --target fr messages.xliff
  cat raw.txt | kcat -f plaintext`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, err := a.ReadInProject(cmd.Context(), cmd)
			if err != nil {
				return err
			}
			return a.RunCat(ctx, cmd, args, CatOptions{
				Number:       number,
				ShowIDs:      showIDs,
				TargetLocale: model.LocaleID(targetLoc),
				Recursive:    recursive,
			})
		},
	}

	f := cmd.Flags()
	f.BoolVarP(&number, "number", "n", false, "number the output blocks")
	f.BoolVar(&showIDs, "id", false, "prefix each block with its source ID")
	f.BoolVarP(&recursive, "recursive", "r", false, "recurse into directory arguments")
	f.StringVar(&targetLoc, "target", "", "print the target translation for LOCALE instead of the source")
	f.StringVarP(&a.FormatFlag, "format", "f", "", "input format (default: what kapi.yaml binds, else auto-detect by extension/content)")
	a.AddEngineFlag(f)
	a.AddSourceLangFlag(f)
	a.AddEncodingFlag(f, "", "charset the input is read in; a byte-order mark in the file wins (default: the project's defaults.encoding, then UTF-8)")
	f.Bool("json", false, "emit blocks as JSON instead of plain text")
	return cmd
}
