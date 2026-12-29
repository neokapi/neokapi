package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/neokapi/neokapi/core/termtext"
	"strings"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/format/schema"
	"github.com/neokapi/neokapi/core/i18n"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/host/output"
	"github.com/spf13/cobra"
)

// NewFormatsCmd creates the formats command group: the bare command and `list`
// list the formats, with `info` and `schema` subcommands for one of them.
func NewFormatsCmd(a *App) *cobra.Command {
	var fmtMime, fmtExt string
	var ops bool

	formatsCmd := &cobra.Command{
		Use:     "formats [--ops [FORMAT]]",
		Short:   "List supported file formats",
		GroupID: "advanced",
		Long: `List all file formats that can be read and written.

Use --mime or --ext to filter by MIME type or file extension.

--ops shows what a format takes of a change set (kapi apply): each content
operation it supports, with the forms, code types and attributes it writes,
and whether it keeps a document's translations in one file. Name a format to
describe it alone, as MCP describe_format does; with no name every format kapi
can edit is listed.`,
		Example: `  kapi formats
  kapi formats --ext .json
  kapi formats --mime text/html
  kapi formats --ops html --json
  kapi formats --ops`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if ops {
				out, err := a.DescribeFormatOps(cmd.Context(), args)
				if err != nil {
					return WithExitCode(ExitUsage, err)
				}
				return output.Print(cmd, out)
			}
			if len(args) > 0 {
				return refuseFormatName(args[0])
			}
			return listFormats(a, cmd, fmtMime, fmtExt)
		},
	}

	formatsCmd.Flags().StringVar(&fmtMime, "mime", "", "filter by MIME type (e.g., text/html)")
	formatsCmd.Flags().StringVar(&fmtExt, "ext", "", "filter by file extension (e.g., .docx)")
	formatsCmd.Flags().BoolVar(&ops, "ops", false, "show what each format, or the one given, takes of a change set")

	formatsCmd.AddCommand(newFormatsListCmd(a))
	formatsCmd.AddCommand(newFormatsExplainCmd(a))
	formatsCmd.AddCommand(newFormatsInfoCmd(a))
	formatsCmd.AddCommand(newFormatsSchemaCmd(a))

	return NoProject(formatsCmd)
}

// newFormatsExplainCmd is `kapi formats explain <file>...`: which format
// reads each file, from which engine, and the rule that chose the engine.
func newFormatsExplainCmd(a *App) *cobra.Command {
	explainCmd := &cobra.Command{
		Use:   "explain <file>...",
		Short: "Show which format reads a file, and why",
		Long: `Resolve each file the way a run does and report the decision: the format
that reads it, the engine the format belongs to (native, or a plugin such as
okapi-bridge), the rule that selected the engine, the engines consulted in order
and every format registered for the file's extension.

The kapi.yaml in scope supplies its declared plugins, its engine preference
(defaults.engine) and its per-format pins (defaults.formats.<name>.engine);
a content item that sets the file's format is reported as such. Without a
kapi.yaml the installed engines apply, native first. --engine ranks an engine
above the preference in kapi.yaml, as it does on a run, and --format sets the
format outright: a reference such as html@okapi-bridge resolves to that
engine's format for the same files.`,
		Example: `  kapi formats explain src/messages.json
  kapi formats explain --engine okapi-bridge docs/index.html
  kapi formats explain -f html@okapi-bridge docs/index.html
  kapi formats explain --json content/*.xml`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			out, err := a.ExplainFormats(cmd, args)
			if err != nil {
				return err
			}
			return output.Print(cmd, out)
		},
	}
	AddProjectFlag(explainCmd)
	explainCmd.Flags().StringVarP(&a.FormatFlag, "format", "f", "", "name the format outright, as a run's --format does (name[@engine][:preset])")
	a.AddEngineFlag(explainCmd.Flags())
	return explainCmd
}

// newFormatsListCmd is `kapi formats list`, the spelling the other command
// families use (`kapi plugin list`, `kapi models list`). It prints what bare
// `kapi formats` prints and takes the same filters.
func newFormatsListCmd(a *App) *cobra.Command {
	var fmtMime, fmtExt string
	listCmd := &cobra.Command{
		Use:     "list",
		Short:   "List supported file formats",
		Example: "  kapi formats list\n  kapi formats list --ext .json --json",
		Args:    cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return refuseFormatName(args[0])
			}
			return listFormats(a, cmd, fmtMime, fmtExt)
		},
	}
	listCmd.Flags().StringVar(&fmtMime, "mime", "", "filter by MIME type (e.g., text/html)")
	listCmd.Flags().StringVar(&fmtExt, "ext", "", "filter by file extension (e.g., .docx)")
	return listCmd
}

// refuseFormatName answers a format named where a listing takes none, pointing
// at the command that describes one format.
func refuseFormatName(name string) error {
	return WithExitCode(ExitUsage, fmt.Errorf("kapi formats takes a format name only with --ops; to describe one format, run kapi formats info %s", termtext.ShellArg(name)))
}

// listFormats prints the registered formats, narrowed by MIME type and file
// extension when either is given. Bare `kapi formats` and `kapi formats list`
// both print through it.
func listFormats(a *App, cmd *cobra.Command, fmtMime, fmtExt string) error {
	infos := a.FormatReg.FormatInfos()

	if fmtMime != "" || fmtExt != "" {
		infos = FilterFormats(infos, fmtMime, fmtExt)
		if len(infos) == 0 {
			if output.ResolveFormat(cmd) == output.FormatJSON {
				return output.Print(cmd, output.FormatsListOutput{})
			}
			fmt.Fprintln(cmd.OutOrStdout(), "No formats found matching the given criteria.")
			return nil
		}
	}

	// Hide versioned entries (e.g., "okf_html@2.8.0") when a bare-name alias
	// exists (e.g., "okf_html"), so each format is listed once.
	infos = DeduplicateVersionedFormats(infos)

	t := a.T()
	out := output.FormatsListOutput{
		Formats: make([]output.FormatInfo, 0, len(infos)),
		Total:   len(infos),
	}
	// Extensions more than one engine claims are marked on every format
	// claiming them: for such a file the engine order, not the row, decides.
	engines := a.FormatReg.ExtensionEngines()
	for _, info := range infos {
		name := string(info.Name)
		var shared []string
		for _, ext := range info.Extensions {
			if len(engines[strings.ToLower(ext)]) > 1 {
				shared = append(shared, ext)
			}
		}
		out.Formats = append(out.Formats, output.FormatInfo{
			Name:        name,
			DisplayName: t.T(i18n.Scope("formats."+name+".displayName"), info.DisplayName),
			HasReader:   info.HasReader,
			HasWriter:   info.HasWriter,
			Generative:  info.Generative,
			Interchange: info.Interchange,
			Editable:    info.Editable,
			RoundTrip:   info.RoundTrip,
			Family:      string(info.Family),
			Source:      info.Source,
			Engine:      registry.EngineName(info.Source),
			Extensions:  info.Extensions,
			MimeTypes:   info.MimeTypes,

			SharedExtensions: shared,
		})
	}
	return output.Print(cmd, out)
}

func newFormatsInfoCmd(a *App) *cobra.Command {
	return &cobra.Command{
		Use:     "info <format>",
		Short:   "Show detailed information about a format",
		Example: "  kapi formats info json\n  kapi formats info okf_html",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			filterID := args[0]
			info := a.FormatReg.FormatInfo(registry.FormatID(filterID))

			var filterSchema *schema.FormatSchema
			if a.SchemaReg != nil {
				filterSchema, _ = a.SchemaReg.GetSchema(filterID)
			}

			if info == nil && filterSchema == nil {
				return fmt.Errorf("format not found: %s", filterID)
			}

			out := output.FormatInfoOutput{Name: filterID}

			if filterSchema != nil {
				out.DisplayName = filterSchema.Title
				out.FilterID = filterSchema.FormatMeta.ID
				out.Class = filterSchema.FormatMeta.Class
				out.Version = filterSchema.Version
				out.HasSchema = true
				out.Extensions = filterSchema.FormatMeta.Extensions
				out.MimeTypes = filterSchema.FormatMeta.MimeTypes

				if len(filterSchema.Groups) > 0 {
					groupedFields := make(map[string]bool)
					for _, group := range filterSchema.Groups {
						g := output.FormatInfoGroup{
							Label:       group.Label,
							Description: group.Description,
						}
						for _, fieldName := range group.Fields {
							groupedFields[fieldName] = true
							prop, ok := filterSchema.Properties[fieldName]
							if !ok {
								continue
							}
							g.Parameters = append(g.Parameters, ToFormatInfoParam(fieldName, prop))
						}
						out.Groups = append(out.Groups, g)
					}

					var ungroupedParams []output.FormatInfoParam
					for name, prop := range filterSchema.Properties {
						if !groupedFields[name] {
							ungroupedParams = append(ungroupedParams, ToFormatInfoParam(name, prop))
						}
					}
					if len(ungroupedParams) > 0 {
						out.Groups = append(out.Groups, output.FormatInfoGroup{
							Label:      "Other Parameters",
							Parameters: ungroupedParams,
						})
					}
				} else {
					var params []output.FormatInfoParam
					for name, prop := range filterSchema.Properties {
						params = append(params, ToFormatInfoParam(name, prop))
					}
					if len(params) > 0 {
						out.Groups = append(out.Groups, output.FormatInfoGroup{
							Label:      "Parameters",
							Parameters: params,
						})
					}
				}
			}

			if info != nil {
				if out.DisplayName == "" {
					out.DisplayName = info.DisplayName
				}
				out.Source = info.Source
				out.Engine = registry.EngineName(info.Source)
				out.HasReader = info.HasReader
				out.HasWriter = info.HasWriter
				out.Editable = info.Editable
				out.RoundTrip = info.RoundTrip
				if len(out.Extensions) == 0 {
					out.Extensions = info.Extensions
				}
				if len(out.MimeTypes) == 0 {
					out.MimeTypes = info.MimeTypes
				}
			}

			// Check if the format declares a config kind.
			if reader, err := a.FormatReg.InspectReader(registry.FormatID(filterID)); err == nil {
				if cfg := reader.Config(); cfg != nil {
					if ckp, ok := cfg.(format.ConfigKindProvider); ok {
						out.ConfigKind = string(ckp.ConfigKind())
					}
				}
			}

			return output.Print(cmd, out)
		},
	}
}

func newFormatsSchemaCmd(a *App) *cobra.Command {
	return &cobra.Command{
		Use:     "schema <format>",
		Short:   "Output JSON Schema for a format",
		Example: "  kapi formats schema json\n  kapi formats schema okf_html",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			filterID := args[0]

			if a.SchemaReg == nil {
				return errors.New("no schema registry available")
			}

			rawJSON, ok := a.SchemaReg.GetSchemaJSON(filterID)
			if !ok {
				return fmt.Errorf("schema not found for format: %s\nUse 'formats' to list available formats", filterID)
			}

			var prettyJSON map[string]any
			if err := json.Unmarshal(rawJSON, &prettyJSON); err != nil {
				fmt.Println(string(rawJSON))
				return nil
			}

			prettyOut, err := json.MarshalIndent(prettyJSON, "", "  ")
			if err != nil {
				fmt.Println(string(rawJSON))
				return nil
			}
			fmt.Println(string(prettyOut))
			return nil
		},
	}
}
