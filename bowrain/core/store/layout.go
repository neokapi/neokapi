package store

import (
	"github.com/neokapi/neokapi/core/model"
)

// PropLayoutHash is the block-property key under which the venue records the
// layout hash of a block (model.ComputeLayoutHash) as its file held it when the
// file was last read. A push compares it with its own, so a file in which only
// a colour or the size of a table changed is stored again.
//
// The venue takes the hash of what arrives and no producer sends it. It stays
// the file's when somebody changes the source on the server, where the ranges
// of a look move with the words: the file still holds what it held. The key is
// advisory, so it counts for no hash of the block.
const PropLayoutHash = model.AdvisoryPropertyPrefix + "layout"

// LayoutHash is the layout hash of b as its file last held it, and empty for a
// block stored without one.
func LayoutHash(b *model.Block) string {
	if b == nil {
		return ""
	}
	return b.Properties[PropLayoutHash]
}

// stampLayoutHash records on a block that arrives from a file the hash of its
// layout, in place of whatever the producer sent under the key.
func stampLayoutHash(b *model.Block) {
	hash := model.ComputeLayoutHash(b)
	if hash == "" {
		delete(b.Properties, PropLayoutHash)
		if len(b.Properties) == 0 {
			b.Properties = nil
		}
		return
	}
	if b.Properties == nil {
		b.Properties = map[string]string{}
	}
	b.Properties[PropLayoutHash] = hash
}

// dropLayout takes the layout of the stored block away where the arriving one
// has none: a text that lost its colour, or that is in no table any more. A
// write leaves the annotations a block does not carry, so one that is gone is
// written as an empty one.
func dropLayout(stored, arriving *model.Block) {
	if _, held := stored.Anno(model.AnnoAppearance); held {
		if _, sent := arriving.Anno(model.AnnoAppearance); !sent {
			arriving.SetAnno(model.AnnoAppearance, &model.AppearanceAnnotation{})
		}
	}
	if _, held := stored.Structure(); held {
		if _, sent := arriving.Structure(); !sent {
			arriving.SetStructure(&model.StructureAnnotation{})
		}
	}
}
