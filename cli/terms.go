package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/occurrence"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/output"
	"github.com/neokapi/neokapi/terms"
	"github.com/spf13/cobra"
)

// NewTermsCmd creates the terms store command group.
func NewTermsCmd(a *App) *cobra.Command {
	tbCmd := &cobra.Command{
		Use:     "terms",
		Short:   "Manage terminology",
		GroupID: "assets",
		Long: `Manage project terminology.

A terms store contains approved terminology (concepts and their renderings per
locale) as a SQLite database. Use these commands to import, export, look up,
and manage terms.

Inside a project, no flag means the project's own terms, kept in the project's
context store in the workspace, which is why it is not addressed by path. Use -p to name the
project explicitly.

Standalone store instead (mutually exclusive):
  --name <n>      Named terms store in the kapi config dir (terms/<n>.db)
  --local         Terms store in current directory (./terms.db)
  --file <path>   Explicit file path

Outside a project and with no flag: same as --local (uses ./terms.db).`,
		Example: `  kapi terms stats
  kapi terms lookup "dashboard" -s en -t fr
  kapi terms import terms.csv -s en -t fr`,
	}

	importCmd := newTermsImportCmd(a)
	exportCmd := newTermsExportCmd(a)
	lookupCmd := newTermsLookupCmd(a)
	searchCmd := newTermsSearchCmd(a)
	occurrencesCmd := newTermsOccurrencesCmd(a)
	statsCmd := newTermsStatsCmd(a)
	expandCmd := newTermsExpandCmd(a)
	validateCmd := newTermsValidateCmd(a)
	listCmd := newTermsListCmd(a)

	// Shared resource flags for all subcommands (except list).
	for _, cmd := range []*cobra.Command{importCmd, exportCmd, lookupCmd, searchCmd, occurrencesCmd, statsCmd, expandCmd, validateCmd} {
		AddResourceFlags(cmd)
	}
	// The project's terms are a subsystem of `work/store.db` in the checkout's state directory, not a file a
	// caller can name, so with no resource flag these resolve the project,
	// and -p is how you say WHICH, exactly as for every other project-aware
	// verb. It also matters under KAPI_NO_PROJECT, where the upward walk is
	// off and an explicit -p is the only way in.
	for _, cmd := range []*cobra.Command{importCmd, exportCmd, lookupCmd, searchCmd, occurrencesCmd, statsCmd, expandCmd, validateCmd} {
		AddProjectFlag(cmd)
	}

	tbCmd.AddCommand(importCmd, exportCmd, lookupCmd, searchCmd, occurrencesCmd, statsCmd, expandCmd, validateCmd, listCmd)
	return tbCmd
}

func newTermsImportCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "import [file]",
		Short: "Import terms from CSV, JSON, TBX, or a native .terms.json bundle",
		Long: `Import terms from CSV, JSON, TBX, or a native .terms.json bundle.

An import adds to the terms store and removes nothing. A CSV row adds its
translation to the concept with the same source term, so a list for each
language can be imported in turn. A term the store has already is changed where
the file has something else about it. A term you take out of a file stays in the
store: give it another status there to retire it.

Into the terms of a project, a person runs the import. An agent proposes each
term with kapi context note, and a person keeps it.

The first row of a CSV file can contain the names of its columns. The columns can
then be in any order, and kapi ignores a column with another name:

  source           the source term
  target           its translation
  term             the term, in a list with --monolingual
  domain, definition
  status           proposed, approved, preferred, admitted, deprecated or
                   forbidden (default: approved)
  term_source      terminology (default) or brand_vocabulary
  competitor_term  true for the name of a competitor
  advisory         true to report a use without failing a check
  concept_id       the id of the concept

A file needs both source and target, or term with --monolingual. Without these
names, kapi reads the columns in this order: source, target, domain, definition,
status, term_source, competitor_term, advisory. With --monolingual the order is
term, definition, domain, status, term_source, competitor_term, advisory.

Pass --header when the first row has other names, or term alone. Without it,
kapi imports that row as a term.`,
		Example: "  kapi terms import terms.csv -s en -t fr --header\n  kapi terms import vocab.csv -s en --monolingual --header\n  kapi terms import terms.tbx --format tbx\n  kapi terms import house-style.csv -s en --monolingual --advisory\n  kapi terms import seeds/terms.json",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			format, _ := cmd.Flags().GetString("format")
			srcLocale, _ := cmd.Flags().GetString("source-locale")
			tgtLocale, _ := cmd.Flags().GetString("target-locale")
			domain, _ := cmd.Flags().GetString("domain")
			hasHeader, _ := cmd.Flags().GetBool("header")
			delimiter, _ := cmd.Flags().GetString("delimiter")
			monolingual, _ := cmd.Flags().GetBool("monolingual")
			advisory, _ := cmd.Flags().GetBool("advisory")
			format, err := ResolveTermsImportFormat(format, args[0])
			if err != nil {
				return err
			}
			srcLoc, err := termsStoreSourceLocale(a, cmd, srcLocale)
			if err != nil {
				return err
			}

			tb, dbPath, releaseTerms, err := a.OpenTermsForWrite(cmd, "kapi terms import "+args[0])
			if err != nil {
				return err
			}
			defer releaseTerms()
			into := tb
			if advisory {
				into = terms.MarkingAdvisory(tb)
			}

			f, err := os.Open(args[0])
			if err != nil {
				return fmt.Errorf("open input: %w", err)
			}
			defer f.Close()

			var result terms.ImportResult
			switch strings.ToLower(format) {
			case "csv", "tsv":
				opts := terms.CSVImportOptions{
					SourceLocale: srcLoc,
					TargetLocale: model.LocaleID(tgtLocale),
					Domain:       domain,
					HasHeader:    hasHeader,
					Monolingual:  monolingual,
				}
				if delimiter != "" {
					opts.Delimiter = rune(delimiter[0])
				} else if format == "tsv" {
					opts.Delimiter = '\t'
				}
				result, err = terms.ImportCSV(host.CmdContext(cmd), into, f, opts)
			case "json":
				result, err = terms.ImportJSON(host.CmdContext(cmd), into, f)
			case "tbx":
				result, err = terms.ImportTBX(host.CmdContext(cmd), into, f, terms.TBXImportOptions{Domain: domain})
			case "bundle":
				result, err = host.AddKTBFile(host.CmdContext(cmd), into, f)
			default:
				return fmt.Errorf("unsupported format: %s (use csv, tsv, json, tbx, or bundle)", format)
			}

			if err != nil {
				// Name the reader that ran: with --format left at auto the
				// choice was made from the extension, so a parse error from
				// inside a CSV or TBX reader is otherwise unattributable.
				return fmt.Errorf("read %s as %s: %w. Pass --format (%s) if that is the wrong reader",
					filepath.Base(args[0]), format, err, strings.Join(TermsFileFormats, ", "))
			}

			if a.Quiet {
				return nil
			}
			total, err := tb.Count(host.CmdContext(cmd))
			if err != nil {
				return fmt.Errorf("count terms: %w", err)
			}
			unlisted := 0
			if result.Added+result.Changed > 0 {
				if unlisted, err = host.CountUnlistedForms(host.CmdContext(cmd), tb); err != nil {
					return err
				}
			}
			return output.Print(cmd, output.TermsImportOutput{
				Imported:      result.Concepts,
				DBPath:        dbPath,
				Store:         a.StoreWords(cmd, "terms"),
				Total:         total,
				TermsAdded:    result.Added,
				TermsChanged:  result.Changed,
				TermsLeft:     result.Left,
				UnlistedForms: unlisted,
			})
		},
	}

	cmd.Flags().String("format", "auto", "input format (auto, csv, tsv, json, tbx, bundle); auto selects by file extension")
	cmd.Flags().StringP("source-locale", "s", "", "source locale of a CSV import (default: the project's source_language in the project's own store, else en); a TBX import keeps every concept in every language")
	cmd.Flags().StringP("target-locale", "t", "", "target locale for CSV import")
	cmd.Flags().String("domain", "", "domain to assign to imported concepts")
	cmd.Flags().Bool("header", false, "the first row of the CSV contains column names")
	cmd.Flags().String("delimiter", "", "CSV field delimiter (default: comma)")
	cmd.Flags().Bool("monolingual", false, "import a single-locale concept list (term[, definition]) without translations")
	cmd.Flags().Bool("advisory", false, "mark every imported concept advisory: a use of its forbidden terms reports without failing a check")

	return cmd
}

func newTermsExportCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Export terms to CSV, JSON, TBX, or a native .terms.json bundle",
		RunE: func(cmd *cobra.Command, args []string) error {
			format, _ := cmd.Flags().GetString("format")
			outputPath, _ := cmd.Flags().GetString("output")
			srcLocale, _ := cmd.Flags().GetString("source-locale")
			tgtLocale, _ := cmd.Flags().GetString("target-locale")
			tbName, _ := cmd.Flags().GetString("export-name")
			srcLoc, err := termsStoreSourceLocale(a, cmd, srcLocale)
			if err != nil {
				return err
			}

			tb, dbPath, releaseTerms, err := a.OpenTermsForRead(cmd)
			if err != nil {
				return err
			}
			defer releaseTerms()

			w := os.Stdout
			if outputPath != "" {
				w, err = os.Create(outputPath)
				if err != nil {
					return fmt.Errorf("create output: %w", err)
				}
				defer w.Close()
			}

			format = ResolveTermsExportFormat(format, outputPath, cmd.Flags().Changed("format"))
			switch strings.ToLower(format) {
			case "csv":
				err = terms.ExportCSV(host.CmdContext(cmd), tb, w, srcLoc, model.LocaleID(tgtLocale), true)
			case "json":
				if tbName == "" {
					tbName = dbPath
				}
				err = terms.ExportJSON(host.CmdContext(cmd), tb, w, tbName)
			case "tbx":
				err = terms.ExportTBX(host.CmdContext(cmd), tb, w, terms.TBXExportOptions{
					SourceLocale: srcLoc,
				})
			case "bundle":
				err = ExportKTB(host.CmdContext(cmd), tb, w)
			default:
				return fmt.Errorf("unsupported format: %s (use csv, json, tbx, or bundle)", format)
			}

			if err != nil {
				return fmt.Errorf("export: %w", err)
			}

			if !a.Quiet && outputPath != "" {
				total, err := tb.Count(host.CmdContext(cmd))
				if err != nil {
					return fmt.Errorf("count terms: %w", err)
				}
				return output.Print(cmd, output.TermsExportOutput{
					Count:      total,
					OutputPath: outputPath,
				})
			}
			return nil
		},
	}

	cmd.Flags().StringP("output", "o", "", "output file (default: stdout)")
	cmd.Flags().String("format", "json", "export format (csv, json, tbx, bundle); a .terms.json -o path is detected automatically")
	cmd.Flags().StringP("source-locale", "s", "", "source locale for CSV and TBX export (default: the project's source_language in the project's own store, else en)")
	cmd.Flags().StringP("target-locale", "t", "", "target locale for CSV export")
	cmd.Flags().String("export-name", "", "terms name for JSON export")

	return cmd
}

// storeSourceLocaleUsage describes --source-locale on the store commands that
// read or write in one source language (App.StoreSourceLocale).
const storeSourceLocaleUsage = "source locale (default: the project's source_language in the project's own store, else en)"

func newTermsLookupCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "lookup [term]",
		Short:   "Look up a term in the terms store",
		Example: "  kapi terms lookup \"dashboard\" -s en -t fr\n  kapi terms lookup \"settings\" -s en -t de --fuzzy",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			srcLocale, _ := cmd.Flags().GetString("source-locale")
			tgtLocale, _ := cmd.Flags().GetString("target-locale")
			domain, _ := cmd.Flags().GetString("domain")
			fuzzy, _ := cmd.Flags().GetBool("fuzzy")

			tb, _, releaseTerms, err := a.OpenTermsForRead(cmd)
			if err != nil {
				return err
			}
			defer releaseTerms()

			sel, err := a.ResolveTermsCmdStore(cmd)
			if err != nil {
				return err
			}
			srcLoc, err := a.StoreSourceLocale(cmd, sel, srcLocale)
			if err != nil {
				return err
			}
			opts := terms.LookupOptions{
				SourceLocale: srcLoc,
				TargetLocale: model.LocaleID(tgtLocale),
			}
			if domain != "" {
				opts.Domains = []string{domain}
			}
			if fuzzy {
				opts.MatchModes = []model.MatchStrategy{
					model.MatchStrategyExact,
					model.MatchStrategyNormalized,
					model.MatchStrategyFuzzy,
				}
				opts.MinScore = 0.6
			} else {
				opts.MatchModes = []model.MatchStrategy{
					model.MatchStrategyExact,
					model.MatchStrategyNormalized,
				}
			}

			matches, err := tb.Lookup(host.CmdContext(cmd), args[0], opts)
			if err != nil {
				return fmt.Errorf("lookup: %w", err)
			}

			entries := make([]output.TermsLookupEntry, len(matches))
			for i, m := range matches {
				entry := output.TermsLookupEntry{
					Term:      m.Term.Text,
					Locale:    string(m.Term.Locale),
					Status:    string(m.Term.Status),
					MatchType: string(m.MatchType),
					Score:     m.Score,
					ConceptID: m.Concept.ID,
					Domain:    m.Concept.Domain,
				}
				if !model.LocaleID(tgtLocale).IsEmpty() {
					for _, tt := range m.Concept.TargetTerms(model.LocaleID(tgtLocale)) {
						entry.Targets = append(entry.Targets, output.TermsLookupTarget{
							Text:   tt.Text,
							Locale: string(tt.Locale),
							Status: string(tt.Status),
						})
					}
				}
				entries[i] = entry
			}

			return output.Print(cmd, output.TermsLookupOutput{
				Matches: entries,
				Total:   len(entries),
			})
		},
	}

	cmd.Flags().StringP("source-locale", "s", "", storeSourceLocaleUsage)
	cmd.Flags().StringP("target-locale", "t", "", "target locale to show translations")
	cmd.Flags().String("domain", "", "filter by domain")
	cmd.Flags().Bool("fuzzy", false, "also show approximate matches")

	return cmd
}

func newTermsSearchCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "search [query]",
		Short:   "Search concepts in the terms store",
		Example: "  kapi terms search \"encrypt\" -s en\n  kapi terms search \"log in\" -s en -t fr",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			srcLocale, _ := cmd.Flags().GetString("source-locale")
			tgtLocale, _ := cmd.Flags().GetString("target-locale")
			limit, _ := cmd.Flags().GetInt("limit")

			tb, _, releaseTerms, err := a.OpenTermsForRead(cmd)
			if err != nil {
				return err
			}
			defer releaseTerms()

			results, total, err := tb.Search(host.CmdContext(cmd), args[0], model.LocaleID(srcLocale), model.LocaleID(tgtLocale), 0, limit)
			if err != nil {
				return fmt.Errorf("search: %w", err)
			}

			entries := make([]output.TermsSearchEntry, len(results))
			for i, c := range results {
				terms := make([]output.TermsSearchTerm, len(c.Terms))
				for j, t := range c.Terms {
					terms[j] = output.TermsSearchTerm{
						Text:   t.Text,
						Locale: string(t.Locale),
					}
				}
				entries[i] = output.TermsSearchEntry{
					ID:         c.ID,
					Domain:     c.Domain,
					Definition: c.Definition,
					Terms:      terms,
				}
			}

			return output.Print(cmd, output.TermsSearchOutput{
				Concepts: entries,
				Total:    total,
				Shown:    len(entries),
			})
		},
	}

	cmd.Flags().StringP("source-locale", "s", "", "filter by source locale")
	cmd.Flags().StringP("target-locale", "t", "", "filter by target locale")
	cmd.Flags().Int("limit", 25, "max results")

	return cmd
}

// newTermsOccurrencesCmd answers where a term is actually used, by joining the
// project's terms against the text of its extracted blocks: one query inside
// `work/store.db` in the checkout's state directory, with no server and no account.
func newTermsOccurrencesCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "occurrences [term-or-concept]",
		Short: "Show where a term is used in the project's content",
		Long: `Show where a term is used in the project's extracted content.

The argument is a term as written, or a concept id. A concept is searched for
under every term it has, in every language, so an approved English term is
found in the source text and its counterpart in the translated text.

Matching folds case, spans any whitespace between a term's words, and requires a
word boundary, so "AI" is not a use of "again". Scripts written without word
separators are matched without that rule. A term is also found under each form it
declares, so a term "varsel" that lists "varsler" finds the plural, and a form
typed as the argument finds its term.

The project must have been extracted: occurrences are read from the block cache
inside the project store, which ` + "`kapi up`" + ` and ` + "`kapi extract`" + ` fill.`,
		Example: `  kapi terms occurrences "content memory"
  kapi terms occurrences c-dashboard --locale nb
  kapi terms occurrences "log in" --collection docs --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			collection, _ := cmd.Flags().GetString("collection")
			limit, _ := cmd.Flags().GetInt("limit")
			locales, err := occurrenceLocales(cmd)
			if err != nil {
				return err
			}

			res, err := a.FindOccurrences(cmd, occurrence.Query{
				Subject:    args[0],
				Locales:    locales,
				Collection: collection,
				Limit:      limit,
			})
			if err != nil {
				return err
			}
			return output.Print(cmd, output.NewTermsOccurrencesOutput(res))
		},
	}

	cmd.Flags().StringSliceP("locale", "l", nil,
		"only text in these locales; 'source' for the source text (default: all)")
	cmd.Flags().String("collection", "", "only blocks in this collection")
	cmd.Flags().Int("limit", 50, "max occurrences to show")

	return cmd
}

// occurrenceLocales turns --locale into the query's locale filter. "source" is
// spelled out because the source text's own key is the empty string, which is
// not something a user can type, and "" on the command line is how you ask for
// no filter at all.
func occurrenceLocales(cmd *cobra.Command) ([]string, error) {
	raw, _ := cmd.Flags().GetStringSlice("locale")
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(raw))
	for _, l := range raw {
		l = strings.TrimSpace(l)
		if l == "" {
			return nil, errors.New("--locale: empty locale; use 'source' for the source text")
		}
		if l == "source" {
			l = occurrence.SourceLocale
		}
		out = append(out, l)
	}
	return out, nil
}

func newTermsStatsCmd(a *App) *cobra.Command {
	return &cobra.Command{
		Use:     "stats",
		Short:   "Show terms statistics",
		Example: "  kapi terms stats\n  kapi terms stats --name product-terms",
		RunE: func(cmd *cobra.Command, args []string) error {
			tb, dbPath, releaseTerms, err := a.OpenTermsForRead(cmd)
			if err != nil {
				return err
			}
			defer releaseTerms()

			concepts, err := tb.Concepts(host.CmdContext(cmd))
			if err != nil {
				return fmt.Errorf("list concepts: %w", err)
			}
			totalTerms := 0
			locales := make(map[string]int)
			domains := make(map[string]int)
			statusCounts := make(map[model.TermStatus]int)

			for _, c := range concepts {
				for _, t := range c.Terms {
					totalTerms++
					locales[string(t.Locale)]++
					statusCounts[t.Status]++
				}
				if c.Domain != "" {
					domains[c.Domain]++
				}
			}

			statuses := make(map[string]int, len(statusCounts))
			for status, count := range statusCounts {
				statuses[string(status)] = count
			}

			return output.Print(cmd, output.TermsStatsOutput{
				DBPath:   dbPath,
				Concepts: len(concepts),
				Terms:    totalTerms,
				Locales:  locales,
				Domains:  domains,
				Statuses: statuses,
			})
		},
	}
}

func newTermsListCmd(a *App) *cobra.Command {
	return NoProject(&cobra.Command{
		Use:   "list",
		Short: "List named terms stores in KAPI_HOME",
		RunE: func(cmd *cobra.Command, args []string) error {
			resources, err := ListNamedResources("terms")
			if err != nil {
				return fmt.Errorf("list terms stores: %w", err)
			}

			entries := make([]output.ResourceListEntry, len(resources))
			for i, r := range resources {
				entries[i] = output.ResourceListEntry{
					Name:     r.Name,
					Path:     r.Path,
					Size:     r.Size,
					Modified: r.Modified,
				}
			}

			return output.Print(cmd, output.ResourceListOutput{
				Kind:      "terms",
				Resources: entries,
				Total:     len(entries),
			})
		},
	})
}

// termsStoreSourceLocale resolves --source-locale for a command on the terms
// store the command selects, by the rule the lookups use
// (App.StoreSourceLocale).
func termsStoreSourceLocale(a *App, cmd *cobra.Command, named string) (model.LocaleID, error) {
	sel, err := a.ResolveTermsCmdStore(cmd)
	if err != nil {
		return "", err
	}
	return a.StoreSourceLocale(cmd, sel, named)
}
