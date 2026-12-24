package server

import (
	"sync"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/rulesview"
)

const (
	// maxKeptSources is how many bytes of source text a server keeps in all.
	maxKeptSources = 32 << 20
	// maxKeptSource is how many of them one stream may take, so the largest
	// project leaves room for others. The texts of a larger one are read for
	// each count.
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
	mu   sync.Mutex
	sets map[sourceStream]*keptSet
	size int
}

type keptSet struct {
	*keptSource
	size int
	used time.Time
	end  *time.Timer
}

// of is what is kept of stream, or nil.
func (k *keptSources) of(stream sourceStream) *keptSource {
	k.mu.Lock()
	defer k.mu.Unlock()
	set := k.sets[stream]
	if set == nil {
		return nil
	}
	set.used = time.Now()
	set.end.Reset(keptSourceFor)
	return set.keptSource
}

// keep keeps source as what there is of stream, in the place of what is kept
// longest without use when there is no room.
func (k *keptSources) keep(stream sourceStream, source *keptSource) {
	size := source.source.Size()
	k.mu.Lock()
	defer k.mu.Unlock()
	k.drop(stream)
	if size > maxKeptSource {
		return
	}
	for k.size+size > maxKeptSources {
		var oldest sourceStream
		var used time.Time
		for s, set := range k.sets {
			if used.IsZero() || set.used.Before(used) {
				oldest, used = s, set.used
			}
		}
		k.drop(oldest)
	}
	if k.sets == nil {
		k.sets = map[sourceStream]*keptSet{}
	}
	set := &keptSet{keptSource: source, size: size, used: time.Now()}
	set.end = time.AfterFunc(keptSourceFor, func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		// It may have been used, or replaced, while this waited for the lock.
		if k.sets[stream] == set && time.Since(set.used) >= keptSourceFor {
			k.drop(stream)
		}
	})
	k.sets[stream], k.size = set, k.size+size
}

// drop forgets what is kept of stream. The caller holds the lock.
func (k *keptSources) drop(stream sourceStream) {
	if set := k.sets[stream]; set != nil {
		set.end.Stop()
		delete(k.sets, stream)
		k.size -= set.size
	}
}
