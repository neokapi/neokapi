package flow

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
)

// commitTargetsTool is the implicit trailing step of any run against a store
// that outlives it. For every block that carries a target for the run's locale it
// writes a `targets/<locale>` overlay to the session, so a later `kapi merge`
// (which replays those overlays via the hydrate step) materializes the localized
// file.
//
// It exists because the channel-based translate tools (recycle, and any
// other capability-typed Produce BaseTool) set the target on the in-flight
// block but do NOT implement SessionTool, so without this step a run would
// discard their work when the output stream is drained — and a file-writing run
// would leave the store claiming the block was never translated. Bespoke
// SessionTools (e.g. pseudo-translate) already write their own overlay; this
// step is idempotent and simply re-affirms the same `targets/<locale>` key from
// the block's final target text, so it is safe to append unconditionally.
type commitTargetsTool struct {
	tool.BaseTool
	locale model.LocaleID
}

func newCommitTargetsTool(locale model.LocaleID) *commitTargetsTool {
	t := &commitTargetsTool{locale: locale}
	t.ToolName = "commit-targets"
	t.ToolDescription = "Commit block target text as targets/<locale> overlays"
	return t
}

func (t *commitTargetsTool) SessionProcess(ctx context.Context, sess blockstore.Session, in <-chan *model.Part, out chan<- *model.Part) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part, ok := <-in:
			if !ok {
				return nil
			}
			if err := t.commitOne(ctx, sess, part); err != nil {
				return err
			}
			select {
			case out <- part:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}

func (t *commitTargetsTool) commitOne(ctx context.Context, sess blockstore.Session, part *model.Part) error {
	if part == nil || part.Resource == nil {
		return nil
	}
	b, ok := part.Resource.(*model.Block)
	if !ok || b == nil || !b.Translatable || b.ID == "" {
		return nil
	}
	tgt, ok := b.TargetEdition(t.locale)
	if !ok || len(tgt.Runs) == 0 {
		return nil
	}
	// The stamp names the source as read, not the source as this step sees it:
	// unredact may have put the originals back by now, and a script may have
	// edited the wording, and a merge compares the stamp with the source it
	// reads from the file.
	if err := blockstore.PutTarget(ctx, sess, b, t.locale, blockstore.TargetOverlay{
		Runs:        tgt.Runs,
		Status:      string(tgt.Status),
		Source:      blockstore.BlockSourceStamp(b),
		SourceCodes: blockstore.BlockSourceCodes(b),
		Origin:      blockstore.OverlayOrigin(tgt.Origin),
	}); err != nil {
		return fmt.Errorf("commit-targets: %w", err)
	}
	return nil
}
