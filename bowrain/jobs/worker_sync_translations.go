package jobs

import (
	"context"
	"fmt"
	"maps"
	"slices"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
)

// The translations a push brings from the project's files.
//
// Most formats keep each language in a file of its own. A push sends the
// translations of those files apart from the texts, as a list
// (venue.FileTranslation): those of texts the venue has no translation of, and
// those that somebody corrected in the files. They land in the push's
// transaction, with the texts, so a run that starts once the push has landed
// drafts none of them.

// stageTranslationChunk decodes one translations chunk.
func stageTranslationChunk(chunk *pb.SyncChunk) ([]venue.FileTranslation, error) {
	out := make([]venue.FileTranslation, 0, len(chunk.Translations))
	for _, st := range chunk.Translations {
		t, err := venue.ProtoToTranslation(st)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// pusherHolds is what the member who pushed holds in the project, for the
// content the push writes: the principal the server resolved for the request.
// A push that recorded none holds nothing.
func pusherHolds(ctx context.Context, projectID, actor string) func(p platauth.Permission, locale string) bool {
	who, err := pushPrincipal(ctx, projectID, actor)
	return func(p platauth.Permission, locale string) bool {
		return err == nil && who.Holds(principal.Need{Permission: p}) && (locale == "" || who.ReachesLanguage(locale))
	}
}

// addFileTranslations puts each sent translation on the text it translates,
// when neither the stream nor the push itself holds one in that language, or
// when it corrects the one the stream holds (takesCorrection). A text the push
// carries takes it on its staged block. A text the stream holds
// already comes back as one more group, which writes onto the stored row
// (stagedGroup.rows).
//
// The pusher needs what an edit of the translation on the web needs: the
// permission to translate into the language and what the access state of the
// text asks for. A translation they may not write is counted as refused, and
// everything else lands. One of a text neither side knows is left out.
//
// stored holds the rows of the items the push carries blocks of. It runs once
// the push has settled which source each block keeps, and before the gate
// judges the push.
//
// A correction that the stream does not take is counted in the push's report: the
// translation that is there was changed or approved after the file was written.
func addFileTranslations(
	ctx context.Context,
	tx store.PushApplier,
	projectID, stream, actor string,
	source model.LocaleID,
	staged []stagedGroup,
	stored map[string][]*venue.StoredBlock,
	sent []venue.FileTranslation,
) ([]stagedGroup, *venue.PushTranslations, error) {
	if len(sent) == 0 {
		return staged, nil, nil
	}
	carried := map[unitRef]*model.Block{}
	for _, g := range staged {
		for _, b := range g.Blocks {
			carried[unitRef{item: g.ItemName, unit: convergence.BlockKey(b)}] = b
		}
	}
	byItem := map[string][]venue.FileTranslation{}
	for _, t := range sent {
		byItem[t.Item] = append(byItem[t.Item], t)
	}
	holds := pusherHolds(ctx, projectID, actor)
	report := &venue.PushTranslations{
		Taken: map[string]int{}, Corrected: map[string]int{}, Kept: map[string]int{}, Refused: map[string]int{},
	}

	for _, item := range slices.Sorted(maps.Keys(byItem)) {
		rows, read := stored[item]
		if !read {
			var err error
			if rows, err = tx.GetBlocks(ctx, store.BlockQuery{ProjectID: projectID, Stream: stream, ItemName: item}); err != nil {
				return nil, nil, fmt.Errorf("read the stored rows of %q: %w", item, err)
			}
		}
		byUnit := make(map[string]*venue.StoredBlock, len(rows))
		ids := make([]string, 0, len(rows))
		for _, r := range rows {
			byUnit[storedUnit(r)] = r
			ids = append(ids, r.ID)
		}
		var limited map[string]store.BlockAccess
		if len(ids) > 0 {
			var err error
			if limited, err = tx.LimitedBlocks(ctx, projectID, stream, ids); err != nil {
				return nil, nil, err
			}
		}

		edited, err := correctsServerEdits(ctx, tx, projectID, stream, byItem[item], byUnit)
		if err != nil {
			return nil, nil, err
		}

		group := stagedGroup{ItemName: item}
		onto := map[string]*model.Block{} // unit → the copy of its row the group writes
		for _, t := range byItem[item] {
			locale := string(t.Key.Locale)
			row, block := byUnit[t.Unit], carried[unitRef{item: item, unit: t.Unit}]
			if block == nil {
				block = onto[t.Unit]
			}
			switch {
			case model.NormalizeLocale(t.Key.Locale) == model.NormalizeLocale(source), row == nil && block == nil:
				continue
			case block != nil && holdsTranslation(block, t.Key), row != nil && holdsTranslation(row.Block, t.Key) && !t.Corrects:
				continue
			case block != nil && !block.AsksForTranslation(), block == nil && !row.AsksForTranslation():
				continue
			}
			var access store.BlockAccess
			if row != nil {
				access = limited[row.ID]
			}
			if !holds(platauth.PermTranslate, locale) || !bstore.AccessPermits(access, actor, locale, holds) {
				report.Refused[locale]++
				continue
			}
			count := report.Taken
			if row != nil && holdsTranslation(row.Block, t.Key) {
				held, _ := row.Edition(t.Key)
				switch {
				case model.RunsRevision(t.Key, held.Runs) == model.RunsRevision(t.Key, t.Edition.Runs):
					continue
				case !takesCorrection(t, held, edited[translationOf(row, t.Key)]):
					report.Kept[locale]++
					continue
				}
				count = report.Corrected
			}
			if block == nil {
				block = copyForTranslation(row)
				onto[t.Unit] = block
				group.Blocks = append(group.Blocks, block)
				held := *row
				held.Block = block
				group.rows = append(group.rows, &held)
			}
			block.SetTargetEdition(t.Key, landingEdition(t.Edition, venue.SourceRevision(block, source)))
			count[locale]++
		}
		if len(group.rows) > 0 {
			staged = append(staged, group)
		}
	}
	return staged, report, nil
}

// translationOf names the translation of a stored row as the block history does.
func translationOf(row *venue.StoredBlock, key model.EditionKey) store.TargetRef {
	return store.TargetRef{BlockID: row.ID, Locale: variantText(key)}
}

// correctsServerEdits reports which of the translations that sent corrects were
// written on the server.
func correctsServerEdits(ctx context.Context, tx store.PushApplier, projectID, stream string, sent []venue.FileTranslation, rows map[string]*venue.StoredBlock) (map[store.TargetRef]bool, error) {
	var asked []store.TargetRef
	for _, t := range sent {
		if row := rows[t.Unit]; t.Corrects && row != nil && holdsTranslation(row.Block, t.Key) {
			asked = append(asked, translationOf(row, t.Key))
		}
	}
	return tx.TranslationsEditedOnServer(ctx, projectID, stream, asked)
}

// takesCorrection reports whether the correction t takes the place of held, the
// translation the stream has. It does when it was made from that wording. A
// checkout with no record of what the file had before, such as one in CI, sends no
// earlier wording with it. The correction then takes the place of a translation that nobody
// approved, wrote (edited) or took out on the server.
func takesCorrection(t venue.FileTranslation, held model.Edition, edited bool) bool {
	if slices.Contains(t.Replaces, model.RunsRevision(t.Key, held.Runs)) {
		return true
	}
	return model.RunsHaveContent(held.Runs) && !(edited && store.WrittenByHand(held)) &&
		model.TargetStatus(held.Status).Rank() <= model.TargetStatusTranslated.Rank()
}

// landingEdition is a sent translation as the stream takes it, for a text whose
// source is at revision there. One made for another source is approved for
// neither, so it lands as a translation nobody has approved
// (sourceMerge.stayTranslations).
func landingEdition(e model.Edition, revision string) model.Edition {
	forAnother := e.Derived != nil && e.Derived.Rev != "" && e.Derived.Rev != revision
	if e.Status == "" || forAnother && model.TargetStatus(e.Status).Rank() > model.TargetStatusTranslated.Rank() {
		e.Status = model.Status(refusedRung(e.Runs, ""))
	}
	return e
}

// writeBackGroup writes a group's translations onto the stored rows of its
// blocks. The push holds the stream, so a row that changed since it was read
// is a fault of the store and not of the push.
func writeBackGroup(ctx context.Context, tx store.PushApplier, projectID, stream string, g stagedGroup) error {
	wrote, err := tx.WriteBackBlocks(ctx, projectID, stream, g.rows)
	if err != nil {
		return fmt.Errorf("store the translations of %s: %w", g.ItemName, err)
	}
	if len(wrote.Skipped) > 0 {
		return fmt.Errorf("store the translations of %s: %d of its blocks changed while the push had them locked", g.ItemName, len(wrote.Skipped))
	}
	return nil
}

// storedUnit is the key a stored row files its text under.
func storedUnit(r *venue.StoredBlock) string {
	if r.SourceID != "" {
		return r.SourceID
	}
	return r.ID
}

// holdsTranslation reports whether b has an edition under key, an empty one
// included: somebody who took a translation out left it empty.
func holdsTranslation(b *model.Block, key model.EditionKey) bool {
	_, held := b.Edition(key)
	return held
}

// copyForTranslation is a stored block with what its row holds: its source and
// the source's status, its properties and its overlays. It has none of the
// translations and annotations, which the store keeps in rows of their own and
// leaves as they are.
func copyForTranslation(row *venue.StoredBlock) *model.Block {
	b := &model.Block{
		ID: row.ID, Name: row.Name, Key: storedUnit(row), Type: row.Type, MimeType: row.MimeType,
		Translatable: row.Translatable, SourceLocale: row.SourceLocale,
		Properties: row.Properties, Overlays: row.Overlays,
	}
	src, _ := row.Edition(model.EditionKey{})
	b.SetSourceRuns(src.Runs)
	b.SetEditionStatus(model.EditionKey{}, src.Status)
	return b
}

// languagesOf lists the languages of translations.
func languagesOf(translations []venue.FileTranslation) []string {
	out := make([]string, 0, 4)
	for _, t := range translations {
		if l := string(t.Key.Locale); !slices.Contains(out, l) {
			out = append(out, l)
		}
	}
	return out
}
