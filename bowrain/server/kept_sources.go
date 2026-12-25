package server

import (
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/rulesview"
)

const (
	// maxKeptSources is how many bytes of source text a server keeps in all.
	maxKeptSources = 32 << 20
	// maxKeptSource is how many of them one stream may take. The texts of a
	// larger one are read for each count.
	maxKeptSource = maxKeptSources / 4
	// keptSourceFor is how long the texts of a stream nobody counts over stay.
	keptSourceFor = 10 * time.Minute
)

// sourceStream is the stream a keptSource was read from.
type sourceStream struct{ project, stream string }

// keptSource is what a count reads, picked out of the texts of one stream.
// Nobody changes it, so any number of requests may read it.
type keptSource struct {
	source *rulesview.Source
	// mark is the store's mark of the texts it was picked from.
	mark platstore.SourceMark
	// wanted is what it was picked by. It answers questions that read no more.
	wanted rulesview.Wanted
	// points stands for the path and the coordinates of each item, which the
	// blocks of source carry.
	points [32]byte
}

// keptSources keeps the source texts of the streams that were counted over
// lately, so that a count reads no text while the source is as it was. It
// answers nobody: who may see a stream, what a person is asked and where a rule
// applies are read for each request, before and after it, and so is the mark
// that says whether the texts are still the stream's. Its zero value is ready
// to use.
type keptSources struct {
	kept[sourceStream, *keptSource]
}

// of is what is kept of stream, or nil.
func (k *keptSources) of(stream sourceStream) *keptSource {
	source, _ := k.kept.of(stream)
	return source
}

// keep keeps source as what there is of stream.
func (k *keptSources) keep(stream sourceStream, source *keptSource) {
	k.keepWithin(keptLimits{all: maxKeptSources, one: maxKeptSource, unused: keptSourceFor}, stream, source, source.source.Size())
}
