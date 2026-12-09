package project

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/constraint"
)

// BlockSelector is a recipe selector inside a content item: it places the
// blocks of the item's files that match its key globs and its signals. It is
// the block layer of a point's resolution, below the content item.
//
// Channels place the matching blocks at points of their own, each a qualified
// `profile/channel`, in place of the item's channel. A block several channels
// place sits at every one of them: it is checked under each point's voice and
// terms, and held to the strictest of their limits. Constraints set the slot
// kind and hard limits of the matching blocks, over the item's.
type BlockSelector struct {
	// Keys are globs over a block's key, its name in the file: `*` matches
	// any run of characters, dots included, and `?` one character.
	Keys []string `yaml:"keys,omitempty" json:"keys,omitempty"`
	// Signals are globs over the properties a reader or connector records to
	// say where a string ships, keyed by property name, such as
	// `androidxml.product: tablet` or `figma.frame: "Settings/*"`. A block
	// matches when its key matches Keys, if the selector names any, and
	// every signal matches.
	Signals map[string]string `yaml:"signals,omitempty" json:"signals,omitempty"`
	// Channels are the points the matching blocks sit at.
	Channels []string `yaml:"channels,omitempty" json:"channels,omitempty"`
	// Constraints are the slot kind and hard limits of the matching blocks.
	Constraints constraint.Slot `yaml:"constraints,omitempty" json:"constraints,omitzero"`
}

// rule is the selector's keys and slot, as the constraint layer applies them.
func (s BlockSelector) rule() constraint.BlockRule {
	return constraint.BlockRule{Keys: s.Keys, Signals: s.Signals, Constraints: s.Constraints}
}

// Matches reports whether the selector matches the block.
func (s BlockSelector) Matches(b constraint.BlockRef) bool { return s.rule().Matches(b) }

// slotRules returns the item's selectors that set a slot, as constraint rules.
func slotRules(sels []BlockSelector) []constraint.BlockRule {
	var out []constraint.BlockRule
	for _, s := range sels {
		if !s.Constraints.IsZero() {
			out = append(out, s.rule())
		}
	}
	return out
}

// validateBlocks checks the selectors of one content item: each names a key
// glob or a signal, and a channel or a slot to set; each channel resolves;
// and the slot holds what a content item's constraints may hold.
func (p *KapiProject) validateBlocks(field string, sels []BlockSelector) error {
	for i, s := range sels {
		at := fmt.Sprintf("%s[%d]", field, i)
		if len(s.Keys) == 0 && len(s.Signals) == 0 {
			return fmt.Errorf("%s: name the blocks the selector places, by `keys:` such as `tabs.*` or by `signals:` such as `androidxml.product: tablet`", at)
		}
		for k, g := range s.Keys {
			if strings.TrimSpace(g) == "" {
				return fmt.Errorf("%s.keys[%d]: an empty glob matches no key", at, k)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(s.Signals)) {
			if strings.TrimSpace(name) == "" {
				return fmt.Errorf("%s.signals: a signal needs the name of the property it reads", at)
			}
			if strings.TrimSpace(s.Signals[name]) == "" {
				return fmt.Errorf("%s.signals.%s: an empty glob matches no value", at, name)
			}
		}
		if len(s.Channels) == 0 && s.Constraints.IsZero() {
			return fmt.Errorf("%s: set the channels the matching blocks sit at, or their slot kind, max_chars or max_lines", at)
		}
		for k, ch := range s.Channels {
			ref, err := p.ResolveChannel(ch)
			if err != nil {
				return fmt.Errorf("%s.channels[%d]: %w", at, k, err)
			}
			if ref.Channel == "" {
				return fmt.Errorf("%s.channels[%d]: %q names no channel (want `profile/channel`)", at, k, ch)
			}
		}
		if err := s.Constraints.Validate(at + ".constraints"); err != nil {
			return err
		}
	}
	return nil
}

// BlockPlacement is one point a content item's selectors place blocks at:
// the channel, the matcher of every selector that names it, and the recipe
// key of the first.
type BlockPlacement struct {
	Channel string
	Rules   []constraint.BlockRule
	Field   string
}

// Matches reports whether the block sits at the placement: one of the
// selectors that name its channel matches it.
func (b BlockPlacement) Matches(ref constraint.BlockRef) bool {
	return slices.ContainsFunc(b.Rules, func(r constraint.BlockRule) bool { return r.Matches(ref) })
}

// At returns pt placed at the placement's channel, the point the matching
// blocks of pt's file resolve at (GovernancePoint.Channel).
func (b BlockPlacement) At(pt GovernancePoint) GovernancePoint {
	pt.Channel, pt.ChannelField = b.Channel, b.Field
	return pt
}

// BlockPlacements returns the points the selectors of the content item at pt
// place blocks at, one per channel in the order the selectors name them. A
// block the selectors place nowhere sits at pt. A point for a file's comments
// has none, because comments are placed by `comments.channel`.
func (p *KapiProject) BlockPlacements(pt GovernancePoint) []BlockPlacement {
	if pt.Comments || pt.Channel != "" {
		return nil
	}
	item, i := p.pointAt(pt)
	if item == nil || i < 0 {
		return nil
	}
	coll := &p.Collections[i]
	j := contentIndex(coll, item)
	var out []BlockPlacement
	for k, s := range item.Blocks {
		for n, ch := range s.Channels {
			ref, err := p.ResolveChannel(ch)
			if err != nil || ref.Channel == "" {
				continue
			}
			qualified := ref.Profile + "/" + ref.Channel
			at := slices.IndexFunc(out, func(b BlockPlacement) bool { return b.Channel == qualified })
			if at < 0 {
				out = append(out, BlockPlacement{Channel: qualified,
					Field: fmt.Sprintf("collections[%d].content[%d].blocks[%d].channels[%d]", i, j, k, n)})
				at = len(out) - 1
			}
			out[at].Rules = append(out[at].Rules, constraint.BlockRule{Keys: s.Keys, Signals: s.Signals})
		}
	}
	return out
}

// BlockSignal is one signal a selector of a content item reads: the property
// name and the recipe key of the selector's signal.
type BlockSignal struct {
	Name  string
	Field string
}

// BlockSignals returns the signals the selectors of the content item at pt
// read, in the order the recipe writes them, each name once. A check uses
// them to report a signal no block of the file carries, which most often is a
// misspelt property name.
func (p *KapiProject) BlockSignals(pt GovernancePoint) []BlockSignal {
	if pt.Comments || pt.Channel != "" {
		return nil
	}
	item, i := p.pointAt(pt)
	if item == nil || i < 0 {
		return nil
	}
	j := contentIndex(&p.Collections[i], item)
	var out []BlockSignal
	for k, s := range item.Blocks {
		for _, name := range slices.Sorted(maps.Keys(s.Signals)) {
			if slices.ContainsFunc(out, func(b BlockSignal) bool { return b.Name == name }) {
				continue
			}
			out = append(out, BlockSignal{Name: name,
				Field: fmt.Sprintf("collections[%d].content[%d].blocks[%d].signals.%s", i, j, k, name)})
		}
	}
	return out
}
