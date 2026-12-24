package server

import (
	"encoding/binary"
	"encoding/json"
	"math/rand/v2"
	"strings"
)

// The messages of the presence socket, on the wire. The web app speaks the
// awareness protocol of y-protocols over y-websocket. A message is its kind and
// a length-prefixed list of entries, and an entry is an id, a clock and a state
// as JSON. Numbers are unsigned varints.
//
// The server reads one thing from a client: the block it has selected. It
// writes who the person is itself. This file is the only one that knows the
// format.

const (
	// presenceMaxBytes bounds a message from a client. The socket closes on a
	// longer one before any of it is decoded. A client repeats what it receives,
	// so the bound leaves room for a few hundred people in one document.
	presenceMaxBytes = 64 << 10
	// presenceMaxBlock bounds the id of a selected block.
	presenceMaxBlock = 256
	// presenceMaxAvatar bounds the address of a picture the server sends.
	presenceMaxAvatar = 2048
	// presenceKind is the kind of an awareness message. The server reads no
	// other kind.
	presenceKind = 1
)

// presentPerson is what the people in a room are told about one of them.
type presentPerson struct {
	UserID string `json:"userId"`
	// Name is empty for a person who has none to show. The client says so in
	// its own words.
	Name          string `json:"name"`
	AvatarURL     string `json:"avatarUrl,omitempty"`
	SelectedBlock string `json:"selectedBlock,omitempty"`
}

// presenceReport is what a client says about itself.
type presenceReport struct {
	// away says that the client is about to leave.
	away bool
	// block is the block the client has selected, "" for none.
	block string
}

// presenceReader reads the messages of one connection.
type presenceReader struct {
	// own is the id the client uses for itself: the first id of its first
	// message, which is about the client alone. Its later messages also repeat
	// what it heard about others.
	own   uint64
	bound bool
}

// read returns what a message says about its sender. ok is false for a message
// of another kind, one that says nothing about the sender, and one that is
// malformed.
func (r *presenceReader) read(msg []byte) (report presenceReport, ok bool) {
	kind, msg, ok := cutUvarint(msg)
	if !ok || kind != presenceKind {
		return presenceReport{}, false
	}
	entries, _, ok := cutBytes(msg)
	if !ok {
		return presenceReport{}, false
	}
	count, entries, ok := cutUvarint(entries)
	for ; ok && count > 0; count-- {
		var id uint64
		var state []byte
		if id, entries, ok = cutUvarint(entries); !ok {
			break
		}
		if _, entries, ok = cutUvarint(entries); !ok { // the client's clock
			break
		}
		if state, entries, ok = cutBytes(entries); !ok {
			break
		}
		if r.bound && id != r.own {
			continue
		}
		var said *struct {
			SelectedBlock string `json:"selectedBlock"`
		}
		if json.Unmarshal(state, &said) != nil {
			break
		}
		r.own, r.bound = id, true
		if said == nil {
			return presenceReport{away: true}, true
		}
		if len(said.SelectedBlock) > presenceMaxBlock || strings.ContainsRune(said.SelectedBlock, 0) {
			said.SelectedBlock = ""
		}
		return presenceReport{block: said.SelectedBlock}, true
	}
	return presenceReport{}, false
}

// newPresenceID returns the id the server gives a connection. Clients draw
// their own ids from 32 bits, so an id above them is nobody else's.
func newPresenceID() uint64 {
	return 1<<32 + rand.Uint64N(1<<52)
}

// presenceMessage tells a client about one connection: who is on it, or that it
// has gone when who is nil. A client keeps the state with the highest clock.
func presenceMessage(id, clock uint64, who *presentPerson) []byte {
	state, _ := json.Marshal(who) // strings only: cannot fail
	entry := binary.AppendUvarint([]byte{1}, id)
	entry = binary.AppendUvarint(entry, clock)
	entry = append(binary.AppendUvarint(entry, uint64(len(state))), state...)
	return append(binary.AppendUvarint([]byte{presenceKind}, uint64(len(entry))), entry...)
}

// presenceHeard is the answer to a report: a list of nobody. A client opens a
// socket again that has been silent for 30 seconds, also when it is alone in
// the document.
func presenceHeard() []byte { return []byte{presenceKind, 1, 0} }

// cutUvarint cuts a number from the front of b.
func cutUvarint(b []byte) (n uint64, rest []byte, ok bool) {
	n, size := binary.Uvarint(b)
	if size <= 0 {
		return 0, nil, false
	}
	return n, b[size:], true
}

// cutBytes cuts a length-prefixed run of bytes from the front of b.
func cutBytes(b []byte) (run, rest []byte, ok bool) {
	n, b, ok := cutUvarint(b)
	if !ok || n > uint64(len(b)) {
		return nil, nil, false
	}
	return b[:n], b[n:], true
}
