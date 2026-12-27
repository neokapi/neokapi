package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"

	"github.com/neokapi/neokapi/core/ignore"
	coreproj "github.com/neokapi/neokapi/core/project"

	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/host/output"
	"github.com/spf13/cobra"
)

// NewAddCmd returns `kapi add`, add file patterns to the project's content.
func NewAddCmd(a *App) *cobra.Command {
	var format, name, channel, target string
	cmd := &cobra.Command{
		Use:     "add <pattern> [pattern...]",
		Short:   "Add file patterns to the project's content",
		GroupID: "work",
		Long: `Add file patterns to this project's content to set which files kapi
processes. Patterns support ** for recursive matching. Format is auto-detected
from the extension unless --format is given.

By default each pattern becomes a bare entry, which the project's default point
governs. --name puts them in a named collection instead, and --channel binds
that collection to a point in the context space (profile/channel), so a surface
is governed by the voice that suits it rather than by the project default.
Adding to a name that already exists extends that collection.

--target declares where a translated file goes: a template over {lang} and the
path tokens ({path}, {name}, {ext}), or a directory to mirror into. Without one
a flow that writes has nowhere of its own to write, so give it here rather than
by hand-editing kapi.yaml. A target that lands back inside the pattern it
comes from is rejected: the collection would re-track its own output as source.
On a pattern the project already tracks, --target sets the target its entry
lacks. If the entry already has another target, kapi add fails and prints the
change to make in kapi.yaml instead. A file belongs to the first entry in
kapi.yaml whose pattern matches it, so a target applies only to the files of
its own entry. The output lists each other file with the entry it belongs to,
and kapi add rejects a pattern when every file it matches belongs to an earlier
entry. Under a named collection with a base, the target is given from the
project root and kept relative to the base.

  kapi add "src/**/*.html"
  kapi add "locales/*.json" --format json
  kapi add "src/**/*.html" "content/**/*.md"
  kapi add "docs/**/*.md" --target "translated/{lang}/{path}.md"
  kapi add "support/**/*.md" --name northsea-support --channel northsea/docs`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			recipePath, err := RequireProjectPath(cmd)
			if err != nil {
				return err
			}
			proj, err := coreproj.Load(recipePath)
			if err != nil {
				return fmt.Errorf("load kapi.yaml: %w", err)
			}
			root := filepath.Dir(recipePath)

			// A channel is a binding into the context space, and the recipe
			// validator requires a named collection to carry one. Resolve it
			// before anything is written, so an undeclared channel is reported
			// against the flag rather than as a recipe that no longer loads.
			if channel != "" {
				if name == "" {
					return fmt.Errorf("--channel %q needs --name: a channel binds a named collection, not a bare entry", channel)
				}
				if _, cerr := proj.ResolveChannel(channel); cerr != nil {
					return cerr
				}
			}
			collection, err := CollectionForAdd(proj, name, channel)
			if err != nil {
				return err
			}

			var result output.AddOutput
			for _, pattern := range args {
				if ContentTracks(proj, pattern) {
					if target == "" {
						result.Added = append(result.Added, output.AddEntry{Pattern: pattern, Skipped: true})
						continue
					}
					// --target on a tracked pattern is about that entry: set
					// the target it lacks, or say why it cannot.
					matches, gerr := coreproj.ExpandGlob(root, pattern)
					if gerr != nil {
						return fmt.Errorf("pattern %q cannot be expanded: %w", pattern, gerr)
					}
					if bad, feeds := targetFeedsItsOwnCollection(pattern, target, probeLocale(proj), matches); feeds {
						return fmt.Errorf("--target %q puts %s back inside the pattern %q, so the collection would re-track its own output as source and double on every run. Point the target outside the collection",
							target, bad, pattern)
					}
					changed, coll, terr := SetTrackedTarget(proj, recipePath, pattern, target)
					if terr != nil {
						return terr
					}
					own, elsewhere := EntryClaims(proj, coll, pattern, matches)
					if len(matches) > 0 && own == 0 {
						return ErrTargetClaimsNothing(pattern, target, recipePath, elsewhere)
					}
					result.Added = append(result.Added, output.AddEntry{Pattern: pattern, Target: target, Files: own, Skipped: !changed, Updated: changed, ClaimedElsewhere: elsewhere})
					continue
				}
				fmtName := format
				if fmtName == "" {
					if ext := filepath.Ext(pattern); ext != "" {
						if det, derr := a.FormatReg.Detect(ext, registry.DetectOptions{ExtensionOnly: true}); derr == nil {
							fmtName = string(det)
						}
					}
				}
				// Refuse to write a pattern the recipe could never expand: this
				// is where the malformed pattern that item 2 has to cope with
				// downstream gets authored, and "0 files" reads as "nothing
				// matches yet" rather than "this pattern is broken".
				matches, gerr := coreproj.ExpandGlob(root, pattern)
				if gerr != nil {
					return fmt.Errorf("pattern %q cannot be expanded, so it would track nothing. Fix it before adding it: %w", pattern, gerr)
				}
				if bad, feeds := targetFeedsItsOwnCollection(pattern, target, probeLocale(proj), matches); feeds {
					return fmt.Errorf("--target %q puts %s back inside the pattern %q, so the collection would re-track its own output as source and double on every run. Point the target outside the collection",
						target, bad, pattern)
				}
				var spec *coreproj.FormatSpec
				if fmtName != "" {
					spec = &coreproj.FormatSpec{Name: fmtName}
				}
				coll := len(proj.Collections)
				if collection == nil {
					proj.Collections = append(proj.Collections, coreproj.Collection{Path: pattern, Format: spec, Target: target})
				} else {
					itemPath, berr := CollectionRelativePath(collection, pattern)
					if berr != nil {
						return berr
					}
					itemTarget, terr := CollectionRelativeTarget(collection, target)
					if terr != nil {
						return terr
					}
					collection.Content = append(collection.Content, coreproj.ContentItem{Path: itemPath, Format: spec, Target: itemTarget})
					for i := range proj.Collections {
						if &proj.Collections[i] == collection {
							coll = i
						}
					}
				}
				entry := output.AddEntry{Pattern: pattern, Format: fmtName, Target: target, Files: len(matches)}
				if target != "" {
					// A file an entry earlier in the recipe claims keeps that
					// entry's target, so the target applies to the rest.
					own, elsewhere := EntryClaims(proj, coll, pattern, matches)
					if len(matches) > 0 && own == 0 {
						return ErrTargetClaimsNothing(pattern, target, recipePath, elsewhere)
					}
					entry.Files, entry.ClaimedElsewhere = own, elsewhere
				}
				result.Added = append(result.Added, entry)
			}
			if err := coreproj.Save(recipePath, proj); err != nil {
				return fmt.Errorf("save kapi.yaml: %w", err)
			}
			return output.Print(cmd, result)
		},
	}
	AddProjectFlag(cmd)
	output.AddFlags(cmd.Flags())
	cmd.Flags().StringVarP(&format, "format", "f", "", "file format (e.g. html, json); auto-detected if omitted")
	cmd.Flags().StringVar(&name, "name", "", "put the patterns in a named collection (created, or extended if it exists)")
	cmd.Flags().StringVar(&channel, "channel", "", "bind the named collection to a point in the context space (profile/channel)")
	cmd.Flags().StringVar(&target, "target", "", "where translated files go: a template over {lang} and the path tokens, or a directory to mirror into")
	return cmd
}

// probeLocale is the language a target template is expanded with to test where
// it lands. A project target is used when there is one, so the answer is about
// a path the project will really write; the placeholder covers a project that
// has declared none yet, and a self-feeding template feeds itself in every
// language anyway.
func probeLocale(proj *coreproj.KapiProject) string {
	if len(proj.Defaults.TargetLanguages) > 0 {
		return string(proj.Defaults.TargetLanguages[0])
	}
	return "xx"
}

// targetFeedsItsOwnCollection reports the first resolved target that lands back
// inside the pattern that produced it. Such a collection reads its own output
// as source on the next run, so it doubles on every pass, the shape a run has
// to refuse at authoring time rather than discover as a growing file count.
func targetFeedsItsOwnCollection(pattern, target, lang string, matches []string) (string, bool) {
	if target == "" {
		return "", false
	}
	for _, rel := range matches {
		resolved, err := coreproj.ResolveTargetPath(pattern, "", target, rel, lang)
		if err != nil {
			continue // a name the template cannot hold safely has no target
		}
		out := filepath.ToSlash(resolved)
		if coreproj.MatchGlob(pattern, out) {
			return out, true
		}
	}
	return "", false
}

// NewLsCmd returns `kapi ls`, list the files the project's content tracks.
// With --stats it adds per-file block and word counts. With --untracked it
// inverts the listing into the files no collection tracks. Sync state
// (changed-vs-server) is reported by the platform's `status` command, not here.
func NewLsCmd(a *App) *cobra.Command {
	var stats, untracked bool
	cmd := &cobra.Command{
		Use:     "ls [path...]",
		Short:   "List the files the project's content tracks",
		GroupID: "work",
		Long: `List the files matched by the project's content collections (honoring the
exclude list). With --stats, also show per-file block and word counts.

--untracked inverts the question: the files kapi can read that NO collection
tracks. That is what a surface added since kapi.yaml was written looks like:
governed by nothing, and invisible to every listing that starts from the
collections. Review it and declare what belongs; like an untracked file in a
version-control status, it is reported and never adopted.

In a server-connected project (a kapi.yaml with a server: block, with the
bowrain plugin installed) a SYNC column reports each file's pending-push
standing ("2 to push" / "synced"), derived from the sync cache.

  kapi ls
  kapi ls src/
  kapi ls --stats
  kapi ls --untracked`,
		RunE: func(cmd *cobra.Command, args []string) error {
			recipePath, err := RequireProjectPath(cmd)
			if err != nil {
				return err
			}
			proj, err := coreproj.Load(recipePath)
			if err != nil {
				return fmt.Errorf("load kapi.yaml: %w", err)
			}
			root := filepath.Dir(recipePath)
			ctx := cmd.Context()

			if untracked {
				res, uerr := a.UntrackedContent(proj, recipePath, args)
				if uerr != nil {
					return uerr
				}
				return output.Print(cmd, res)
			}

			out := output.LsOutput{HasStats: stats}
			seen := map[string]bool{}
			var unreadable []error
			// A file two items match takes its format from the item that claims
			// its values, so the items declared for comments alone come last.
			var items, commentItems []coreproj.IteratedItem
			for _, it := range proj.IterateContent() {
				if it.Item.Comments.Only {
					commentItems = append(commentItems, it)
				} else {
					items = append(items, it)
				}
			}
			ordered := slices.Concat(items, commentItems)
			// Every pattern resolves in one walk that skips the excluded and
			// ignored directories, as content resolution does. A pattern that
			// cannot be expanded fails the listing rather than shortening it:
			// it is the listing a user checks to confirm the recipe tracks
			// what they think it does.
			expanded, gerr := coreproj.ExpandItems(proj, root, ordered, coreproj.GlobOptions{
				Excludes: proj.Defaults.Exclude,
				Ignore:   ignore.ForProjectDir(root),
			})
			if gerr != nil {
				return gerr
			}
			for k, it := range ordered {
				for _, rp := range expanded[k] {
					if seen[rp] || !MatchesPathPrefix(rp, args) {
						continue
					}
					fmtName := ""
					if it.Item.Format != nil {
						fmtName = coreproj.ResolveFormat(it.Item.Format.Name)
					}
					if fmtName == "" {
						if ext := filepath.Ext(rp); ext != "" {
							if det, derr := a.FormatReg.Detect(ext, registry.DetectOptions{ExtensionOnly: true}); derr == nil {
								fmtName = string(det)
							}
						}
					}
					if fmtName == "" {
						continue
					}
					seen[rp] = true
					entry := output.LsEntry{Path: rp, Format: fmtName}
					if stats {
						blocks, words, cerr := a.CountFileBlocksIn(ctx, root, filepath.Join(root, rp), registry.FormatID(fmtName), proj.Defaults.SourceLanguage,
							coreproj.MergeFormatConfig(proj.Defaults.Formats, fmtName, &it.Item))
						if cerr != nil {
							entry.Error = cerr.Error()
							unreadable = append(unreadable, fmt.Errorf("%s: %w", rp, cerr))
						}
						entry.Blocks, entry.Words = blocks, words
						out.Blocks += blocks
						out.Words += words
					}
					out.Files = append(out.Files, entry)
				}
			}
			sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Path < out.Files[j].Path })
			out.Total = len(out.Files)
			// Connected project: fold in the per-file sync standing via the
			// plugin's server-ls plumbing (a SYNC column, like status's
			// server section), the built-in owns the verb in every install.
			a.MergeServerLs(cmd, recipePath, proj, &out, args)
			if err := output.Print(cmd, out); err != nil {
				return err
			}
			if len(unreadable) > 0 {
				return fmt.Errorf("%d file(s) could not be read for --stats:\n%w", len(unreadable), errors.Join(unreadable...))
			}
			return nil
		},
	}
	AddProjectFlag(cmd)
	output.AddFlags(cmd.Flags())
	cmd.Flags().BoolVarP(&stats, "stats", "s", false, "show per-file block and word counts")
	cmd.Flags().BoolVar(&untracked, "untracked", false, "list readable files no collection tracks")
	cmd.MarkFlagsMutuallyExclusive("stats", "untracked")
	return cmd
}

// NewRmCmd returns `kapi rm`, stop tracking files matching the given patterns.
func NewRmCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "rm <pattern> [pattern...]",
		Short:   "Remove file patterns from the project's content",
		GroupID: "work",
		Long: `Stop tracking files matching the given patterns.

If a pattern matches one added with 'kapi add', the mapping is removed.
Otherwise the pattern is added to the exclude list so those files are skipped.

  kapi rm "src/**/*.html"       # remove the mapping
  kapi rm "src/legacy/*.html"   # exclude matching files`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			recipePath, err := RequireProjectPath(cmd)
			if err != nil {
				return err
			}
			proj, err := coreproj.Load(recipePath)
			if err != nil {
				return fmt.Errorf("load kapi.yaml: %w", err)
			}
			root := filepath.Dir(recipePath)

			var result output.RmOutput
			for _, pattern := range args {
				result.Entries = append(result.Entries, RmPattern(proj, root, pattern))
			}
			if err := coreproj.Save(recipePath, proj); err != nil {
				return fmt.Errorf("save kapi.yaml: %w", err)
			}
			return output.Print(cmd, result)
		},
	}
	AddProjectFlag(cmd)
	output.AddFlags(cmd.Flags())
	return cmd
}
