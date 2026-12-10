package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/partjoin"
)

// ContextReach is how many blocks of a stream use the words of one context
// item, as counted at CountedAt. WordsDigest names the words counted
// (ReachWordsDigest), so a row whose item now names other words is counted
// again.
type ContextReach struct {
	Item        contextop.ItemRef
	WordsDigest string
	Blocks      int
	CountedAt   time.Time
}

// ContextReachStore keeps the reach of a project's context items. Reach is
// derived from the content and the items' words, so it lives beside them and
// never in a concept, the context log or a pushed file.
type ContextReachStore interface {
	// ContextReach reads every reach recorded for the project's stream.
	ContextReach(ctx context.Context, projectID, stream string) ([]ContextReach, error)
	// PutContextReach records rows for the project's stream, replacing the
	// row each item had.
	PutContextReach(ctx context.Context, projectID, stream string, rows []ContextReach) error
}

// ContextReaches finds the reach store behind a content store, looking
// through any decorator that names what it wraps, as ContextSessions does.
func ContextReaches(cs ContentStore) (ContextReachStore, bool) {
	for cs != nil {
		if s, ok := cs.(ContextReachStore); ok {
			return s, true
		}
		inner, ok := cs.(interface{ Unwrap() ContentStore })
		if !ok {
			return nil, false
		}
		cs = inner.Unwrap()
	}
	return nil, false
}

// ReachWordsDigest names a list of words independent of order and case, the
// way TextAny matches them.
func ReachWordsDigest(words []string) string {
	norm := make([]string, 0, len(words))
	for _, w := range words {
		norm = append(norm, strings.ToLower(strings.TrimSpace(w)))
	}
	slices.Sort(norm)
	norm = slices.Compact(norm)
	h := sha256.Sum256([]byte(partjoin.NUL(norm...)))
	return hex.EncodeToString(h[:16])
}
