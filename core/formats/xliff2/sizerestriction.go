package xliff2

import (
	"strconv"
	"strings"

	"github.com/beevik/etree"

	"github.com/neokapi/neokapi/core/model"
)

// A <unit> may carry the XLIFF 2 Size and Length Restriction module: an
// slr:sizeRestriction attribute holding the most the unit's content may
// measure, in the unit the general profile names. The profile is declared by
// an <slr:profiles generalProfile="…"> element in the unit or an enclosing
// <group> or <file>, the nearest one applying.
//
// Only the xliff:codepoints profile counts characters, the unit of a block's
// DisplayHint.MaxLength, so the reader records a limit under that profile
// alone. A limit in glyphs, pixels or a tool's own profile stays in the
// document, which a round trip keeps.

// SizeRestrictionNamespace is the namespace of the XLIFF 2 Size and Length
// Restriction module.
const SizeRestrictionNamespace = "urn:oasis:names:tc:xliff:sizerestriction:2.0"

// ProfileCodepoints is the general profile that measures content in Unicode
// code points.
const ProfileCodepoints = "xliff:codepoints"

// isSizeRestrictionSpace reports whether space names the module: its
// namespace, or the slr prefix a document uses without declaring it.
func isSizeRestrictionSpace(space string) bool {
	return space == SizeRestrictionNamespace || space == "slr"
}

// sizeRestrictionMax reads the maximum of an slr:sizeRestriction value: a
// single number, or a minimum and a maximum separated by a comma. Zero when the
// value holds no positive maximum.
func sizeRestrictionMax(v string) int {
	v = strings.TrimSpace(v)
	if i := strings.LastIndexByte(v, ','); i >= 0 {
		v = strings.TrimSpace(v[i+1:])
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// applySizeRestriction records the limit a unit's slr:sizeRestriction states,
// when profile counts characters, as the block's DisplayHint.MaxLength.
func applySizeRestriction(block *model.Block, profile, restriction string) {
	if strings.TrimSpace(profile) != ProfileCodepoints {
		return
	}
	n := sizeRestrictionMax(restriction)
	if n == 0 {
		return
	}
	if block.DisplayHint == nil {
		block.DisplayHint = &model.DisplayHint{}
	}
	block.DisplayHint.MaxLength = n
}

// etreeSizeRestriction is the slr:sizeRestriction attribute of el.
func etreeSizeRestriction(el *etree.Element) string {
	for _, a := range el.Attr {
		if a.Key == "sizeRestriction" && (isSizeRestrictionSpace(a.Space) || isSizeRestrictionSpace(a.NamespaceURI())) {
			return a.Value
		}
	}
	return ""
}

// ownGeneralProfile is the general profile in force inside el: the
// generalProfile of an <slr:profiles> among el's own children, else
// inherited, the profile in force around el. The reader works it out once per
// <file> and <group> on its way down and hands it to the children, so no unit
// looks at its ancestors: a container of n units costs n child scans, never
// n times the container.
func ownGeneralProfile(el *etree.Element, inherited string) string {
	for _, c := range el.ChildElements() {
		if c.Tag != "profiles" || !(isSizeRestrictionSpace(c.Space) || isSizeRestrictionSpace(c.NamespaceURI())) {
			continue
		}
		if p := c.SelectAttrValue("generalProfile", ""); p != "" {
			return p
		}
	}
	return inherited
}

// readUnitSizeRestriction records the size restriction of unit on block,
// under the profile the unit declares or else inherited, the one in force
// around it.
func readUnitSizeRestriction(unit *etree.Element, inherited string, block *model.Block) {
	if r := etreeSizeRestriction(unit); r != "" {
		applySizeRestriction(block, ownGeneralProfile(unit, inherited), r)
	}
}
