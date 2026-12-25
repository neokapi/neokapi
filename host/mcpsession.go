package host

import (
	"crypto/rand"
	"encoding/hex"
	"strconv"
	"sync"
	"time"
)

// The session `kapi mcp` records under. Every build has it: who a command
// records as (commandActor) asks for it, and the browser's kapi has commands
// without a server.

// mcpRunSession is the identity every operation this process records carries. It
// is minted once: a client reconnecting mid-task is the same run to a person
// reading the log, and a second id would split one session's work in two.
var mcpRunSession = sync.OnceValue(func() mcpSessionIdentity {
	return mcpSessionIdentity{ID: newSessionID(), Started: time.Now().UTC()}
})

// mcpSessionIdentity is the session id and when this process opened it.
type mcpSessionIdentity struct {
	ID      string
	Started time.Time
}

// MCPSessionID is the session `kapi mcp` records under, as `kapi context log
// --session` and `kapi context review --session` take it.
func MCPSessionID() string { return mcpRunSession().ID }

// newSessionID mints a session id. It is short enough to type at a command
// line, because reviewing a session, or resetting to before it, is something a
// person does by hand.
func newSessionID() string {
	var raw [6]byte
	if _, err := rand.Read(raw[:]); err != nil {
		// A clock reading distinguishes this process from the others on the
		// machine, which is the whole job of a session id.
		return "s" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return "s" + hex.EncodeToString(raw[:])
}
