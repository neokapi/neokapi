// Package voicewrite writes a workspace voice profile and records the write
// on the context ledger, as one change. Beside the record it writes the
// voice.write operation a checkout applies to its own voice store, so a
// profile written on the server reaches every checkout of the project. Every surface that writes a voice
// profile on the server (a push, the web editor, a context-scan approval)
// goes through Apply. The ledger is the only record of who wrote a profile:
// the voice store holds the profile as it stands and the versions it
// superseded, never their authors.
package voicewrite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/storage"
	platvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/contextop"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// Writer is the writer id the server's ledger segments are named under
// (workspace.SegmentName), beside the writer ids of the machines that push.
const Writer = platstore.ServerWriter

// Project is one project whose ledger records a write: its id and the
// project key its context is bound to.
type Project struct {
	ID  string
	Key workspace.ProjectKey
}

// Ledger is where a write's operation is recorded.
type Ledger interface {
	// Projects are the projects whose ledgers record the write. A project
	// whose context no push has bound to a key holds no ledger, and is not
	// listed.
	Projects(ctx context.Context) ([]Project, error)
	// Find returns the operation id names in a project's ledger, as it
	// holds it or as the change Apply runs in will add it, and the member
	// who pushed its segment. ok is false when neither holds it.
	Find(ctx context.Context, p Project, opID string) (op HeldOp, ok bool, err error)
	// Principal is who makes the write: the principal admission judges it
	// by.
	Principal(ctx context.Context) (principal.Principal, error)
	// Admit stores the segments that record one write, one per project, as
	// one answer through admission (admission.AdmitOver): every governed
	// operation of them takes effect, or every one stands as a suggestion.
	// build makes them of what the logs of the workspace hold.
	Admit(ctx context.Context, p principal.Principal, projectID string, build func(*admission.Shared) ([]admission.Part, error)) error
}

// ContextObjectReader reads a project's ledger objects.
type ContextObjectReader interface {
	ListContextObjects(ctx context.Context, projectID, dir string) ([]string, error)
	ContextObjectVersions(ctx context.Context, projectID, dir string) (map[string]platstore.ObjectVersion, error)
	GetContextObject(ctx context.Context, projectID, name string) (*platstore.ContextObject, error)
}

// HeldOp is an operation a ledger holds and the member who pushed it.
type HeldOp struct {
	Op       workspace.Op
	PushedBy platstore.Pusher
}

// Write is one write of a voice profile.
type Write struct {
	// Before is the profile as it stood, nil when the write creates it.
	Before *coreprofile.VoiceProfile
	// After is the profile to store, nil when the write removes it. A create
	// names the id the profile is stored under.
	After *coreprofile.VoiceProfile
	// Base is the revision of Before the write was based on. An update names
	// it, and the store refuses the update when the profile has changed since
	// (storage.ErrStale); an update without one is ErrNoBase.
	Base string
	// Actor is who wrote it. A person is recorded with no name: a reader
	// names the operation after the member who pushed its segment (PushedBy),
	// as it does an operation the command line records.
	Actor optypes.Actor
	// PushedBy is who the ledger segment is stamped as pushed by: the member,
	// and the tool when a tool token made the write. A reader names an
	// operation in a tool's segment after the tool.
	PushedBy platstore.Pusher
	// Note is what the operation says about where the write came from.
	Note string
	// Recorded is the id of an operation the writer's own client recorded for
	// this write and carries beside it (a push). It stands as the record only
	// when it describes this write (recordedThis); otherwise the write is
	// recorded as PushedBy's.
	Recorded string
}

// ErrNoBase is an update that names no revision it was based on.
var ErrNoBase = errors.New("voicewrite: an update names the revision it was based on")

// BaseDeleter is a voice store that checks a delete against the revision it
// was based on.
type BaseDeleter interface {
	DeleteProfileAt(ctx context.Context, profileID, base string) error
}

// BaseUpdater is a voice store that checks an update against the revision it
// was based on.
type BaseUpdater interface {
	UpdateProfileAt(ctx context.Context, profile *coreprofile.VoiceProfile, base string) error
}

// Projection is a ledger whose workspace keeps its voice rows as a read model
// of the logs (bowrain/voicelog). A ledger that implements it and reports a
// ReadModel has Apply write no row: Apply checks the write against the rows
// under the workspace's lock, records it, and Materialize brings the rows to
// what the logs fold to.
type Projection interface {
	// ReadModel reports whether the ledger keeps the workspace's voice rows
	// as what its projects' logs fold to: whether it holds the read model on
	// the write's transaction.
	ReadModel() bool
	// Lock serializes the recorded writes of the workspace's voice profiles.
	Lock(ctx context.Context) error
	// Materialize brings the rows to what the logs fold to.
	Materialize(ctx context.Context) error
}

// Revisioned is a voice store that reports the revision of the profiles it
// holds.
type Revisioned interface {
	Revisions(ctx context.Context, ids []string) (map[string]string, error)
}

// ErrStale is a write based on a revision the profile no longer has.
var ErrStale = storage.ErrStale

// Result is what Apply did.
type Result struct {
	// Profile is the profile as the store holds it after the write, nil after
	// a removal.
	Profile *coreprofile.VoiceProfile
	// Suggested reports a write the review gate refused: it is recorded as a
	// suggestion and left the rows as they were.
	Suggested bool
	// Op is the id of the operation that records the write: the one Apply
	// appended, or Recorded when a project held it. Empty when no project
	// holds a ledger.
	Op string
}

// Apply writes the profile through voice and records the write on ledger.
// The caller binds voice and ledger to one transaction where the stores share
// a database, so the profile and its record land together or not at all. A
// nil ledger records nothing.
func Apply(ctx context.Context, voice coreprofile.Store, ledger Ledger, w Write) (Result, error) {
	var res Result
	var p principal.Principal
	if ledger != nil {
		var err error
		if p, err = ledger.Principal(ctx); err != nil {
			return res, err
		}
	}
	if proj, ok := ledger.(Projection); ok && proj.ReadModel() {
		return applyRecorded(ctx, voice, ledger, proj, p, w)
	}
	// The rows are written here, before anything is recorded, so the write
	// takes effect as it stands: only a person who may manage voice profiles
	// in the workspace makes it, and nothing can wait as a suggestion.
	if ledger != nil && !directAllowed(p) {
		return res, &contextop.AdmitError{Reason: contextop.RefusedPermission, Kind: projector.KindVoice, Need: contextop.NeedVoice, Err: ErrNoLogForSuggestion}
	}
	switch {
	case w.Before == nil && w.After == nil:
		return res, errors.New("voicewrite: no profile to write")
	case w.Before == nil:
		if err := voice.CreateProfile(ctx, w.After); err != nil {
			return res, fmt.Errorf("create voice profile %q: %w", w.After.Name, err)
		}
	case w.After == nil:
		if w.Base == "" {
			return res, ErrNoBase
		}
		at, ok := voice.(BaseDeleter)
		if !ok {
			return res, fmt.Errorf("delete voice profile %q: the store cannot check the revision a delete was based on", w.Before.Name)
		}
		if err := at.DeleteProfileAt(ctx, w.Before.ID, w.Base); err != nil {
			return res, fmt.Errorf("delete voice profile %q: %w", w.Before.Name, err)
		}
	default:
		if w.Base == "" {
			return res, ErrNoBase
		}
		at, ok := voice.(BaseUpdater)
		if !ok {
			return res, fmt.Errorf("update voice profile %q: the store cannot check the revision an update was based on", w.After.Name)
		}
		if err := at.UpdateProfileAt(ctx, w.After, w.Base); err != nil {
			return res, fmt.Errorf("update voice profile %q: %w", w.After.Name, err)
		}
	}
	var stored *coreprofile.VoiceProfile
	if w.After != nil {
		var err error
		if stored, err = voice.GetProfile(ctx, w.After.ID); err != nil {
			return res, fmt.Errorf("read voice profile %q back: %w", w.After.Name, err)
		}
	}
	res.Profile = stored
	if ledger == nil {
		return res, nil
	}
	op, err := record(ctx, ledger, p, w, stored)
	res.Op = op
	return res, err
}

// applyRecorded is Apply for a workspace whose rows are what the logs fold
// to: it checks the write against the rows under the workspace's lock, records
// it, and brings the rows to the logs.
func applyRecorded(ctx context.Context, voice coreprofile.Store, ledger Ledger, proj Projection, p principal.Principal, w Write) (Result, error) {
	var res Result
	if err := proj.Lock(ctx); err != nil {
		return res, err
	}
	// The rows are what the projects' logs fold to, so a workspace with no
	// project has no log for the write to be recorded in.
	projects, err := ledger.Projects(ctx)
	if err != nil {
		return res, err
	}
	if len(projects) == 0 {
		return res, ErrNoProject
	}
	stored, err := checkWrite(ctx, voice, w)
	if err != nil {
		return res, err
	}
	op, err := record(ctx, ledger, p, w, stored)
	if err != nil {
		return res, err
	}
	res.Op = op
	if err := proj.Materialize(ctx); err != nil {
		return res, err
	}
	if stored == nil {
		if _, err := voice.GetProfile(ctx, w.Before.ID); err == nil {
			res.Suggested = true
		}
		return res, nil
	}
	held, err := voice.GetProfile(ctx, stored.ID)
	if err != nil || !sameContent(held, stored) {
		res.Suggested = true
		if w.Before != nil {
			if before, err := voice.GetProfile(ctx, w.Before.ID); err == nil {
				res.Profile = before
			}
		}
		return res, nil
	}
	if r, ok := voice.(Renamer); ok && w.Before != nil && w.Before.ID != held.ID {
		if err := r.RecordRename(ctx, w.Before.ID, held.ID); err != nil {
			return res, err
		}
	}
	res.Profile = held
	return res, nil
}

// Renamer is a voice store that keeps where a renamed profile went, so a
// writer still holding the old id is told the profile changed rather than
// that it is gone.
type Renamer interface {
	RecordRename(ctx context.Context, from, to string) error
}

// checkWrite checks a write against the rows, the way the store's own writes
// check it, and returns the profile the write leaves: stored under the id its
// name spells, with the constraints it holds when an update omits them.
func checkWrite(ctx context.Context, voice coreprofile.Store, w Write) (*coreprofile.VoiceProfile, error) {
	revs, ok := voice.(Revisioned)
	if !ok {
		return nil, errors.New("voicewrite: the store cannot report the revisions a recorded write is checked against")
	}
	holds := func(id string) (string, bool, error) {
		got, err := revs.Revisions(ctx, []string{id})
		if err != nil {
			return "", false, err
		}
		rev, ok := got[id]
		return rev, ok, nil
	}
	switch {
	case w.Before == nil && w.After == nil:
		return nil, errors.New("voicewrite: no profile to write")
	case w.Before != nil:
		if w.Base == "" {
			return nil, ErrNoBase
		}
		rev, ok, err := holds(w.Before.ID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, platvoice.ErrProfileNotFound
		}
		if rev != w.Base {
			return nil, ErrStale
		}
	}
	if w.After == nil {
		return nil, nil
	}
	slug := ProfileSlug(w.After.Name)
	if slug == "" {
		return nil, platvoice.ErrNoSlug
	}
	if w.Before == nil || slug != w.Before.ID {
		if _, ok, err := holds(slug); err != nil {
			return nil, err
		} else if ok {
			return nil, platvoice.ErrProfileExists
		}
	}
	stored := *w.After
	stored.ID = slug
	if w.Before != nil {
		current, err := voice.GetProfile(ctx, w.Before.ID)
		if err != nil {
			return nil, err
		}
		if stored.Constraints == nil {
			stored.Constraints = current.Constraints
		}
	}
	w.After.ID = slug
	return &stored, nil
}

// sameContent reports whether two profiles say the same thing about how to
// write.
func sameContent(a, b *coreprofile.VoiceProfile) bool {
	fa, errA := contextop.VoiceFingerprint(coreprofile.Authored(a))
	fb, errB := contextop.VoiceFingerprint(coreprofile.Authored(b))
	return errA == nil && errB == nil && fa == fb
}

// record writes the operation that records a write which left stored in the
// logs of the ledger's projects, unless each holds the operation the writer's
// client recorded for it. It returns the operation's id.
func record(ctx context.Context, ledger Ledger, p principal.Principal, w Write, stored *coreprofile.VoiceProfile) (string, error) {
	var opID string
	projects, err := ledger.Projects(ctx)
	if err != nil {
		return "", fmt.Errorf("list the ledgers to record the voice profile write in: %w", err)
	}
	var into []Project
	for _, p := range projects {
		if w.Recorded != "" {
			held, ok, err := ledger.Find(ctx, p, w.Recorded)
			if err != nil {
				return "", err
			}
			if ok && recordedThis(held, w.PushedBy, stored) {
				opID = w.Recorded
				continue
			}
		}
		into = append(into, p)
	}
	if len(into) == 0 {
		return opID, nil
	}

	edit, err := EditRecord(w.Actor, w.Before, stored, w.Note)
	if err != nil {
		return "", err
	}
	put, remove := StoreWrite(w.Before, stored)
	log := &segmentLog{ledger: ledger, projects: into, principal: p, put: put, remove: remove}
	// Admission judges the write when the ledger stores it (Ledger.Admit);
	// the ledger here decides nothing of its own.
	appended, err := contextop.NewLedger(log, contextop.AdmissionDecides).Append(ctx, edit)
	if err != nil {
		return "", fmt.Errorf("record the voice profile write: %w", err)
	}
	return appended.ID, nil
}

// EditRecord is the record of a write that turned the voice profile before
// into stored: before is nil for one the write created, stored for one it
// removed.
func EditRecord(actor optypes.Actor, before, stored *coreprofile.VoiceProfile, note string) (contextop.Record, error) {
	edit, err := contextop.NewVoiceEdit(before, stored)
	if err != nil {
		return contextop.Record{}, err
	}
	what := "edited"
	switch {
	case before == nil:
		what = "created"
	case stored == nil:
		what = "removed"
	}
	text := "voice profile " + edit.Profile + " " + what
	if phrase := edit.Phrase(); phrase != "" {
		text += ": " + phrase
	}
	if actor.Kind == "" || actor.Kind == optypes.ActorPerson {
		actor = optypes.Actor{Kind: optypes.ActorPerson, Session: actor.Session}
	}
	return contextop.Record{
		Actor:   actor,
		Kind:    contextop.KindEdit,
		Subject: optypes.Subject{Kind: optypes.SubjectNote, Text: text},
		Note:    note,
		Voice:   edit,
	}, nil
}

// StoreWrite is what a checkout's voice store is to put and remove for a
// write that turned before into stored: the profile as written, stored under
// the id a checkout spells from its name, and the profile under its former
// name when the write removed or renamed it.
func StoreWrite(before, stored *coreprofile.VoiceProfile) (put []*coreprofile.VoiceProfile, remove []string) {
	if stored != nil {
		prof := coreprofile.Authored(stored)
		prof.ID = ProfileSlug(stored.Name)
		prof.Version = 0
		put = append(put, prof)
	}
	if before != nil {
		if id := ProfileSlug(before.Name); stored == nil || id != ProfileSlug(stored.Name) {
			remove = append(remove, id)
		}
	}
	return put, remove
}

// recordedThis reports whether a held operation is the record of the write
// that left stored: a voice edit of the same profile whose fingerprint is the
// stored profile's, pushed by the member, and the tool, making this write. Naming any other
// operation would credit the write to that operation's actor, so a client
// cannot borrow another member's or an agent's record.
func recordedThis(held HeldOp, pushedBy platstore.Pusher, stored *coreprofile.VoiceProfile) bool {
	if stored == nil || pushedBy.UserID == "" || held.PushedBy != pushedBy ||
		!strings.HasPrefix(held.Op.Kind, contextop.OpKindPrefix+string(contextop.KindEdit)) {
		return false
	}
	var body struct {
		Voice *contextop.VoiceEdit `json:"voice"`
	}
	if json.Unmarshal(held.Op.Payload, &body) != nil || body.Voice == nil {
		return false
	}
	edit := body.Voice
	if !SameProfile(edit.Profile, stored.ID, stored.Name) || edit.Wrote == "" {
		return false
	}
	// A checkout stores the profile under its own id, which the fingerprint
	// covers; the server's copy is compared under that id.
	local := *stored
	local.ID = edit.Profile
	wrote, err := contextop.VoiceFingerprint(&local)
	return err == nil && wrote == edit.Wrote
}

// SameProfile reports whether a profile an operation names is the stored
// profile with id and name: the same id, or the name a checkout spells its
// profile id from.
func SameProfile(named, id, name string) bool {
	return named != "" && (named == id || ProfileSlug(named) == ProfileSlug(name))
}

// ProfileSlug spells a profile name the way a checkout's profile id does
// (coreprofile.Slug).
func ProfileSlug(name string) string { return coreprofile.Slug(name) }

// ErrNoProject is a voice write in a workspace that holds no project with a
// log to record it: the rows are what the logs fold to, so the write would
// take no effect.
var ErrNoProject = errors.New("the workspace holds no project with a log to record the voice write in; create a project in the workspace first")

// ErrNoLogForSuggestion is a voice write that would stand as a suggestion in
// a workspace whose voice rows are not kept from its projects' logs.
var ErrNoLogForSuggestion = errors.New("the workspace's voice profiles are not yet kept from its projects' logs, so the write cannot wait as a suggestion; it needs a person who may manage voice profiles")

// directAllowed reports whether a principal may write a voice profile's row
// directly: a person who may manage voice profiles in the workspace.
func directAllowed(p principal.Principal) bool {
	return p.Kind == principal.Person && p.UserID != "" && p.At("").Has(platauth.PermManageVoice)
}

// segmentLog is the log Apply appends through: each operation is written as
// a segment of its own to every project it records the write in, under one
// id. The same segment then holds the voice.write operation that puts the
// profiles of put into a checkout's voice store and removes those of remove,
// with the fields each put changes in that project's log
// (projector.VoiceWriteOver). It reads nothing back, as an edit names no
// operation to resolve.
type segmentLog struct {
	ledger    Ledger
	projects  []Project
	principal principal.Principal
	put       []*coreprofile.VoiceProfile
	remove    []string
}

var _ contextop.Log = (*segmentLog)(nil)

// Select implements contextop.Log.
func (l *segmentLog) Select(context.Context, workspace.OpQuery) ([]workspace.Op, error) {
	return nil, nil
}

// Record implements contextop.Log.
func (l *segmentLog) Record(ctx context.Context, ops ...workspace.Op) ([]workspace.Op, error) {
	out := make([]workspace.Op, len(ops))
	for i, op := range ops {
		op.At = op.At.UTC()
		err := l.ledger.Admit(ctx, l.principal, l.projects[0].ID, func(logs *admission.Shared) ([]admission.Part, error) {
			if op.ID == "" {
				op.ID = logs.NextID(op.At)
			}
			storeID := workspace.NewOpID(op.At, op.ID)
			parts := make([]admission.Part, 0, len(l.projects))
			for _, p := range l.projects {
				part, err := l.partIn(p, op, storeID, logs.Voices(p.ID))
				if err != nil {
					return nil, err
				}
				parts = append(parts, part)
			}
			return parts, nil
		})
		if err != nil {
			return nil, fmt.Errorf("record the voice profile write: %w", err)
		}
		op.Project = l.projects[len(l.projects)-1].Key
		out[i] = op
	}
	return out, nil
}

// partIn is the segment that records op in one project's log, which holds the
// profiles held, and the store's write under storeID.
func (l *segmentLog) partIn(p Project, op workspace.Op, storeID string, held map[string]*coreprofile.VoiceProfile) (admission.Part, error) {
	op.Project = p.Key
	segment := []workspace.Op{op}
	write, writes, err := projector.VoiceWriteOver(p.Key, op.At, projector.Origin{By: Writer, Cause: op.ID}, held, l.put, l.remove)
	if err != nil {
		return admission.Part{}, err
	}
	if writes {
		write.ID = storeID
		segment = append(segment, write)
	}
	data, err := workspace.EncodeSegment(segment)
	if err != nil {
		return admission.Part{}, err
	}
	obj := platstore.ContextObject{Name: workspace.SegmentName(Writer, op.ID), Data: data}
	return admission.Part{
		Project: admission.Project{ID: p.ID, Key: p.Key},
		Batch:   admission.Batch{Ops: segment, Objects: []platstore.ContextObject{obj}, Answer: true},
	}, nil
}

// FindIn returns the operation id names among the ledger segments of
// objects, read as operations of key, with the member who pushed its segment.
func FindIn(objects []platstore.ContextObject, key workspace.ProjectKey, opID string) (HeldOp, bool) {
	for _, obj := range objects {
		if !strings.HasPrefix(obj.Name, workspace.RemoteLogDir) {
			continue
		}
		ops, err := workspace.DecodeSegment(obj.Data, key)
		if err != nil {
			continue
		}
		for _, op := range ops {
			if op.ID == opID {
				return HeldOp{Op: op, PushedBy: obj.PushedBy}, true
			}
		}
	}
	return HeldOp{}, false
}

// FindStored returns the operation id names in the project's stored ledger,
// with the member who pushed its segment.
func FindStored(ctx context.Context, objects ContextObjectReader, p Project, opID string) (HeldOp, bool, error) {
	names, err := objects.ListContextObjects(ctx, p.ID, workspace.RemoteLogDir)
	if err != nil {
		return HeldOp{}, false, err
	}
	for _, name := range names {
		obj, err := objects.GetContextObject(ctx, p.ID, name)
		if err != nil {
			return HeldOp{}, false, err
		}
		if held, ok := FindIn([]platstore.ContextObject{*obj}, p.Key, opID); ok {
			return held, true, nil
		}
	}
	return HeldOp{}, false, nil
}
