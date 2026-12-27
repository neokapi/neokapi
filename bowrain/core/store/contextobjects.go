package store

import (
	"context"
	"errors"
	"time"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// ErrContextObjectExists reports a put of a context object the project already
// holds with other bytes.
var ErrContextObjectExists = errors.New("the project already has that context object with other bytes")

// ContextObjectExistsError names the object a put was refused on. It matches
// ErrContextObjectExists under errors.Is.
type ContextObjectExistsError struct {
	Name string
}

func (e *ContextObjectExistsError) Error() string {
	return ErrContextObjectExists.Error() + ": " + e.Name
}

// Is reports a match with ErrContextObjectExists.
func (e *ContextObjectExistsError) Is(target error) bool { return target == ErrContextObjectExists }

// ErrContextWriterHeld reports a put of a segment under a writer id another
// account holds.
var ErrContextWriterHeld = errors.New("that writer id belongs to another account")

// ContextWriterHeldError names the writer id a put was refused on. It matches
// ErrContextWriterHeld under errors.Is.
type ContextWriterHeldError struct {
	Writer string
}

func (e *ContextWriterHeldError) Error() string {
	return ErrContextWriterHeld.Error() + ": " + e.Writer
}

// Is reports a match with ErrContextWriterHeld.
func (e *ContextWriterHeldError) Is(target error) bool { return target == ErrContextWriterHeld }

// Explain is the refusal a pusher reads: which writer id another account
// holds, and how to push under one of their own. A kapi data directory mints a
// writer id for each project and server at its first push there, so a fresh
// data directory recovers; no command mints a new id in place.
func (e *ContextWriterHeldError) Explain() string {
	return "another account pushed first under writer id " + e.Writer +
		", the id the kapi data directory this push came from writes this project under, so this account cannot push under it. " +
		"To push the project's context as yourself, set KAPI_DATA_DIR to a new, empty directory, run kapi pull, and push again. " +
		"Operations recorded only in the old data directory are not copied to the new one."
}

// ContextWriterStore is the capability of a context object store that ties
// each writer id of a project's log to one account. A put that creates a
// segment holds its writer id for the pusher, on the transaction that stores
// it, and a put
// under a writer id another account holds is refused with a
// *ContextWriterHeldError. A writer id a claim token held passes to the
// member who redeemed the claim.
type ContextWriterStore interface {
	// CheckContextWriters answers as a put of the segments named would,
	// without writing anything.
	CheckContextWriters(ctx context.Context, projectID string, pushedBy Pusher, names []string) error
	// RecordClaimRedeemer records that userID redeemed the claim of the
	// unclaimed project projectID.
	RecordClaimRedeemer(ctx context.Context, projectID, userID string) error
}

// ErrNoContextObject reports a context object the project does not hold.
var ErrNoContextObject = errors.New("the project has no context object by that name")

// A ContextObject is one object of a project's context, under the name the
// context layout of core/workspace gives it: a segment of operations under
// log/, a blob under blobs/, a checkpoint under checkpoints/.
type ContextObject struct {
	Name string
	Data []byte
	// SHA256 is the hex digest of Data, which the store computes on put.
	SHA256 string
	// PushedBy is who pushed the object: the member, and the tool when the
	// member's tool token made the push.
	PushedBy Pusher
	// PushedAt is when the object was created.
	PushedAt time.Time
}

// ObjectVersion tells one copy of a context object from another of the same
// name. A name a project holds is never replaced. A transaction that is rolled
// back leaves the name free, though, and what is stored under it next can hold
// other bytes or name another pusher. The same bytes from the same pusher are
// another version too, because the log is ordered by when each was stored.
type ObjectVersion struct {
	SHA256 string
	// PushedAt is when the server stored the object, in nanoseconds.
	PushedAt int64
}

// Version is the version of the object as it was read.
func (o *ContextObject) Version() ObjectVersion {
	return ObjectVersion{SHA256: o.SHA256, PushedAt: o.PushedAt.UnixNano()}
}

// Pusher is who created a context object. A server reads every operation of
// a segment a tool pushed as the tool's, issued by UserID, whatever actor the
// operation names.
//
// Every object names who created it: a store refuses a put with the zero
// Pusher (ErrUnattributedObject). The server's own writes carry Server, which
// only server code sets and no request can: a route builds its pusher from
// the request's principal (a member, a tool token, or a claim token).
type Pusher struct {
	// UserID is the member: the person who pushed, or the member who issued
	// the tool's token.
	UserID string
	// Tool is the tool's name when a tool token made the push, and TokenID
	// the token's id. Both stay on the object after the token is revoked.
	Tool    string
	TokenID string
	// Claim is the id of the unclaimed project whose claim token made the
	// push, before anyone signed in. UserID is then empty: a claim token
	// names no member, so the review gate admits no governed operation it
	// pushed.
	Claim string
	// Server marks an object the server wrote itself: one of the closed set
	// of system writes (SystemOpKind) or a judgement. It is the only mark of
	// server authorship; the segment's name is not one.
	Server bool
}

// Member returns a pusher that is the member userID in person.
func Member(userID string) Pusher { return Pusher{UserID: userID} }

// ServerWriter is the writer id the server names its own segments under
// (log/bowrain/…). No push may write a segment under it: a client's segments
// are named after the writer id its checkout minted. A segment under it is
// written by server code, as the server's own (ServerPusher) or on behalf of
// the member whose request it records.
const ServerWriter = "bowrain"

// ServerPusher is the pusher of an object the server writes itself.
func ServerPusher() Pusher { return Pusher{Server: true} }

// SystemOpKind reports whether an operation kind is one of the closed set of
// writes the server makes on its own account, the only kinds a segment
// carrying the server's mark may hold:
//
//   - a review gate verdict (workspace.OpGateVerdict), naming the operations
//     it judged;
//   - a project's first operation (workspace.OpCreateProject), which opens
//     its log;
//   - a settling (context.establish) that follows from the log, as Settle
//     records it over the operations the log holds (contextop.FollowsFromLog);
//   - a terms write that files the context scan's candidates and nothing
//     else (IsScanFiling), which a store, admission and every reader check
//     by its content as well as its kind (SystemOp).
//
// No other store write, no rule and no setting is a system write: the server
// records those only on behalf of the principal who made them, and admission
// judges each one.
func SystemOpKind(kind string) bool {
	switch kind {
	case workspace.OpGateVerdict, workspace.OpCreateProject, contextop.OpKindPrefix + string(contextop.KindEstablish), projector.KindTerms:
		return true
	}
	return false
}

// IsZero reports a pusher that names nobody.
func (p Pusher) IsZero() bool { return p == Pusher{} }

// ErrUnattributedObject reports a put of context objects whose pusher names
// nobody: no member, tool, claim token or the server.
var ErrUnattributedObject = errors.New("a context object must name who created it")

// ErrServerObject reports a put that would forge or misplace the server's
// authorship: a judgement written by anyone but the server, a server write
// outside the server's own segments and judgements, or a segment carrying the
// server's mark that holds an operation outside the closed set of system
// writes (SystemOpKind).
var ErrServerObject = errors.New("only the server writes that context object")

// ContextObjectStore holds the objects a project's context is shared through.
// An object is created once: a put of a name the project holds with the same
// bytes leaves it as it is, and one with other bytes is refused with
// ErrContextObjectExists.
type ContextObjectStore interface {
	ContextObjectReader
	ContextObjectWriter
}

// ContextObjectReader reads a project's context objects and the key its
// context is bound to. A decorator of the content store forwards it.
type ContextObjectReader interface {
	// ListContextObjects returns the names under dir, which is one of the
	// layout's directories (workspace.RemoteLogDir, RemoteBlobDir,
	// RemoteCheckpointsDir), sorted in byte order.
	ListContextObjects(ctx context.Context, projectID, dir string) ([]string, error)
	// GetContextObject returns one object, and ErrNoContextObject for a name
	// the project does not hold.
	GetContextObject(ctx context.Context, projectID, name string) (*ContextObject, error)
	// ContextObjectVersions returns the version of every object under dir,
	// keyed by name. A reader compares it with the list it read before to
	// learn which objects are new without reading any of them.
	ContextObjectVersions(ctx context.Context, projectID, dir string) (map[string]ObjectVersion, error)
	// ContextKey returns the project key (workspace.ProjectKey) the project's
	// context is bound to, and an empty key before a push has bound one.
	ContextKey(ctx context.Context, projectID string) (string, error)
}

// ContextObjectWriter writes a project's context objects and binds its key.
// Only admission writes the log (admission.LogWriteCalls), so a decorator of
// the content store does not forward it: a writer reaches the store
// underneath through ContextObjects.
type ContextObjectWriter interface {
	// PutContextObjects creates the objects of batch in one transaction and
	// stamps each new one with pushedBy. When one name is refused, no object
	// of the batch is written and the error is a *ContextObjectExistsError
	// naming it, or a *ContextWriterHeldError when the store ties writer ids
	// to accounts (ContextWriterStore). A blob whose name is not the address
	// of its bytes is refused before anything is written.
	PutContextObjects(ctx context.Context, projectID string, pushedBy Pusher, batch []ContextObject) error
	// BindContextKey binds the project's context to key when it is bound to
	// none, and returns the key it is bound to after the call: key itself, or
	// the key an earlier push bound.
	BindContextKey(ctx context.Context, projectID, key string) (string, error)
}

// ContextObjectChangesReader is the optional capability of a context object
// store that lists the names created since a position, so a client that holds
// the earlier names is not sent them again.
//
// A position names a point in the store's own write order, and the store
// lists every object created at or after it, an object committed late by a
// slow writer included. A name may therefore be listed twice.
type ContextObjectChangesReader interface {
	// ListContextObjectsSince lists dir as ListContextObjects does, less the
	// names created before since, and returns the position to ask from next
	// time. changes is false when names holds every name under dir. That is
	// the answer to since 0 and to a position the store has not reached, as a
	// store restored from an earlier copy has not.
	ListContextObjectsSince(ctx context.Context, projectID, dir string, since int64) (names []string, position int64, changes bool, err error)
}

// ErrNoContextProject reports a context key read or bound for a project the
// store does not hold.
var ErrNoContextProject = errors.New("no project by that id")

// ContextObjects finds the context object store behind a content store,
// looking through any decorator that names what it wraps, as ShipVerdicts does.
func ContextObjects(cs ContentStore) (ContextObjectStore, bool) {
	return Capability[ContextObjectStore](cs)
}

// ContextWriters returns the store's writer binding (ContextWriterStore),
// looking through any decorator that wraps the store, as ContextObjects does.
func ContextWriters(cs ContentStore) (ContextWriterStore, bool) {
	for cs != nil {
		if s, ok := cs.(ContextWriterStore); ok {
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

// ContextTx is one transaction on a store's context objects: what it reads
// sees what it wrote, and nothing of it is visible elsewhere until the
// transaction commits.
type ContextTx interface {
	// ListContextObjects, ContextObjectVersions, GetContextObject and
	// ContextKey read as ContextObjectStore's methods of the same names do.
	ListContextObjects(ctx context.Context, projectID, dir string) ([]string, error)
	ContextObjectVersions(ctx context.Context, projectID, dir string) (map[string]ObjectVersion, error)
	GetContextObject(ctx context.Context, projectID, name string) (*ContextObject, error)
	ContextKey(ctx context.Context, projectID string) (string, error)
	// VersionsIn reads the versions of the objects of several projects under
	// several directories, by project, all at once. A project that holds none
	// has no entry.
	VersionsIn(ctx context.Context, projectIDs, dirs []string) (map[string]map[string]ObjectVersion, error)
	// BindContextKey binds as ContextObjectStore.BindContextKey does, on the
	// transaction, so a refused write binds nothing.
	BindContextKey(ctx context.Context, projectID, key string) (string, error)
	// PutContextObjects creates the objects of batch as
	// ContextObjectStore.PutContextObjects does, on the transaction. A
	// refused name fails the call, and the caller's transaction rolls back.
	PutContextObjects(ctx context.Context, projectID string, pushedBy Pusher, batch []ContextObject) error
	// LockContext holds the project's log until the transaction ends, so two
	// transactions that read the log and append to it run one after the
	// other.
	LockContext(ctx context.Context, projectID string) error
	// LockWorkspace holds every log of projectID's workspace until the
	// transaction ends, for an append whose effect can land beyond its
	// project. A caller that takes both takes this one first.
	LockWorkspace(ctx context.Context, projectID string) error
	// WorkspaceProjects returns the projects of projectID's workspace that
	// are not archived, projectID included, with the key each one's context
	// is bound to (empty for an unbound one), in id order. A project in no
	// workspace has itself alone.
	WorkspaceProjects(ctx context.Context, projectID string) ([]ContextProject, error)
}

// ContextProject is a project and the key its context is bound to.
type ContextProject struct {
	ID  string
	Key string
	// Language is the one the project's source texts are written in.
	Language model.LocaleID
}

// ContextTxStore runs work on one transaction of its context objects. The
// transaction commits when fn returns nil and rolls back otherwise.
type ContextTxStore interface {
	InContextTx(ctx context.Context, fn func(ctx context.Context, tx ContextTx) error) error
}

// ContextTxs finds the transactional context object store behind a content
// store, looking through any decorator that names what it wraps.
func ContextTxs(cs ContentStore) (ContextTxStore, bool) {
	return Capability[ContextTxStore](cs)
}
