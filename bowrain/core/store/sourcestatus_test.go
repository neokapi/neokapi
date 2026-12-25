package store

import (
	"testing"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPropsForStore_RoundTrip(t *testing.T) {
	b := &model.Block{Properties: map[string]string{"k": "v"}}
	b.SetEditionStatus(model.EditionKey{}, model.Status(model.SourceStatusWritten))
	props := PropsForStore(b)
	assert.Equal(t, "v", props["k"], "existing properties are preserved")
	assert.Equal(t, "written", props[PropSourceStatus], "the status is folded in")
	// The caller's own map is never mutated.
	_, leaked := b.Properties[PropSourceStatus]
	assert.False(t, leaked, "copy-on-write: the block's map is untouched")

	// Read side: lift it back onto the block and strip the reserved key.
	scanned := model.NewBlock("b1", "Hello")
	scanned.Properties = map[string]string{"k": "v", PropSourceStatus: "established"}
	// An origin annotation this process could not decode is kept as it was
	// read, like every other annotation.
	origin := &model.RawAnnotation{Kind: model.AnnoSourceOrigin, Body: []byte(`{"kind":`)}
	scanned.SetAnno(model.AnnoSourceOrigin, origin)
	ApplySourceStatusFromProps(scanned)
	src, _ := scanned.Edition(model.EditionKey{})
	assert.Equal(t, model.Status(model.SourceStatusEstablished), src.Status)
	_, stillThere := scanned.Properties[PropSourceStatus]
	assert.False(t, stillThere, "the reserved key is stripped on read")
	assert.Equal(t, "v", scanned.Properties["k"])
	kept, ok := scanned.Anno(model.AnnoSourceOrigin)
	require.True(t, ok, "lifting the status leaves the source origin alone")
	assert.Same(t, origin, kept)
	// Lifting the status leaves the content alone: the block still reads as
	// its reader produced it.
	runs, edited := scanned.SourceAsRead()
	assert.False(t, edited, "a status is not an edit of the source")
	assert.Equal(t, "Hello", model.RunsText(runs))
	// Delivery copies a stored block and puts a translation where the source
	// was read (bowrain/server/forge.go); a writer must read that copy as
	// unedited, as it does for a block that carries no status.
	delivered := scanned.CopyEditionSet()
	delivered.SetSourceRuns([]model.Run{model.TextR("Bonjour")})
	runs, edited = delivered.SourceAsRead()
	assert.False(t, edited, "the lifted status kept no earlier source as read")
	assert.Equal(t, "Bonjour", model.RunsText(runs))
	assert.Equal(t, "Hello", scanned.SourceText(), "the delivery copy holds a source of its own")
	stored, _ := scanned.Edition(model.EditionKey{})
	assert.Equal(t, model.Status(model.SourceStatusEstablished), stored.Status,
		"the stored block keeps its source status")
}

func TestPropsForStore_NoStatus(t *testing.T) {
	b := &model.Block{Properties: map[string]string{"k": "v"}}
	// No status → properties returned unchanged (same map).
	assert.Equal(t, b.Properties, PropsForStore(b))
}

// The status key comes off alone. A block's other properties stay, the settle
// stamp among them, a block that does not name the key is left as it is, a
// block it was the only property of ends with none, and the status of the
// block's own edition is not a property and stays.
func TestDropSourceStatusProperty(t *testing.T) {
	named := &model.Block{Properties: map[string]string{
		"level": "2", PropSettledRevision: "r:1", PropSourceStatus: "established",
	}}
	only := &model.Block{Properties: map[string]string{PropSourceStatus: "established"}}
	plain := &model.Block{Properties: map[string]string{"level": "2"}}
	empty := &model.Block{Properties: map[string]string{}}
	none := &model.Block{}
	approved := &model.Block{Properties: map[string]string{PropSourceStatus: "written"}}
	approved.SetSourceText("Hello")
	approved.SetEditionStatus(approved.Authoritative(model.AuthorityPolicy{}), model.Status(model.SourceStatusEstablished))

	DropSourceStatusProperty([]*model.Block{named, only, plain, empty, none, nil, approved})

	assert.Equal(t, map[string]string{"level": "2", PropSettledRevision: "r:1"}, named.Properties)
	assert.Nil(t, only.Properties)
	assert.Equal(t, map[string]string{"level": "2"}, plain.Properties)
	assert.Equal(t, map[string]string{}, empty.Properties, "a block that did not name the key is not touched")
	assert.Nil(t, none.Properties)
	assert.Nil(t, approved.Properties)
	src, _ := approved.Edition(approved.Authoritative(model.AuthorityPolicy{}))
	assert.Equal(t, model.Status(model.SourceStatusEstablished), src.Status)
}

// Every property settling adds to a block is one the venue owns. The push
// worker keeps those off the blocks it stores, or a push would carry the stamp
// into the hash the client compares.
func TestSettleSource_AddsOnlyVenueOwnedProperties(t *testing.T) {
	b := model.NewBlock("b1", "A well-formed sentence.")
	b.Properties = map[string]string{"level": "2"}
	sb := &venue.StoredBlock{Block: b, SourceRevision: "r:1"}
	require.False(t, SourceSettled(sb), "nothing has judged this source yet")

	SettleSource(t.Context(), sb)

	assert.True(t, SourceSettled(sb))
	src, _ := b.Edition(b.Authoritative(model.AuthorityPolicy{}))
	assert.Equal(t, model.Status(model.SourceStatusWritten), src.Status)
	stored := PropsForStore(b)
	assert.Contains(t, stored, PropSourceStatus)
	assert.Contains(t, stored, PropSettledRevision)
	for key := range stored {
		assert.Equal(t, key != "level", VenueOwnedProperty(key), key)
	}

	sb.SourceRevision = "r:2"
	assert.False(t, SourceSettled(sb), "the source changed since")
}

// A source is ready when it was judged at the wording it has now and the level
// admits the verdict.
func TestSourceReady(t *testing.T) {
	stored := func(status model.SourceStatus, revision, settled string, failing bool) *venue.StoredBlock {
		b := model.NewBlock("b1", "A well-formed sentence.")
		b.SetEditionStatus(b.Authoritative(model.AuthorityPolicy{}), model.Status(status))
		b.SetSourceFailing(failing)
		StampSettledRevision(b, settled)
		return &venue.StoredBlock{Block: b, SourceRevision: revision}
	}
	bare := bareRevision(model.NewBlock("b1", "A well-formed sentence."))
	const written, established = model.SourceStatusWritten, model.SourceStatusEstablished
	for name, tt := range map[string]struct {
		sb   *venue.StoredBlock
		want bool
	}{
		"never judged":                           {stored(model.SourceStatusNew, "r:1", "", false), false},
		"judged at this wording":                 {stored(written, "r:1", "r:1", false), true},
		"judged at this wording, and failed":     {stored(written, "r:1", "r:1", true), false},
		"judged at another wording":              {stored(written, "r:2", "r:1", false), false},
		"approved at another wording":            {stored(established, "r:2", "r:1", false), false},
		"judged, and the wording not recorded":   {stored(written, "r:1", "", false), false},
		"a row without a revision":               {stored(written, "", bare, false), true},
		"a row without a revision, failed":       {stored(written, "", bare, true), false},
		"a row without a revision, not recorded": {stored(written, "", "", false), false},
		"the row got its revision since":         {stored(written, "r:1", bare, false), true},
	} {
		assert.Equal(t, tt.want, SourceReady(model.TranslateAfterWritten, tt.sb), name)
		assert.True(t, SourceReady(model.TranslateAfterNone, tt.sb), name)
	}
}

// A source approved on a row without a revision keeps its approval when the store
// gives the row one, and loses it when the wording changes.
func TestSettleSource_ARowWithoutARevisionKeepsItsApproval(t *testing.T) {
	sb := &venue.StoredBlock{Block: model.NewBlock("b1", "A well-formed sentence.")}
	auth := sb.Block.Authoritative(model.AuthorityPolicy{})
	sb.Block.SetEditionStatus(auth, model.Status(model.SourceStatusEstablished))
	SettleSource(t.Context(), sb)
	require.True(t, SourceReady(model.TranslateAfterEstablished, sb))

	sb.SourceRevision = "r:1"
	SettleSource(t.Context(), sb)
	assert.True(t, SourceReady(model.TranslateAfterEstablished, sb))
	assert.Equal(t, "r:1", SettledRevision(sb.Block))

	sb.SourceRevision = ""
	sb.Block.Properties = nil
	SettleSource(t.Context(), sb)
	sb.Block.SetSourceText("Another sentence.")
	assert.False(t, SourceReady(model.TranslateAfterEstablished, sb))
	SettleSource(t.Context(), sb)
	assert.False(t, SourceReady(model.TranslateAfterEstablished, sb), "the approval was for other words")
	assert.True(t, SourceReady(model.TranslateAfterWritten, sb))
}

func TestTranslateAfterFor(t *testing.T) {
	assert.Equal(t, model.TranslateAfterWritten, TranslateAfterFor(nil), "nil project → default")
	assert.Equal(t, model.TranslateAfterWritten, TranslateAfterFor(&Project{}), "unset → default")
	assert.Equal(t, model.TranslateAfterNone,
		TranslateAfterFor(&Project{Properties: map[string]string{TranslateAfterProperty: "none"}}))
	assert.Equal(t, model.TranslateAfterEstablished,
		TranslateAfterFor(&Project{Properties: map[string]string{TranslateAfterProperty: "established"}}))
}
