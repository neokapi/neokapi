package store

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// noteOverlay is the overlay the notes people leave on a block are kept in.
const noteOverlay = model.OverlayType("note")

// recordedOverlays are the overlays the venue records on a block's own
// edition. The other kinds are the producer's and arrive with its read.
var recordedOverlays = []model.OverlayType{noteOverlay, model.OverlayEntity, model.OverlayTermCandidate}

// KeepRecordedMarks gives each arriving block the marks the venue recorded on
// the row it replaces: the notes people left, the names people marked and the
// marks the venue's own extraction made. A producer (a push or a connector's
// fetch) reads a file, and a file holds none of them, so their absence from
// its read deletes nothing. A mark is deleted where it was made.
//
//   - A note is always kept. One on words the new text no longer has moves to
//     the block.
//   - A name or a term candidate a person marked is kept while its words are in
//     the text, on those words.
//   - One the venue extracted is kept while the text is the same and the
//     producer sent none of its kind. The venue reads a changed text again.
//
// The venue's record is the only source of what a person did. A note, and a
// name or a term candidate that says a person marked it, is dropped when it
// arrives with a push: the server knows who sent the push, and not who wrote
// that. So a push cannot sign a note with another person's name, bring back a
// note somebody deleted, or pass its own marks off as reviewed. Another
// arriving mark gives way to a person's on the same words, and takes a free id
// when a kept mark has its own.
//
// A person's approval of the text is recorded here too, as the status of the
// source, and stays while the text does (keepSourceStatus).
//
// What the file does say, where it puts a block and how it shows it, replaces
// what the row holds (dropLayout), and its hash is recorded for the next push
// to compare with (PropLayoutHash).
//
// rows are the item's stored rows as the write's own transaction reads them.
func KeepRecordedMarks(rows []*venue.StoredBlock, arriving []*model.Block) {
	byRowID := map[string]*venue.StoredBlock{}
	byKey := map[string]*venue.StoredBlock{}
	for _, row := range rows {
		if row == nil || row.Block == nil {
			continue
		}
		byRowID[row.ID] = row
		if row.SourceID != "" {
			byKey[row.SourceID] = row
		}
	}
	for _, b := range arriving {
		if b == nil {
			continue
		}
		row, found := byRowID[b.ID]
		if !found {
			row, found = byKey[convergence.BlockKey(b)]
		}
		if found && row.Block == b {
			continue
		}
		stampLayoutHash(b)
		dropPersonsMarks(b)
		if !found {
			continue
		}
		dropLayout(row.Block, b)
		keepSourceStatus(row, b)
		for _, kind := range recordedOverlays {
			keepRecorded(row.Block, b, kind)
		}
	}
}

// keepSourceStatus gives an arriving block the source status its row holds
// while the text is the same, inline codes included. A file cannot say that a
// person approved its text, and a copy of the block may be older than the
// approval, so neither takes one back. A changed text arrives without the
// status, and so does one whose row was approved in another wording and has not
// been settled since. An approval the producer brings stays on the block, for
// the gate to judge.
func keepSourceStatus(row *venue.StoredBlock, arriving *model.Block) {
	auth := arriving.Authoritative(model.AuthorityPolicy{})
	brought, _ := arriving.Edition(auth)
	if model.SourceStatus(brought.Status) == model.SourceStatusEstablished ||
		textRevision(row.Block) != textRevision(arriving) || sourceChangedSinceSettle(row.Block, row.SourceRevision) {
		return
	}
	if held, _ := row.Block.Edition(row.Block.Authoritative(model.AuthorityPolicy{})); held.Status != "" {
		arriving.SetEditionStatus(auth, held.Status)
	}
}

// keepRecorded carries the marks of one kind from the stored block to the
// arriving one.
func keepRecorded(stored, arriving *model.Block, kind model.OverlayType) {
	o := stored.OverlayOf(kind)
	if o == nil {
		return
	}
	oldRuns, newRuns := stored.SourceRuns(), arriving.SourceRuns()
	sameText := model.RunsText(oldRuns) == model.RunsText(newRuns)
	sent := arriving.OverlayOf(kind) != nil

	var kept []model.Span
	for _, span := range o.Spans {
		if !madeByPerson(kind, span) && (!sameText || sent) {
			continue
		}
		if carried, ok := carryMark(kind, span, oldRuns, newRuns); ok {
			kept = append(kept, carried)
		}
	}
	if len(kept) == 0 {
		return
	}
	spans := kept
	if o := arriving.OverlayOf(kind); o != nil {
		spans = append(spans, besideKept(kind, kept, o.Spans, newRuns)...)
	}
	arriving.RemoveOverlay(kind)
	arriving.Overlays = append(arriving.Overlays, model.Overlay{Type: kind, Spans: spans})
}

// dropPersonsMarks takes off b every mark that says a person made it, on every
// edition.
func dropPersonsMarks(b *model.Block) {
	var overlays []model.Overlay
	for _, o := range b.Overlays {
		if slices.Contains(recordedOverlays, o.Type) {
			spans := slices.DeleteFunc(slices.Clone(o.Spans), func(s model.Span) bool { return madeByPerson(o.Type, s) })
			if len(spans) == 0 {
				continue
			}
			o.Spans = spans
		}
		overlays = append(overlays, o)
	}
	b.Overlays = overlays
}

// madeByPerson reports whether a person made the mark. Every note the venue
// keeps is somebody's. A name or a term candidate says how it was found.
func madeByPerson(kind model.OverlayType, span model.Span) bool {
	if kind == noteOverlay {
		return true
	}
	switch v := span.Value.(type) {
	case *model.EntityAnnotation:
		return v.Source == model.ExtractionSourceManual
	case *model.TermCandidateAnnotation:
		return v.Source == model.ExtractionSourceManual
	}
	return false
}

// carryMark places a mark made on oldRuns on newRuns, and reports whether it
// still has a place there.
func carryMark(kind model.OverlayType, span model.Span, oldRuns, newRuns []model.Run) (model.Span, bool) {
	moved := &model.Block{Overlays: []model.Overlay{{Type: kind, Spans: []model.Span{span}}}}
	model.RemapOverlays(moved, model.EditionKey{}, oldRuns, newRuns, model.DiffEdits(oldRuns, newRuns))
	if o := moved.OverlayOf(kind); o != nil {
		carried := o.Spans[0]
		if kind == noteOverlay || markedWords(carried, newRuns) == markedWords(span, oldRuns) {
			return carried, true
		}
	}
	if kind == noteOverlay {
		span.Range = model.BlockAnchor()
		return span, true
	}
	// DiffEdits is one region from the first difference to the last, so edits
	// on both sides of the words look like an edit to them.
	if at, ok := onlyPlaceOf(markedWords(span, oldRuns), model.RunsText(newRuns)); ok {
		span.Range = model.RangeAnchor(newRuns, at, at+utf8.RuneCountInString(markedWords(span, oldRuns)))
		return span, true
	}
	return model.Span{}, false
}

// markedWords is the text a mark covers.
func markedWords(span model.Span, runs []model.Run) string {
	return model.RunsText(span.Range.ExtractRuns(runs))
}

// onlyPlaceOf is the rune offset words stand at in text as whole words, when
// they stand there exactly once.
func onlyPlaceOf(words, text string) (int, bool) {
	if words == "" {
		return 0, false
	}
	at, found := 0, false
	for from := 0; ; {
		i := strings.Index(text[from:], words)
		if i < 0 {
			return at, found
		}
		start, end := from+i, from+i+len(words)
		before, _ := utf8.DecodeLastRuneInString(text[:start])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if !inWord(before) && !inWord(after) {
			if found {
				return 0, false
			}
			at, found = utf8.RuneCountInString(text[:start]), true
		}
		from = end
	}
}

func inWord(r rune) bool {
	return r != utf8.RuneError && (unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r))
}

// besideKept is the arriving marks that stand beside the kept ones: those on
// other words, each with an id no other mark has.
func besideKept(kind model.OverlayType, kept, arriving []model.Span, runs []model.Run) []model.Span {
	type words struct{ start, end int }
	on := func(s model.Span) words {
		start, end := s.Range.TextSpan(runs)
		return words{start, end}
	}
	covered, taken := map[words]bool{}, map[string]bool{}
	for _, s := range kept {
		covered[on(s)] = true
		taken[s.ID] = true
	}
	var out []model.Span
	for _, s := range arriving {
		if covered[on(s)] {
			continue
		}
		for next := 0; taken[s.ID]; next++ {
			s.ID = fmt.Sprintf("%s:%d", kind, next)
		}
		taken[s.ID] = true
		out = append(out, s)
	}
	return out
}
