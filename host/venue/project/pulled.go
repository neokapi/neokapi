package project

import (
	"cmp"
	"slices"
)

// PulledFile is one target file a pull wrote (SyncCache.Pulled).
type PulledFile struct {
	// File is the target file, as the pull resolved it from the recipe.
	File string `json:"file"`
	// Item is the source file it translates.
	Item string `json:"item"`
	// Language is the language of the translations it holds.
	Language string `json:"language"`
}

// RecordPulled records the target files a pull of stream wrote into the
// languages it read. A pull that read the change feed from its start was sent
// every translation of those languages, so what it wrote replaces what was
// recorded for them. Any other pull was sent the changes since the last one,
// and what it wrote is added.
func (c *SyncCache) RecordPulled(stream string, languages []string, wrote []PulledFile, fromStart bool) {
	kept := c.Pulled[stream]
	if fromStart {
		kept = slices.DeleteFunc(slices.Clone(kept), func(f PulledFile) bool {
			return slices.Contains(languages, f.Language)
		})
	}
	all := append(slices.Clone(kept), wrote...)
	slices.SortFunc(all, func(a, b PulledFile) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Language, b.Language), cmp.Compare(a.Item, b.Item))
	})
	all = slices.CompactFunc(all, func(a, b PulledFile) bool { return a.File == b.File && a.Language == b.Language })
	if len(all) == 0 {
		delete(c.Pulled, stream)
		return
	}
	if c.Pulled == nil {
		c.Pulled = map[string][]PulledFile{}
	}
	c.Pulled[stream] = all
}
