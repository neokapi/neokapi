package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// treeForm is the version of the form of a tree. Raise it when the server makes
// another tree of the same rows, or lists something more of an item: a client
// that has a tree of the earlier form then gets the whole tree again.
const treeForm = "1"

// treeTag is what a client keeps beside a tree and sends when it asks for the
// same tree again. Both parts are digests. The server keeps nothing of them, so a
// tag is as good on another server of the deployment and after a restart. A tag
// of another form, of another request or a damaged one is equal to no present
// one, and the client gets the whole tree.
type treeTag struct {
	// state is over the state the tree was read from
	// (platstore.StreamTreeReads.StreamTreeState) and over answer. It is equal
	// as long as nothing of it was written, and comparing it reads no text.
	state string
	// answer is over the tree itself. A write that leaves the tree as it is
	// changes the state, and the tree is then read and not sent again.
	answer string
}

func (t treeTag) String() string { return treeForm + "." + t.state + "." + t.answer }

// parseTreeTag returns the tag a client sent, and an empty one for any other text.
func parseTreeTag(sent string) treeTag {
	parts := strings.Split(sent, ".")
	if len(parts) != 3 || parts[0] != treeForm {
		return treeTag{}
	}
	return treeTag{state: parts[1], answer: parts[2]}
}

// treeDigest is a digest of parts of a tag. The parts begin with the request, so
// a tag is of the project, stream, scope and languages it was made for, and of a
// caller with the same languages refused.
func treeDigest(parts ...any) string {
	data, _ := json.Marshal(parts)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
