package venue

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// Which wordings a venue has had. A pull asks before it puts a translation over
// another one that a file holds: a wording the venue never had is somebody's own
// work, which nothing else has a copy of. A wording is asked about by the hash of
// its words, so the question brings no text to the venue.

// AskedWording is a wording a file holds, and the text it is a translation of.
type AskedWording struct {
	// Item and Unit name the text as the venue does.
	Item string `json:"item"`
	Unit string `json:"unit"`
	// Hash is WordingHash of the words.
	Hash string `json:"hash"`
}

// MaxAskedWordings is how many wordings one question holds.
const MaxAskedWordings = 5_000

// CodeWordingsPending is the code of a venue that is still reading the wordings
// of the project (503). The same question gets its answer a moment later.
const CodeWordingsPending = "wordings_pending"

// wordingSpaces are the characters WordingHash reads as a space.
const wordingSpaces = "\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"

// WordingHash names the words of a translation. Any run of spaces and line breaks
// counts as one space, and none counts at either end, because a file can break its
// lines elsewhere than the text that was written to it.
func WordingHash(text string) string {
	words := strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(wordingSpaces, r) })
	sum := sha256.Sum256([]byte(strings.Join(words, " ")))
	return hex.EncodeToString(sum[:])
}
