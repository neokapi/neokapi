package cli

import (
	"github.com/spf13/cobra"

	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/neokapi/neokapi/host/output"
)

// The navigation verbs (C-06). Each wraps the host function its MCP tool of
// the same name calls, so --json here is the tool's structured result and the
// server endpoint's body.

func newContextNeighboursCmd(a *App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "neighbours <kind:id>",
		Short: "List what one node of the context graph links to",
		Long: `List the one-step links of one node of the project's context graph, one shelf
per kind of connection, each with its count and the first few items.

A node is named kind:id:

  block:<content key>      a block, as the other answers name it
  concept:<id>             a concept in the terms store (term:<id> works too)
  point:<profile/channel>  a point; point: alone is the project default
  collection:<name>        a collection the recipe declares
  document:<path>          a file
  voice:<name>             a voice profile
  decision:<doc|unit|loc>  a recorded decision
  person:<actor>           a person who recorded decisions

The text output is a summary. --json gives every shelf with its page of items,
and each item's ref is a node you can ask about next.`,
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
		Example: "  kapi context similar block:k1_3f2a --mode terms\n" +
			"  kapi context similar block:k1_3f2a --mode wording --json",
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

A health measure the project cannot answer is listed as not shown, never as
zero. The text output shows the largest tiles; --json lists every tile.`,
		Example: "  kapi context map\n" +
			"  kapi context map support/docs\n" +
			"  kapi context map support/docs --by kind --json",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			by, _ := cmd.Flags().GetString("by")
			req := contextnav.MapRequest{By: contextnav.MapBy(by)}
			if len(args) == 1 {
				req.Zoom, req.Point = true, args[0]
			}
			res, err := a.ContextMap(cmd.Context(), cmd, req)
			if err != nil {
				return err
			}
			return output.Print(cmd, res)
		},
	}
	cmd.Flags().String("by", "", "how a named point is laid out: document (default) or kind")
	AddProjectFlag(cmd)
	return cmd
}
