package commands

import (
	"cmp"

	"github.com/neokapi/neokapi/bowrain/plugin/commands/output"
	"github.com/neokapi/neokapi/cli"
	"github.com/neokapi/neokapi/core/model"
	shared "github.com/neokapi/neokapi/host/output"
	"github.com/neokapi/neokapi/host/venue/client"
	bconn "github.com/neokapi/neokapi/host/venue/source"
	"github.com/spf13/cobra"
)

var streamCmd = &cobra.Command{
	Use:   "stream",
	Short: "Manage streams",
	Long:  `Create, list, merge, diff, and archive streams for content branching.`,
}

var streamListCmd = &cobra.Command{
	Use:   "list",
	Short: "List project streams",
	RunE:  runStreamList,
}

var streamCreateCmd = &cobra.Command{
	Use:   "create <name>",
	Short: "Create a new stream",
	Args:  cobra.ExactArgs(1),
	RunE:  runStreamCreate,
}

var streamDiffCmd = &cobra.Command{
	Use:   "diff <stream>",
	Short: "Compare a stream with its parent",
	Long: `Compare a stream with the stream it was created from, as both are now:

  +  a text or a translation that only the stream has
  ~  one that reads differently, with what the parent says below it
  -  one that only the parent has

The list goes by document, in reading order, with the language in front of a
translation. Text output lists the first differences. Add --all for every one, or
--json.`,
	Args: cobra.ExactArgs(1),
	RunE: runStreamDiff,
}

var streamMergeCmd = &cobra.Command{
	Use:   "merge <stream>",
	Short: "Merge stream into its parent",
	Args:  cobra.ExactArgs(1),
	RunE:  runStreamMerge,
}

var streamArchiveCmd = &cobra.Command{
	Use:   "archive <stream>",
	Short: "Archive a stream",
	Args:  cobra.ExactArgs(1),
	RunE:  runStreamArchive,
}

var streamTagCmd = &cobra.Command{
	Use:   "tag <name>",
	Short: "Tag the stream's translations as a release",
	Long: `Tag the current stream's translations, as they stand now, as the release
<name>. The server keeps a copy of them with the tag, so a build of that
release pulls the same translations however the stream moves on:

  kapi pull --at <name>

Run it when you cut the release. The stream is the active one (--stream,
KAPI_STREAM, kapi.yaml, or the current git branch).`,
	Args: cobra.ExactArgs(1),
	RunE: runStreamTag,
}

var streamStatusCmd = &cobra.Command{
	Use:   "status [stream]",
	Short: "Show the status of a stream",
	Long: `Show the status of the current (or named) stream: its state, how many
texts and translations differ from its parent, how many remote changes are
available to pull, and how many local blocks are pending push.

With no argument, the active stream (resolved from --stream, KAPI_STREAM,
kapi.yaml, or the current git branch) is used.`,
	Args: cobra.MaximumNArgs(1),
	RunE: runStreamStatus,
}

func init() {
	streamListCmd.Flags().Bool("all", false, "Include archived streams")
	streamCreateCmd.Flags().String("parent", "main", "Parent stream to branch from")
	streamCreateCmd.Flags().String("description", "", "Stream description")
	streamMergeCmd.Flags().Bool("dry-run", false, "Show what would be merged without merging")

	shared.AddAllFlag(streamDiffCmd.Flags())

	addProjectFlag(streamCmd)
	streamCmd.AddCommand(streamListCmd)
	streamCmd.AddCommand(streamCreateCmd)
	streamCmd.AddCommand(streamDiffCmd)
	streamCmd.AddCommand(streamMergeCmd)
	streamCmd.AddCommand(streamArchiveCmd)
	streamCmd.AddCommand(streamStatusCmd)
	streamCmd.AddCommand(streamTagCmd)
	cli.RegisterCommandFactory(func(parent *cobra.Command, _ *cli.App) { parent.AddCommand(streamCmd) })
}

func runStreamList(cmd *cobra.Command, args []string) error {
	proj, err := requireProject(cmd)
	if err != nil {
		return err
	}
	conn, err := bconn.NewSourceConnector(cmd.Context(), app, proj, app.FormatReg)
	if err != nil {
		return err
	}
	defer conn.Close()

	includeArchived, _ := cmd.Flags().GetBool("all")
	streams, err := conn.Client().ListStreams(cmd.Context(), includeArchived)
	if err != nil {
		return err
	}

	return output.Print(cmd, listedStreams(streams, conn.Stream()))
}

// listedStreams lists the streams of a project. active is the one the checkout is
// on, and a checkout that names none is on main.
func listedStreams(streams []client.StreamInfo, active string) output.StreamListOutput {
	out := output.StreamListOutput{Streams: make([]output.StreamEntry, 0, len(streams))}
	for _, s := range streams {
		out.Streams = append(out.Streams, output.StreamEntry{
			Name:        s.Name,
			Parent:      s.Parent,
			Description: s.Description,
			Archived:    s.Archived,
			Active:      s.Name == cmp.Or(active, "main"),
		})
	}
	return out
}

func runStreamCreate(cmd *cobra.Command, args []string) error {
	proj, err := requireProject(cmd)
	if err != nil {
		return err
	}
	conn, err := bconn.NewSourceConnector(cmd.Context(), app, proj, app.FormatReg)
	if err != nil {
		return err
	}
	defer conn.Close()

	parent, _ := cmd.Flags().GetString("parent")
	description, _ := cmd.Flags().GetString("description")

	stream, err := conn.Client().CreateStream(cmd.Context(), client.CreateStreamRequest{
		Name:        args[0],
		Parent:      parent,
		Description: description,
	})
	if err != nil {
		return err
	}

	out := output.StreamCreateOutput{
		Name:        stream.Name,
		Parent:      stream.Parent,
		Description: stream.Description,
	}
	return output.Print(cmd, out)
}

func runStreamTag(cmd *cobra.Command, args []string) error {
	proj, err := requireProject(cmd)
	if err != nil {
		return err
	}
	conn, err := bconn.NewSourceConnector(cmd.Context(), app, proj, app.FormatReg)
	if err != nil {
		return err
	}
	defer conn.Close()

	tag, err := conn.Client().TagRelease(cmd.Context(), args[0])
	if err != nil {
		return err
	}
	return output.Print(cmd, output.StreamTagOutput{
		Name:     tag.Name,
		Stream:   tag.Stream,
		Kind:     tag.Kind,
		Cursor:   tag.Cursor,
		Snapshot: tag.Snapshot,
	})
}

func runStreamDiff(cmd *cobra.Command, args []string) error {
	proj, err := requireProject(cmd)
	if err != nil {
		return err
	}
	conn, err := bconn.NewSourceConnector(cmd.Context(), app, proj, app.FormatReg)
	if err != nil {
		return err
	}
	defer conn.Close()

	limit := shared.TextLimit(cmd)
	diff, err := conn.Client().DiffStream(cmd.Context(), args[0], limit == 0 || output.ResolveFormat(cmd) != output.FormatText)
	if err != nil {
		return err
	}
	out := output.StreamDiffOutput{
		Stream: diff.StreamName, Parent: diff.ParentName,
		Added: diff.Added, Modified: diff.Modified, Removed: diff.Removed,
		Changes: make([]output.DiffChangeEntry, len(diff.Changes)), TextLimit: limit,
	}
	for i, c := range diff.Changes {
		out.Changes[i] = output.DiffChangeEntry{
			ChangeType: c.ChangeType, Document: c.Place.Doc, Block: c.Place.Block, Locale: c.Locale,
			Source: model.RunsReadText(c.Source), Text: model.RunsReadText(c.Text), Was: model.RunsReadText(c.Was),
		}
	}
	return output.Print(cmd, out)
}

func runStreamMerge(cmd *cobra.Command, args []string) error {
	proj, err := requireProject(cmd)
	if err != nil {
		return err
	}
	conn, err := bconn.NewSourceConnector(cmd.Context(), app, proj, app.FormatReg)
	if err != nil {
		return err
	}
	defer conn.Close()

	dryRun, _ := cmd.Flags().GetBool("dry-run")
	result, err := conn.Client().MergeStream(cmd.Context(), args[0], dryRun)
	if err != nil {
		return err
	}

	out := output.StreamMergeOutput{
		Stream:         args[0],
		MergedBlocks:   result.MergedBlocks,
		AddedBlocks:    result.AddedBlocks,
		ModifiedBlocks: result.ModifiedBlocks,
		RemovedBlocks:  result.RemovedBlocks,
		DryRun:         dryRun,
	}
	return output.Print(cmd, out)
}

func runStreamArchive(cmd *cobra.Command, args []string) error {
	proj, err := requireProject(cmd)
	if err != nil {
		return err
	}
	conn, err := bconn.NewSourceConnector(cmd.Context(), app, proj, app.FormatReg)
	if err != nil {
		return err
	}
	defer conn.Close()

	if err := conn.Client().ArchiveStream(cmd.Context(), args[0]); err != nil {
		return err
	}

	out := output.StreamArchiveOutput{Stream: args[0]}
	return output.Print(cmd, out)
}

func runStreamStatus(cmd *cobra.Command, args []string) error {
	proj, err := requireProject(cmd)
	if err != nil {
		return err
	}
	conn, err := bconn.NewSourceConnector(cmd.Context(), app, proj, app.FormatReg)
	if err != nil {
		return err
	}
	defer conn.Close()

	// Resolve the target stream: explicit arg wins, else the active stream.
	target := conn.Stream()
	if len(args) > 0 && args[0] != "" {
		target = args[0]
		conn.SetStream(target)
	}
	if target == "" {
		target = "main"
	}

	out := output.StreamStatusOutput{
		Stream: target,
		Active: target == conn.Stream(),
		Ahead:  0,
		Behind: 0,
	}

	// Look the stream up among server streams to learn its parent and state.
	streams, err := conn.Client().ListStreams(cmd.Context(), true)
	if err != nil {
		return err
	}
	for _, s := range streams {
		if s.Name == target {
			out.Exists = true
			out.Parent = s.Parent
			out.Description = s.Description
			out.Archived = s.Archived
			break
		}
	}
	// main has no parent to compare it with.
	if target == "main" {
		out.Exists = false // rendered as the base stream, no parent diff
		out.Parent = ""
	}

	// Compare the stream with its parent (only meaningful for
	// non-main streams that exist on the server).
	if out.Exists && target != "main" {
		diff, err := conn.Client().DiffStream(cmd.Context(), target, false)
		if err != nil {
			return err
		}
		if diff.ParentName != "" {
			out.Parent = diff.ParentName
		}
		out.AddedVsParent, out.ModifiedVsParent, out.RemovedVsParent = diff.Added, diff.Modified, diff.Removed
		out.Ahead = diff.Total()
	}

	// Behind / pending push: reuse the connector's sync status, which counts
	// local pending push and queries the server for pending pull on this stream.
	status, err := conn.Status(cmd.Context())
	if err == nil && status != nil {
		out.PendingPush = status.PendingPush
		out.Behind = status.PendingPull
	}

	return output.Print(cmd, out)
}
