package constraint

import (
	"strconv"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/surface"
)

// The block properties a format reader records a size limit under. The XLIFF
// 1.2 reader keeps a trans-unit's `maxwidth` and `size-unit` attributes; the
// JSON reader keeps a `maxwidth_rules` value with the configured unit.
const (
	PropMaxWidth     = "maxwidth"
	PropSizeUnit     = "size-unit"
	PropJSONSizeUnit = "maxwidthSizeUnit"
)

// FromBlock returns the constraint facts a format recorded on one block: the
// display hint's maximum length and content type, and a size limit the reader
// kept as properties. A size limit is a hard limit: the slot sets it.
//
// A size limit counts only in characters. XLIFF 1.2 reads a `maxwidth` with no
// `size-unit` as pixels, and a pixel, point or byte limit cannot be measured on
// text alone, so such a limit yields no character constraint.
func FromBlock(b *model.Block) Constraint {
	if b == nil {
		return Constraint{}
	}
	return FromFacts(b.DisplayHint, b.Properties)
}

// FromFacts is FromBlock over the two parts of a block it reads, for a caller
// holding a view of the block rather than the block.
func FromFacts(hint *model.DisplayHint, props map[string]string) Constraint {
	var c Constraint
	if h := hint; h != nil {
		if h.MaxLength > 0 {
			c.MaxChars = h.MaxLength
		}
		if kind := strings.ToLower(strings.TrimSpace(h.ContentType)); surface.IsSlug(kind) {
			c.Kind = kind
		}
	}
	if w := maxWidthChars(props); w > 0 && (c.MaxChars == 0 || w < c.MaxChars) {
		c.MaxChars = w
	}
	return c
}

// maxWidthChars reads a character size limit from a block's properties, zero
// when there is none or it is in another unit.
func maxWidthChars(props map[string]string) int {
	raw := strings.TrimSpace(props[PropMaxWidth])
	if raw == "" {
		return 0
	}
	unit := strings.ToLower(strings.TrimSpace(props[PropSizeUnit]))
	if unit == "" {
		unit = strings.ToLower(strings.TrimSpace(props[PropJSONSizeUnit]))
	}
	if unit != "char" && unit != "chars" && unit != "col" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// ForBlock returns what a block is held to at a point: the point's
// constraint and the block's own facts, combined by Resolve, with the block's
// name as the key a slot kind may be read from.
func ForBlock(point Constraint, b *model.Block) Constraint {
	if b == nil {
		return point.clone()
	}
	return Resolve(point, FromBlock(b), BlockOf(b))
}

// BlockOf returns the reference a block entry matches b by.
func BlockOf(b *model.Block) BlockRef {
	if b == nil {
		return BlockRef{}
	}
	return BlockRef{Key: b.Name, Props: b.Properties}
}
