package jobs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
	"github.com/neokapi/neokapi/core/venue"
)

const noteOverlay = model.OverlayType("note")

// markBlock stores what update leaves on the one block a project holds, as a
// change made in the web app does.
func (f *unchangedFixture) markBlock(t *testing.T, update func(*model.Block)) {
	t.Helper()
	held := f.held(t)
	_, err := f.deps.ContentStore.UpdateBlock(t.Context(), f.project, "main", held.ID, func(sb *venue.StoredBlock) error {
		update(sb.Block)
		return nil
	})
	require.NoError(t, err)
}

// held is the one block the project holds.
func (f *unchangedFixture) held(t *testing.T) *model.Block {
	t.Helper()
	rows, err := f.deps.ContentStore.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.project, Stream: "main", ItemName: unchangedItem})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	return rows[0].Block
}

func anasNote() model.Span {
	return model.Span{
		ID:    "note-1",
		Range: model.BlockAnchor(),
		Props: map[string]string{"author_id": "u-ana", "author": "Ana", "created_at": "2026-12-01T08:00:00Z"},
		Value: &model.Notes{Items: []*model.NoteAnnotation{{Text: "Legal asked for this wording.", From: "Ana"}}},
	}
}

// A note a person left on a sentence stays when the sentence is edited in its
// file and pushed, and when the push sends the sentence as it was.
func TestPushKeepsTheNotesPeopleLeft(t *testing.T) {
	f := newUnchangedFixture(t)
	f.push(t, paragraph("p1", "Sign in with Acme.", ""))
	f.markBlock(t, func(b *model.Block) { b.AddOverlaySpan(noteOverlay, anasNote()) })

	f.push(t, paragraph("p1", "Sign in with your Acme account.", ""))
	require.Equal(t, "Sign in with your Acme account.", f.held(t).SourceText())
	note := f.held(t).OverlaySpan(noteOverlay, "note-1")
	require.NotNil(t, note, "the push deleted a note a person left")
	assert.Equal(t, anasNote().Props, note.Props)
	assert.Equal(t, anasNote().Value, note.Value)

	// Sent again as it is, the block the note is on is not even written.
	before := f.footprint(t)
	f.push(t, paragraph("p1", "Sign in with your Acme account.", ""))
	assert.Zero(t, rewritten(before.blocks, f.footprint(t).blocks), "a note makes an unchanged block look changed")
	assert.NotNil(t, f.held(t).OverlaySpan(noteOverlay, "note-1"))
}

// A name a person marked keeps its mark, on the same words, when the text
// around it is edited.
func TestPushKeepsTheNamesPeopleMarked(t *testing.T) {
	f := newUnchangedFixture(t)
	f.push(t, paragraph("p1", "Sign in with Acme.", ""))
	f.markBlock(t, func(b *model.Block) {
		b.AddOverlaySpan(model.OverlayEntity, model.Span{
			ID:    "entity:0",
			Range: model.RangeAnchor(b.SourceRuns(), 13, 17),
			Value: &model.EntityAnnotation{Text: "Acme", Type: model.EntityOrganization, DNT: true, Source: model.ExtractionSourceManual},
		})
	})

	f.push(t, paragraph("p1", "Sign in with your Acme account.", ""))
	b := f.held(t)
	mark := b.OverlaySpan(model.OverlayEntity, "entity:0")
	require.NotNil(t, mark, "the push deleted a mark a person made")
	assert.Equal(t, "Acme", model.RunsText(mark.Range.ExtractRuns(b.SourceRuns())))
}

// The desktop editor sends a block it saved a translation on without the file
// it is in. That push keeps the marks on the block too, whether or not the
// editor's copy had them.
func TestPushOfABlockWithoutItsFileKeepsItsMarks(t *testing.T) {
	f := newUnchangedFixture(t)
	f.push(t, paragraph("p1", "Sign in with Acme.", ""))
	saved := f.held(t)
	f.markBlock(t, func(b *model.Block) { b.AddOverlaySpan(noteOverlay, anasNote()) })

	saved.SetTargetText("nb", "Logg inn med Acme.")
	job := uploadPush(t, f.deps, "job-without-its-file", f.project, []*pb.SyncBlock{venue.BlockToProto(saved, "")}, nil)
	require.NoError(t, ProcessSyncPushJobForTest(t.Context(), f.deps, job.ID))

	assert.Equal(t, "Logg inn med Acme.", f.held(t).TargetText("nb"), "the translation the editor saved")
	assert.NotNil(t, f.held(t).OverlaySpan(noteOverlay, "note-1"), "saving a translation deleted a note")
}

// A push cannot sign a note with somebody's name, or say that a person marked a
// name so that nobody is asked to review it.
func TestPushSpeaksForNobody(t *testing.T) {
	f := newUnchangedFixture(t)
	b := paragraph("p1", "Sign in with Acme.", "")
	b.AddOverlaySpan(noteOverlay, anasNote())
	b.AddOverlaySpan(model.OverlayEntity, model.Span{
		ID:    "entity:0",
		Range: model.RangeAnchor(b.SourceRuns(), 13, 17),
		Value: &model.EntityAnnotation{Text: "Acme", Source: model.ExtractionSourceManual},
	})

	f.push(t, b)
	assert.Nil(t, f.held(t).OverlayOf(noteOverlay))
	assert.Nil(t, f.held(t).OverlayOf(model.OverlayEntity))
}
