package knowledge

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// LegacyPushOrigin is the origin pushed proposals once shared across every
// person and project of a workspace. Released plugins still name it in a push,
// where the server sets the origin itself. An open change-set that carries it
// stays open until someone decides it.
const LegacyPushOrigin = "kapi-push/concepts"

// retireOriginStart begins the origin of a proposal to retire one concept.
const retireOriginStart = "context-deck/retire/"

// reservedOrigins are the producers only the server speaks for.
var reservedOrigins = []string{"kapi-push", "context-deck"}

// ErrReservedOrigin refuses a change-set whose origin names one of the
// server's own producers and that the server did not open as such.
var ErrReservedOrigin = errors.New("change-set origin is reserved for the server")

// ReservedOrigin reports whether origin names one of the server's own
// producers. Case and surrounding space do not tell two origins apart.
func ReservedOrigin(origin string) bool {
	producer, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(origin)), "/")
	return slices.Contains(reservedOrigins, strings.TrimSpace(producer))
}

// PushOrigin is the origin of what one author proposes by pushing one
// project. onBehalfOf names the member who issued the token when the author is
// a tool, since two members may name a tool alike.
func PushOrigin(projectID, author, onBehalfOf string) string {
	origin := LegacyPushOrigin + "/" + url.PathEscape(projectID) + "/" + url.PathEscape(author)
	if onBehalfOf != "" {
		origin += "/" + url.PathEscape(onBehalfOf)
	}
	return origin
}

// PushOriginOf reads the project, author and issuer PushOrigin wrote into
// origin. ok is false for any other origin.
func PushOriginOf(origin string) (projectID, author, onBehalfOf string, ok bool) {
	rest, found := strings.CutPrefix(origin, LegacyPushOrigin+"/")
	if !found {
		return "", "", "", false
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || len(parts) > 3 {
		return "", "", "", false
	}
	var err error
	for i, part := range parts {
		if parts[i], err = url.PathUnescape(part); err != nil {
			return "", "", "", false
		}
	}
	if len(parts) == 3 {
		onBehalfOf = parts[2]
	}
	return parts[0], parts[1], onBehalfOf, parts[0] != "" && parts[1] != ""
}

// ProposeFromPush marks cs as what its author proposes by pushing projectID.
// The caller has authenticated cs.CreatedBy and onBehalfOf.
func (cs *ChangeSet) ProposeFromPush(projectID, onBehalfOf string) {
	cs.Origin, cs.serverOrigin = PushOrigin(projectID, cs.CreatedBy, onBehalfOf), true
}

// ProposeRetirement marks cs as the proposal to retire one concept.
func (cs *ChangeSet) ProposeRetirement(conceptID string) {
	cs.Origin, cs.serverOrigin = retireOriginStart+conceptID, true
}

// CheckOrigin refuses a reserved origin the server did not set. Every store
// asks it before it creates a change-set, so no route can open one under a
// name a client chose.
func (cs *ChangeSet) CheckOrigin() error {
	if cs.serverOrigin || !ReservedOrigin(cs.Origin) {
		return nil
	}
	return fmt.Errorf("%w: %q", ErrReservedOrigin, cs.Origin)
}

// AuthoredBy reports whether actor wrote any part of the change-set: they
// opened it, one of its ops is theirs, or they are one of also, the authors
// the change-set's own rows do not name, such as the senders of what it
// releases.
func AuthoredBy(cs ChangeSet, ops []ChangeSetOp, actor string, also ...string) bool {
	if actor == "" {
		return false
	}
	return actor == cs.CreatedBy || slices.Contains(also, actor) ||
		slices.ContainsFunc(ops, func(op ChangeSetOp) bool { return op.CreatedBy == actor })
}

// soleAuthor reports whether the change-set and all its ops have one author.
func soleAuthor(cs *ChangeSet, ops []*ChangeSetOp) bool {
	return !slices.ContainsFunc(ops, func(op *ChangeSetOp) bool {
		return op != nil && op.CreatedBy != "" && op.CreatedBy != cs.CreatedBy
	})
}

// replaces reports whether submitting cs may replace, or be answered by, the
// open change-set prior of the same origin. A proposal to retire a concept is
// kept once per concept, whoever makes it. Any other is its author's own, and
// one that holds someone else's ops is left open. A legacy pushed proposal
// does not say which project it came from, so it replaces none.
func replaces(cs *ChangeSet, ops []*ChangeSetOp, prior *ChangeSet, priorOps []*ChangeSetOp) bool {
	if strings.HasPrefix(cs.Origin, retireOriginStart) {
		return true
	}
	return cs.Origin != LegacyPushOrigin && prior.CreatedBy == cs.CreatedBy &&
		soleAuthor(cs, ops) && soleAuthor(prior, priorOps)
}
