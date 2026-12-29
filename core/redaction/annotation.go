package redaction

import (
	"fmt"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/termtext"
)

// SecretAnnotationKey is the Block.Annotations key under which an in-process
// pipeline carries the token→original mapping between the redact and unredact
// tools. It is deliberately not a key any format writer serializes, so the
// secrets it holds never reach an output file; unredact deletes it once the
// originals are restored.
//
// The cross-process roundtrip (extract, external translation, merge) does not
// use this annotation. There the mapping goes to a [FileVault] sidecar, so
// nothing sensitive is part of the serialized block.
const SecretAnnotationKey = "redaction.secret"

// SecretAnnotation carries redacted originals on a block while it flows
// through a single-process pipeline. Implements any.
type SecretAnnotation struct {
	// Values maps each placeholder token (the PlaceholderRun ID) to its
	// original value.
	Values map[string]RedactedValue
	// Source is the source's runs as redact read them, and Targets each
	// target edition redact rewrote, as it read it. Unredact puts back an
	// edition whose restored content equals what was read, with the status
	// and origin it had, so a redact and unredact around a tool that left it
	// alone change nothing about it.
	Source  []model.Run
	Targets map[model.LocaleID]model.Edition
	// Policy is the policy the redact step applied, which redacts the rest
	// of every provider request that carries the block ([Egress]). Nil on an
	// entry no redact step left.
	Policy *Policy
	// Place is where the block sits, which is how a message names it.
	Place Place
	// Hold says why no request carries the block, or is empty when one may
	// ([Egress.Redact]). The redact step withholds all of a held block's text.
	Hold HoldReason
}

// A HoldReason says why nothing tells which part of a block's text to withhold.
type HoldReason string

const (
	// HoldUnplaced: an entity step named a value the text does not write.
	HoldUnplaced HoldReason = "unplaced"
	// HoldUnread: an entity step did not look at the text ([EntitiesUnread]).
	HoldUnread HoldReason = "unread"
)

// EntitiesUnreadKey is the block annotation an entity step leaves on a text it
// was given and did not look at. A redact step that withholds entities reads it
// and holds the block, since a text nobody looked at is no text without names.
const EntitiesUnreadKey = "redaction.entities-unread"

// EntitiesUnread is the annotation under [EntitiesUnreadKey].
type EntitiesUnread struct{}

// TypeName identifies this annotation.
func (*EntitiesUnread) TypeName() string { return EntitiesUnreadKey }

// A Place is a block's document, as its path in the project, and its number
// among the texts the redact step read there, counted from 1. Doc is empty when
// the run says of no document which project file it is. A message about a
// withheld value names a block by its place, since a block's name can hold the
// words of its document.
type Place struct {
	Doc    string
	Number int
}

func (p Place) String() string {
	if p.Doc == "" {
		return fmt.Sprintf("block %d", p.Number)
	}
	return fmt.Sprintf("%s, block %d", termtext.Path(p.Doc), p.Number)
}

// AnnotationType identifies this annotation.
func (*SecretAnnotation) TypeName() string { return SecretAnnotationKey }

// Get returns the original value for a token.
func (a *SecretAnnotation) Get(token string) (RedactedValue, bool) {
	if a == nil {
		return RedactedValue{}, false
	}
	rv, ok := a.Values[token]
	return rv, ok
}
