package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

func markedName(id, text string, runs []model.Run, start, end int, source model.ExtractionSource) model.Span {
	return model.Span{ID: id, Range: model.RangeAnchor(runs, start, end),
		Value: &model.EntityAnnotation{Text: text, Type: model.EntityOrganization, Source: source}}
}

func TestKeepRecordedMarks(t *testing.T) {
	const manual, llm = model.ExtractionSourceManual, model.ExtractionSourceLLM
	stored := func(text string, kind model.OverlayType, spans ...model.Span) *venue.StoredBlock {
		b := model.NewBlock("row-1", text)
		b.Overlays = []model.Overlay{{Type: kind, Spans: spans}}
		return &venue.StoredBlock{Block: b, SourceID: "p1"}
	}
	runsOf := func(text string) []model.Run { return model.NewBlock("x", text).SourceRuns() }
	note := func(id string, at model.Anchor, text string) model.Span {
		return model.Span{ID: id, Range: at, Props: map[string]string{"author": "Ana"},
			Value: &model.Notes{Items: []*model.NoteAnnotation{{Text: text, From: "Ana"}}}}
	}
	const was = "Sign in with Acme now."
	acme := func(source model.ExtractionSource) model.Span {
		return markedName("entity:0", "Acme", runsOf(was), 13, 17, source)
	}

	tests := []struct {
		name string
		row  *venue.StoredBlock
		text string // the arriving text
		sent []model.Overlay
		kind model.OverlayType
		want map[string]string // id → the words the mark covers, "" for the block
	}{
		{"a note stays on a rewritten block", stored(was, noteOverlay, note("n1", model.BlockAnchor(), "why")),
			"Log on.", nil, noteOverlay, map[string]string{"n1": ""}},
		{"a note on words that are gone moves to the block", stored(was, noteOverlay, note("n1", model.RangeAnchor(runsOf(was), 13, 17), "why")),
			"Sign in with now.", nil, noteOverlay, map[string]string{"n1": ""}},
		{"a note on words follows them", stored(was, noteOverlay, note("n1", model.RangeAnchor(runsOf(was), 13, 17), "why")),
			"Please sign in with Acme now.", nil, noteOverlay, map[string]string{"n1": "Acme"}},
		{"a name a person marked follows its words", stored(was, model.OverlayEntity, acme(manual)),
			"Please, sign in with Acme now.", nil, model.OverlayEntity, map[string]string{"entity:0": "Acme"}},
		{"edits on both sides of the words leave the mark on them", stored(was, model.OverlayEntity, acme(manual)),
			"Log on to Acme today!", nil, model.OverlayEntity, map[string]string{"entity:0": "Acme"}},
		{"a mark goes when its words are replaced", stored(was, model.OverlayEntity, acme(manual)),
			"Sign in with Globex now.", nil, model.OverlayEntity, nil},
		{"a mark goes when its words could be in two places", stored(was, model.OverlayEntity, acme(manual)),
			"Acme says: log on to Acme today!", nil, model.OverlayEntity, nil},
		{"a longer word is another word", stored(was, model.OverlayEntity, acme(manual)),
			"Log on to Acmeville today!", nil, model.OverlayEntity, nil},
		{"an extracted name stays while the text does", stored(was, model.OverlayEntity, acme(llm)),
			was, nil, model.OverlayEntity, map[string]string{"entity:0": "Acme"}},
		{"an extracted name goes with the old text, which is read again", stored(was, model.OverlayEntity, acme(llm)),
			"Please, sign in with Acme now.", nil, model.OverlayEntity, nil},
		{"names the producer sent replace the extracted ones", stored(was, model.OverlayEntity, acme(llm)), was,
			[]model.Overlay{{Type: model.OverlayEntity, Spans: []model.Span{markedName("entity:0", "now", runsOf(was), 18, 21, llm)}}},
			model.OverlayEntity, map[string]string{"entity:0": "now"}},
		{"a sent name takes a free id beside a marked one", stored(was, model.OverlayEntity, acme(manual)), was,
			[]model.Overlay{{Type: model.OverlayEntity, Spans: []model.Span{markedName("entity:0", "now", runsOf(was), 18, 21, llm)}}},
			model.OverlayEntity, map[string]string{"entity:0": "Acme", "entity:1": "now"}},
		{"a sent copy of a marked name is that mark", stored(was, model.OverlayEntity, acme(manual)), was,
			[]model.Overlay{{Type: model.OverlayEntity, Spans: []model.Span{acme(manual), markedName("entity:1", "Acme", runsOf(was), 13, 17, llm)}}},
			model.OverlayEntity, map[string]string{"entity:0": "Acme"}},
		{"a name nobody here marked is not a person's", stored(was, model.OverlayEntity), was,
			[]model.Overlay{{Type: model.OverlayEntity, Spans: []model.Span{acme(manual), markedName("entity:1", "now", runsOf(was), 18, 21, llm)}}},
			model.OverlayEntity, map[string]string{"entity:1": "now"}},
		{"the producer's own segments are its own", stored(was, model.OverlaySegmentation, model.Span{ID: "s1", Range: model.RangeAnchor(runsOf(was), 0, 22)}),
			was, nil, model.OverlaySegmentation, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := model.NewBlock("p1", tt.text)
			b.Name = "p1"
			b.Overlays = tt.sent
			KeepRecordedMarks([]*venue.StoredBlock{tt.row}, []*model.Block{b})

			got := map[string]string{}
			if o := b.OverlayOf(tt.kind); o != nil {
				for _, s := range o.Spans {
					got[s.ID] = markedWords(s, b.SourceRuns())
					if s.Range.Kind == model.AnchorBlock {
						got[s.ID] = ""
					}
				}
			}
			if tt.want == nil {
				tt.want = map[string]string{}
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

// A push carries no note: not a new wording of one the server holds, not one
// signed with somebody's name, and not one on a block the server has not seen.
func TestKeepRecordedMarks_APushWritesNoNote(t *testing.T) {
	note := func(id, text string) model.Span {
		return model.Span{ID: id, Range: model.BlockAnchor(), Props: map[string]string{"author_id": "u-ana", "author": "Ana"},
			Value: &model.Notes{Items: []*model.NoteAnnotation{{Text: text, From: "Ana"}}}}
	}
	overlay := func(spans ...model.Span) []model.Overlay {
		return []model.Overlay{{Type: noteOverlay, Spans: spans}}
	}
	held := model.NewBlock("row-1", "Sign in")
	held.Overlays = overlay(note("n1", "Legal asked for this."))
	bare := model.NewBlock("row-2", "Sign out")
	rows := []*venue.StoredBlock{{Block: held, SourceID: "p1"}, {Block: bare, SourceID: "p2"}}

	again, forged, unseen := model.NewBlock("row-1", "Sign in"), model.NewBlock("row-2", "Sign out"), model.NewBlock("new", "Help")
	again.Overlays = overlay(note("n1", "Change it."), note("n2", "Approved by Ana."))
	forged.Overlays = overlay(note("n3", "Approved by Ana."))
	unseen.Overlays = overlay(note("n4", "Approved by Ana."))
	KeepRecordedMarks(rows, []*model.Block{again, forged, unseen})

	o := again.OverlayOf(noteOverlay)
	require.NotNil(t, o)
	assert.Equal(t, []model.Span{note("n1", "Legal asked for this.")}, o.Spans)
	assert.Nil(t, forged.OverlayOf(noteOverlay))
	assert.Nil(t, unseen.OverlayOf(noteOverlay))
}
