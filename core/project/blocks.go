package project

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/constraint"
)

// BlockPlacement is one point the block entries of a file's context file
// place blocks at: the channel and coordinates, the matcher of every entry
// that names that point, and where the first is written.
//
// A block several entries place sits at every one of their points: it is
// checked under each point's voice and terms, and held to the strictest of
// their limits.
type BlockPlacement struct {
	// Channel is the qualified `profile/channel` the entries name, empty when
	// they place the blocks at coordinates alone.
	Channel string
	// Coordinates are the coordinates the entries name, nil for none.
	Coordinates map[string]string
	Rules       []constraint.BlockRule
	Field       string
}

// Matches reports whether the block sits at the placement: one of the
// entries that name its point matches it.
func (b BlockPlacement) Matches(ref constraint.BlockRef) bool {
	return slices.ContainsFunc(b.Rules, func(r constraint.BlockRule) bool { return r.Matches(ref) })
}

// At returns pt placed at the placement's point, the point the matching
// blocks of pt's file resolve at (GovernancePoint.Channel and
// BlockCoordinates).
func (b BlockPlacement) At(pt GovernancePoint) GovernancePoint {
	pt.Channel, pt.ChannelField = b.Channel, b.Field
	pt.BlockCoordinates = encodeCoordinates(b.Coordinates)
	return pt
}

// encodeCoordinates writes coordinates as one comparable string, axes in
// name order, so a GovernancePoint stays usable as a map key.
func encodeCoordinates(c map[string]string) string {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(c)) {
		if c[k] != "" {
			parts = append(parts, k+"="+c[k])
		}
	}
	return strings.Join(parts, "\n")
}

// decodeCoordinates reads what encodeCoordinates wrote.
func decodeCoordinates(s string) map[string]string {
	if s == "" {
		return nil
	}
	out := map[string]string{}
	for part := range strings.SplitSeq(s, "\n") {
		if k, v, ok := strings.Cut(part, "="); ok {
			out[k] = v
		}
	}
	return out
}

// BlockPlacements returns the points the block entries of the context file
// of pt's file place blocks at, one per distinct point in the order the
// entries name them. A block no entry places sits at pt. A point for a file's
// comments has none, because comments are placed by `comments.channel`.
func (p *KapiProject) BlockPlacements(pt GovernancePoint) []BlockPlacement {
	if pt.Comments || pt.Channel != "" || pt.BlockCoordinates != "" {
		return nil
	}
	var out []BlockPlacement
	for _, l := range p.contextChainAt(pt) {
		if path.Base(l.name) == ContextFileName {
			continue
		}
		for k, e := range l.file.Blocks {
			if e.Channel == "" && len(e.Coordinates) == 0 {
				continue
			}
			qualified := ""
			if e.Channel != "" {
				ref, err := p.ResolveChannel(e.Channel)
				if err != nil || ref.Channel == "" {
					continue
				}
				qualified = ref.Profile + "/" + ref.Channel
			}
			key := qualified + "|" + encodeCoordinates(e.Coordinates)
			at := slices.IndexFunc(out, func(b BlockPlacement) bool {
				return b.Channel+"|"+encodeCoordinates(b.Coordinates) == key
			})
			if at < 0 {
				out = append(out, BlockPlacement{Channel: qualified, Coordinates: maps.Clone(e.Coordinates),
					Field: fmt.Sprintf("%s: blocks[%d]", l.name, k)})
				at = len(out) - 1
			}
			out[at].Rules = append(out[at].Rules, constraint.BlockRule{Keys: e.Keys, Signals: e.Signals})
		}
	}
	return out
}

// BlockEntry is one block entry of a file's context file, with where it is
// written. A check uses it to report an entry that matches no block of the
// file, which most often is a misspelt key or signal.
type BlockEntry struct {
	Rule  constraint.BlockRule
	Field string
}

// BlockEntries returns the block entries of the context file of pt's file,
// in the order the file writes them.
func (p *KapiProject) BlockEntries(pt GovernancePoint) []BlockEntry {
	if pt.Comments || pt.Channel != "" || pt.BlockCoordinates != "" {
		return nil
	}
	var out []BlockEntry
	for _, l := range p.contextChainAt(pt) {
		if path.Base(l.name) == ContextFileName {
			continue
		}
		for k, e := range l.file.Blocks {
			out = append(out, BlockEntry{Rule: e.rule(), Field: fmt.Sprintf("%s: blocks[%d]", l.name, k)})
		}
	}
	return out
}
