package cli

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/host"
	"github.com/neokapi/neokapi/host/output"
)

// The navigation verbs (the context retrieval AD). Each wraps the host function its MCP tool of
// the same name calls, so --json here is the tool's structured result and the
// server endpoint's body.

func newContextNeighboursCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "neighbours <kind:id>",
		Short: "List what one node of the context graph links to",
		Long: `List the one-step links of one node of the project's context graph, one shelf
per kind of connection, each with its count and the first few items.

Write a node as kind:id:

  block:<content key>      a block, as in the other answers
  concept:<id>             a concept in the terms store (term:<id> works too)
  point:<profile/channel>  a point; point: alone is the project default
  collection:<name>        a collection kapi.yaml declares
  document:<path>          a file
  voice:<name>             a voice profile
  decision:<doc|unit|loc>  a recorded decision
  person:<actor>           a person who recorded decisions

The text output is a summary. --json gives every shelf with its page of items,
and each item's ref is a node you can pass to the next call.`,
		Example: "  kapi context neighbours term:c-memory\n" +
			"  kapi context neighbours point:support/docs\n" +
			"  kapi context neighbours concept:c-memory --relation used_in --offset 10 --json",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref, err := contextnav.ParseRef(args[0])
			if err != nil {
				return err
			}
			relation, _ := cmd.Flags().GetString("relation")
			limit, _ := cmd.Flags().GetInt("limit")
			offset, _ := cmd.Flags().GetInt("offset")
			res, err := a.ContextNeighbours(cmd.Context(), cmd, contextnav.NeighboursRequest{
				Node: ref, Relation: relation, Limit: limit, Offset: offset,
			})
			if err != nil {
				return err
			}
			return output.Print(cmd, res)
		},
	}
	cmd.Flags().String("relation", "", "show one shelf only, e.g. used_in")
	cmd.Flags().Int("limit", contextnav.DefaultLimit, "items per shelf")
	cmd.Flags().Int("offset", 0, "where the page of --relation starts")
	AddProjectFlag(cmd)
	return cmd
}

func newContextSimilarCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "similar <block:key>",
		Short: "List the blocks like one block",
		Long: `List the blocks like one block, in one of three ways:

  point    the blocks of the same kind at the same point
  terms    the blocks that use the same terms, most shared first
  wording  the blocks that share its distinctive words

A wording match is approximate. It is for a person to read; kapi never acts on
it in a run.`,
		Example: "  kapi context similar block:5c2f64c7f21efd5fb5e3d6a499abe5eacb248ae6f6f0085387c9a056d10ef5fd --mode terms\n" +
			"  kapi context similar block:5c2f64c7f21efd5fb5e3d6a499abe5eacb248ae6f6f0085387c9a056d10ef5fd --mode wording --json",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			modeName, _ := cmd.Flags().GetString("mode")
			mode, err := contextnav.ParseSimilarMode(modeName)
			if err != nil {
				return err
			}
			key := args[0]
			if ref, perr := contextnav.ParseRef(key); perr == nil {
				key = ref.ID
			}
			limit, _ := cmd.Flags().GetInt("limit")
			res, err := a.ContextSimilar(cmd.Context(), cmd, contextnav.SimilarRequest{Block: key, Mode: mode, Limit: limit})
			if err != nil {
				return err
			}
			return output.Print(cmd, res)
		},
	}
	cmd.Flags().String("mode", string(contextnav.SimilarPoint), "point, terms or wording")
	cmd.Flags().Int("limit", contextnav.DefaultLimit, "max blocks")
	AddProjectFlag(cmd)
	return cmd
}

func newContextMapCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "map [point]",
		Short: "Show how the project's content sits on its points",
		Long: `Show the project's content laid out on its points (product and channel): how
many blocks sit at each, and how their decisions stand. Name a point to lay
that point out by file, or by kind with --by kind. The project default point
is written as an empty string ("").

Without a point, --by groups the project's files by any axis they sit on:
product, channel, a declared axis such as brand, mode or market, or collection
or file. --where keeps the files within a value, written axis=value and
repeatable. On a geo or range axis a value keeps the values inside it, so
--where market=nordics keeps content at no. --where market= with no value
keeps the files that sit on no market. The answer lists every axis the slice
can be grouped by next.

--lens summarises one kind of node instead, within the same --where filters:

  terms    concepts, sized by the blocks that use them, with the blocks that
           break the term and the open suggestions; --by status groups them
  voices   voice profiles, sized by the blocks each governs, with the check
           findings, failing tone rules and suggestions in that content
  people   people, agents and tools, sized by the decisions each recorded,
           with the reviews waiting on them and their open suggestions;
           --by kind groups them
  time     a strip of days, or weeks with --period week, sized by the
           operations on each and counted by kind

A health measure that is not available for the project is listed as not shown,
never as zero. The text output shows the largest tiles; --json lists every tile.`,
		Example: "  kapi context map\n" +
			"  kapi context map support/docs\n" +
			"  kapi context map support/docs --by kind --json\n" +
			"  kapi context map --by brand\n" +
			"  kapi context map --by channel --where product=support --where market=nordics\n" +
			"  kapi context map --lens terms --by status\n" +
			"  kapi context map --lens voices --where market=nordics\n" +
			"  kapi context map --lens time --period week",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			by, _ := cmd.Flags().GetString("by")
			where, _ := cmd.Flags().GetStringArray("where")
			if lens, _ := cmd.Flags().GetString("lens"); lens != "" && lens != string(contextnav.LensPlaces) {
				if len(args) == 1 {
					return errors.New("a lens summarises the whole project: drop the point, or name it as --where product=<profile> --where channel=<channel>")
				}
				l, err := contextnav.ParseLens(lens)
				if err != nil {
					return err
				}
				req := contextnav.LensRequest{Lens: l, GroupBy: by}
				req.Period, _ = cmd.Flags().GetString("period")
				req.Periods, _ = cmd.Flags().GetInt("periods")
				req.Limit, _ = cmd.Flags().GetInt("limit")
				for _, w := range where {
					f, err := contextnav.ParseAxisFilter(w)
					if err != nil {
						return err
					}
					req.Where = append(req.Where, f)
				}
				res, err := a.ContextLens(cmd.Context(), cmd, req)
				if err != nil {
					return err
				}
				return output.Print(cmd, res)
			}
			req := contextnav.MapRequest{By: contextnav.MapBy(by)}
			if len(args) == 1 {
				if len(where) > 0 {
					return errors.New("--where slices the whole project: drop the point, or name it as --where product=<profile> --where channel=<channel>")
				}
				req.Zoom, req.Point = true, args[0]
			} else if by != "" || len(where) > 0 {
				req = contextnav.MapRequest{GroupBy: by}
				for _, w := range where {
					f, err := contextnav.ParseAxisFilter(w)
					if err != nil {
						return err
					}
					req.Where = append(req.Where, f)
				}
			}
			res, err := a.ContextMap(cmd.Context(), cmd, req)
			if err != nil {
				return err
			}
			return output.Print(cmd, res)
		},
	}
	cmd.Flags().String("by", "", "the axis to group by (brand, market, collection, file, ...), or with a named point: document (default) or kind; with --lens, status (terms) or kind (people)")
	cmd.Flags().StringArray("where", nil, "keep the files within axis=value, or on no value of it with axis= (repeatable)")
	cmd.Flags().String("lens", "", "summarise one kind of node instead of places: terms, voices, people or time")
	cmd.Flags().String("period", "", "with --lens time: day (default) or week")
	cmd.Flags().Int("periods", 0, "with --lens time: how many periods the strip holds (default 14 days or 12 weeks)")
	cmd.Flags().Int("limit", 0, "with --lens: the most tiles listed (default 60)")
	AddProjectFlag(cmd)
	return cmd
}

func newContextImpactCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "impact",
		Short: "Show what a governance change would do before you make it",
		Long: `Show what one proposed change would do to the project, without making it:
which collections it moves or re-governs, how many approvals would go stale
because the context they were approved under would no longer be in force, and
roughly how many tokens re-drafting them would take.

Name one change:

  --move <collection>=<profile/channel>   move a collection to another point
  --voice <profile>=<voice>               bind another voice to a profile
                                          (defaults=<voice> for defaults.voice,
                                          pack:<name> for a starter pack)
  --term-rule <term>=<replacement>        add a term rule, held under --scope
                                          (a profile, default everywhere) for
                                          --locale (default every target language)

An approval goes stale when its governing context no longer matches the one in
force, which is what the staleness gate in kapi verify checks. The token
estimate prices each block as kapi up --plan does, before content-memory reuse.
kapi.yaml, the voice and the terms are changed in memory only.

The text output is a summary. --json lists every collection and language.`,
		Example: "  kapi context impact --move Docs=support/web\n" +
			"  kapi context impact --voice support=plain\n" +
			"  kapi context impact --term-rule berth=kai --locale nb --json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			change, err := impactChangeFromFlags(cmd)
			if err != nil {
				return err
			}
			res, err := a.ContextImpact(CmdContext(cmd), cmd, change)
			if err != nil {
				return err
			}
			return output.Print(cmd, res)
		},
	}
	cmd.Flags().String("move", "", "move a collection: <collection>=<profile/channel>")
	cmd.Flags().String("voice", "", "bind a voice: <profile>=<voice>, or defaults=<voice>")
	cmd.Flags().String("term-rule", "", "add a term rule: <term>=<replacement>")
	cmd.Flags().String("scope", "", "with --term-rule: the profile the rule holds under")
	cmd.Flags().String("locale", "", "with --term-rule: the target language of the replacement")
	AddProjectFlag(cmd)
	return cmd
}

// impactChangeFromFlags reads the one change the flags name.
func impactChangeFromFlags(cmd *cobra.Command) (contextnav.Change, error) {
	move, _ := cmd.Flags().GetString("move")
	voice, _ := cmd.Flags().GetString("voice")
	rule, _ := cmd.Flags().GetString("term-rule")
	named := 0
	for _, v := range []string{move, voice, rule} {
		if v != "" {
			named++
		}
	}
	if named != 1 {
		return contextnav.Change{}, errors.New("name one change: --move, --voice or --term-rule")
	}
	scope, _ := cmd.Flags().GetString("scope")
	locale, _ := cmd.Flags().GetString("locale")
	if rule == "" && (scope != "" || locale != "") {
		return contextnav.Change{}, errors.New("--scope and --locale qualify --term-rule")
	}
	switch {
	case move != "":
		return contextnav.ParseMove(move)
	case voice != "":
		return contextnav.ParseVoiceChange(voice)
	}
	change, err := contextnav.ParseTermRule(rule)
	change.Scope, change.Locale = scope, locale
	return change, err
}

func newContextExplainCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "explain <block:key | path>",
		Short: "Show how governance resolved for a block or a file",
		Long: `Show how the project's governance resolved for one block or one file, aspect
by aspect: the layers checked from the finest to the project default, the
binding that won and its validity window.

  voice        the voice profile bound at the point
  terms        the terms store that applies there
  constraints  the length and modality constraint, layered from every key
               that sets one
  span rules   not built yet

A block resolves through its file. kapi context <path> --explain reports the
point and the binding; this verb lists every layer behind them. The text
output is a summary; --json gives every layer.`,
		Example: "  kapi context explain docs/guide.md\n" +
			"  kapi context explain block:5c2f64c7f21efd5fb5e3d6a499abe5eacb248ae6f6f0085387c9a056d10ef5fd --json",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			req := contextnav.ExplainRequest{Path: args[0]}
			if ref, err := contextnav.ParseRef(args[0]); err == nil && ref.Kind == contextnav.KindBlock {
				req = contextnav.ExplainRequest{Block: ref.ID}
			}
			res, err := a.ContextExplain(CmdContext(cmd), cmd, req)
			if err != nil {
				return err
			}
			return output.Print(cmd, res)
		},
	}
	AddProjectFlag(cmd)
	return cmd
}

func newContextDecisionCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "decision <decision:document|unit|variant>",
		Short: "Show the context a decision was made in, and what changed since",
		Long: `Show the context a recorded decision was made in: the point, the voice profile
and the term rules that governed its block when the decision was recorded,
reconstructed from the project's operation log, beside the context now.

The reconstruction is checked against the fingerprint the decision recorded,
and reported as matches, differs or unrecorded. Then come the changes since,
and the context operations recorded after the decision.

Name a decision as kapi context neighbours lists it. The text output is a
summary; --json lists every change.`,
		Example: "  kapi context decision 'decision:app/en.json|berth|nb'\n" +
			"  kapi context decision 'decision:app/en.json|berth|nb' --json",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := host.DecisionArg(args[0])
			if err != nil {
				return err
			}
			limit, _ := cmd.Flags().GetInt("limit")
			res, err := a.ContextDecisionContext(CmdContext(cmd), cmd, contextnav.DecisionContextRequest{Decision: id, Limit: limit})
			if err != nil {
				return err
			}
			return output.Print(cmd, res)
		},
	}
	cmd.Flags().Int("limit", contextnav.DefaultLimit, "changes and operations listed")
	AddProjectFlag(cmd)
	return cmd
}
