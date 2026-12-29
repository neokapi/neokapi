package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/neokapi/neokapi/core/partjoin"
)

// BlockIdentity provides content-addressable identification for blocks,
// enabling deduplication and change detection in the ContentStore.
type BlockIdentity struct {
	ContentHash string // SHA-256 of normalized source text
	ContextHash string // SHA-256 of contextual information (name, type, properties)
}

// ComputeRecordHash folds a block's content hash, its context hash and the
// revision of its source into the transfer hash, which decides whether a
// stored block needs to be transferred.
//
// ContentHash identifies the text. ContextHash includes the name, type and
// reader-supplied properties, so metadata changes trigger a transfer even when
// the text is unchanged. The source revision (RunsRevision of the source runs)
// covers the inline codes with their data and attributes, which the content
// hash is blind to, so a changed link target is transferred too. The layout
// hash (ComputeLayoutHash) covers where the document puts the block and how it
// shows it, which say nothing about the text and so count for no other hash.
// Persisted fields must contribute to one of these.
//
// Derived locators use AdvisoryPropertyPrefix and are excluded from ContextHash.
// Moving a line number therefore does not re-upload every subsequent block.
//
// A block that is not translatable folds one more part, so a reader that
// changes only whether a block is translatable changes its transfer hash and
// the block is transferred again. A translatable block, the default, folds
// nothing more and keeps the hash it had before the flag was folded in. So
// does a block with no layout hash.
//
// It takes the parts, so a store that holds them as columns folds them
// without rehashing. Both sides of a transfer take the revision under the
// same key (core/venue.RecordHash).
func ComputeRecordHash(contentHash, contextHash, sourceRevision, layoutHash string, translatable bool) string {
	parts := []string{contentHash, contextHash, sourceRevision}
	if layoutHash != "" {
		parts = append(parts, layoutPart+layoutHash)
	}
	if !translatable {
		parts = append(parts, nonTranslatablePart)
	}
	sum := sha256.Sum256([]byte(partjoin.NUL(parts...)))
	return hex.EncodeToString(sum[:])
}

// nonTranslatablePart is the part ComputeRecordHash folds for a block that is
// not translatable.
const nonTranslatablePart = "translatable=false"

// layoutPart starts the part ComputeRecordHash folds for a layout hash.
const layoutPart = "layout="

// ComputeLayoutHash is a short hash of where a document puts a block and how
// it shows it: its place in a table, the size of the table and of the empty
// ones beside it, the number of a list item, its appearance, and whether a reader
// of the document meets it at all. It is empty for a block of the page that is in
// no table and no numbered list and looks like the document's default, which most
// blocks are.
//
// It determines whether a stored block is transferred again and nothing else. A
// text that only changed its colour or its row is the same text: its content
// and context hashes, its key and its translations stay as they are.
func ComputeLayoutHash(b *Block) string {
	l := struct {
		Cell             *CellPosition        `json:"cell,omitempty"`
		ColSpan, RowSpan int                  `json:",omitempty"`
		Before, After    []TableSize          `json:",omitempty"`
		Marker           string               `json:"marker,omitempty"`
		Whole            AppearanceAnnotation `json:"whole,omitzero"`
		Looks            []TextLook           `json:"looks,omitempty"`
		Hidden, Outside  bool                 `json:",omitempty"`
	}{Marker: b.ListMarker(), Whole: b.Appearance(), Looks: b.TextLooks(), Hidden: b.Visibility() == VisibilityHidden, Outside: b.LayoutLayer() == LayerMetadata}
	if s, ok := b.Structure(); ok && s != nil {
		l.Cell, l.Before, l.After = s.Cell, s.TablesBefore, s.TablesAfter
		if s.Cell != nil {
			l.ColSpan, l.RowSpan = s.ColSpan, s.RowSpan
			if g, ok := b.Geometry(); ok && g != nil && g.Origin == OriginCellGrid && l.ColSpan == 0 && l.RowSpan == 0 {
				// A worksheet records a merged cell in its geometry.
				if w, h := int(min(g.BBox.W, MaxTableColumns)), int(min(g.BBox.H, MaxTableRows)); w > 1 || h > 1 {
					l.ColSpan, l.RowSpan = w, h
				}
			}
		}
	}
	if l.Cell == nil && len(l.Before) == 0 && len(l.After) == 0 && l.Marker == "" && l.Whole.IsZero() && len(l.Looks) == 0 && !l.Hidden && !l.Outside {
		return ""
	}
	data, err := json.Marshal(l)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

// ComputeContentHash computes a SHA-256 hash of the normalized source text.
//
// Normalization is leading/trailing whitespace trimming ONLY (strings.TrimSpace).
// It deliberately does NOT change case, collapse interior whitespace, or apply
// any other transform, case and interior spacing are content-significant.
//
// WARNING: this normalization is part of the on-the-wire content-hash contract
// used by the sync diff engine. Changing it (e.g. adding lowercasing or
// Unicode normalization) alters every emitted hash and would force a full
// re-sync of all existing projects. Do NOT change the normalization without a
// coordinated hash-version migration. The golden-hash test in identity_test.go
// pins the exact output for a known input to catch accidental changes.
func ComputeContentHash(sourceText string) string {
	normalized := strings.TrimSpace(sourceText)
	h := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(h[:])
}

// AdvisoryPropertyPrefix marks a property as carried but not identifying.
//
// Most properties are structural (a heading's level, a cell's column) and
// belong in the context hash: change one and the block genuinely sits somewhere
// else. But some are DERIVED LOCATORS: the line a block starts on, a byte
// offset, anything that says "where to find this" rather than "what this is".
//
// Those must not identify a block. A locator moves whenever anything above it
// moves, so folding it into the context hash makes an untouched block report as
// moved every time a blank line is added somewhere earlier in the file, noise
// that says a block changed when nothing about it did.
//
// So a property whose key starts with this prefix is carried on the block and
// skipped when hashing. Readers use it for anything they compute rather than
// read from the document.
const AdvisoryPropertyPrefix = "@"

// IsAdvisoryProperty reports whether a property is a derived locator rather than
// part of the block's identity.
func IsAdvisoryProperty(key string) bool {
	return strings.HasPrefix(key, AdvisoryPropertyPrefix)
}

// ComputeContextHash computes a SHA-256 hash of contextual information
// (block name, type, and identifying properties) to detect structural changes.
//
// Advisory properties are excluded, see AdvisoryPropertyPrefix.
func ComputeContextHash(name, typ string, properties map[string]string) string {
	h := sha256.New()
	partjoin.WriteNUL(h, name, typ)

	// Sort keys for deterministic hashing.
	keys := make([]string, 0, len(properties))
	for k := range properties {
		if IsAdvisoryProperty(k) {
			continue
		}
		keys = append(keys, k)
	}
	sortStrings(keys)
	for _, k := range keys {
		partjoin.WriteNUL(h, k, properties[k])
	}

	return hex.EncodeToString(h.Sum(nil))
}

// sortStrings sorts a slice of strings in place (insertion sort, avoids sort import).
func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j-1] > s[j]; j-- {
			s[j-1], s[j] = s[j], s[j-1]
		}
	}
}

// ComputeIdentity computes a BlockIdentity from a Block.
func ComputeIdentity(b *Block) *BlockIdentity {
	props := b.Properties
	if props == nil {
		props = map[string]string{}
	}
	return &BlockIdentity{
		ContentHash: ComputeContentHash(b.SourceText()),
		ContextHash: ComputeContextHash(b.Name, b.Type, props),
	}
}
