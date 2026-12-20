package workspace

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// A project's context is shared through a remote: a place several machines
// read and add files to. Every remote keeps the same layout, whatever it is
// built on:
//
//	log/<writer>/<first-op-id>.jsonl   operations one machine recorded, in id order
//	blobs/<sha256>                     payloads the operations name
//	checkpoints/<op-id>.kpz            the projections as of one operation
//
// A remote that governs what it holds (RemoteDescriptor.Governed) also lists
// its admitted markers, judged/<writer>/<op-id>.json (RemoteJudgedDir), which
// no other remote holds and no push writes.
//
// <writer> is an id each workspace mints once per project and remote (Workspace.WriterID), so two
// machines never write one object. Nothing is rewritten or deleted and no
// lock is taken: a remote lists names, reads an object and creates one.

// Remote directories.
const (
	RemoteLogDir         = "log/"
	RemoteBlobDir        = "blobs/"
	RemoteCheckpointsDir = "checkpoints/"
	// RemoteJudgedDir holds the admitted markers a remote that governs what
	// it holds writes (RemoteDescriptor.Governed, Judgement). A workspace
	// reads it from such a remote alone.
	RemoteJudgedDir = "judged/"
)

// RemoteDescriptor is what a remote says about itself.
type RemoteDescriptor struct {
	// Kind names the implementation: "file", "folder", "transfer" or
	// "bowrain".
	Kind string
	// Location is where the remote is, in the spelling a person would
	// recognise: a directory, a file, or a Bowrain project. Kind and
	// Location together identify the remote, which is what the workspace keys
	// what it knows about the remote by.
	Location string
	// Governed reports that the remote is a hosted venue that judges every
	// operation pushed to it and records its verdicts (OpGateVerdict) and its
	// admitted markers (RemoteJudgedDir) itself, refusing either in a push. A
	// workspace merges verdicts from such a remote alone; from any other,
	// anyone who can write to it could forge one. From such a remote, a
	// judged operation takes effect only when an admitted marker names it
	// (Sync).
	Governed bool `json:",omitempty"`
}

// ID identifies the remote for the workspace's sync state.
func (d RemoteDescriptor) ID() string { return d.Kind + ":" + d.Location }

// Object is one file of a remote.
type Object struct {
	// Name is the object's path in the layout.
	Name string
	// Data is its bytes.
	Data []byte
}

// Remote is a place a project's context is shared through.
//
// Every method is safe for concurrent use by one process. Two processes, or
// two machines, may use one remote at once: Put creates objects and never
// replaces one, so their writes never collide.
type Remote interface {
	// Describe reports the remote's kind and location.
	Describe() RemoteDescriptor

	// List returns the names of the objects under a directory of the layout
	// (RemoteLogDir, RemoteBlobDir, RemoteCheckpointsDir), sorted. A remote
	// that governs what it holds lists RemoteJudgedDir too.
	List(ctx context.Context, dir string) ([]string, error)

	// Get returns an object's bytes, and ErrNoObject for a name the remote
	// does not hold.
	Get(ctx context.Context, name string) ([]byte, error)

	// Put creates objects. An object the remote already holds with the same
	// bytes is left as it is; one it holds with different bytes is refused
	// with ErrObjectExists, and no object of the call is then promised to have
	// been written. A remote that can write several objects as one change does
	// so.
	Put(ctx context.Context, objs ...Object) error

	// Close releases what the remote holds open. It is idempotent.
	Close() error
}

// RemoteReader is a Remote that reads several objects in one round trip. A
// pull that has more than a few objects to read uses it (GetEach).
type RemoteReader interface {
	// GetMany reads the named objects, handing each to fn in name order, and
	// returns ErrNoObject naming the first name the remote does not hold,
	// after handing over the ones it does. An error from fn stops the read
	// and is returned.
	GetMany(ctx context.Context, names []string, fn func(name string, data []byte) error) error
}

// Listing is the names a remote holds under one directory, or the part of
// them created since a position.
type Listing struct {
	// Names are sorted.
	Names []string
	// Position is what to pass as since next time. It is opaque, and empty
	// from a remote that cannot list from a position.
	Position string
	// Changes reports that Names holds only what was created since the
	// position asked for, rather than every name under the directory.
	Changes bool
}

// RemoteChanges is a Remote that lists what was created under a directory
// since a position, so a pull with nothing new is not sent every name the
// remote holds. A name may be listed again after the position that covers it;
// none created later is ever left out.
type RemoteChanges interface {
	// ListSince lists dir as List does, with a position to list from next
	// time. An empty since, or a position the remote does not recognise,
	// lists every name.
	ListSince(ctx context.Context, dir, since string) (Listing, error)
}

// getManyAt is the fewest objects a pull reads through RemoteReader rather
// than one Get each.
const getManyAt = 4

// GetEach reads the named objects from remote, handing each to fn in name
// order: through RemoteReader in one round trip when remote reads several and
// there are more than a few, and one Get each otherwise. A name the remote
// does not hold is ErrNoObject.
func GetEach(ctx context.Context, remote Remote, names []string, fn func(name string, data []byte) error) error {
	sorted := slices.Sorted(slices.Values(names))
	if rr, ok := remote.(RemoteReader); ok && len(sorted) >= getManyAt {
		return rr.GetMany(ctx, sorted, fn)
	}
	for _, name := range sorted {
		data, err := remote.Get(ctx, name)
		if err != nil {
			return err
		}
		if err := fn(name, data); err != nil {
			return err
		}
	}
	return nil
}

// ErrNoObject reports a name a remote does not hold.
var ErrNoObject = errors.New("workspace: the remote holds no object by that name")

// ErrObjectExists reports a Put of a name the remote already holds with other
// bytes.
var ErrObjectExists = errors.New("workspace: the remote already holds that object with other bytes")

// ErrRemoteUnreachable wraps a failure to reach a remote at all: no network,
// a mount that is not there, credentials refused.
var ErrRemoteUnreachable = errors.New("workspace: the context backend could not be reached")

var (
	segmentName    = regexp.MustCompile(`^log/[0-9a-z]{1,64}/[0-9a-hjkmnp-tv-z]{24}\.jsonl$`)
	blobName       = regexp.MustCompile(`^blobs/[0-9a-f]{64}$`)
	checkpointName = regexp.MustCompile(`^checkpoints/[0-9a-hjkmnp-tv-z]{24}\.kpz$`)
	judgementName  = regexp.MustCompile(`^judged/[0-9a-z]{1,64}/[0-9a-hjkmnp-tv-z]{24}\.json$`)
)

// ValidObjectName reports whether name is a path the layout holds.
func ValidObjectName(name string) bool {
	return segmentName.MatchString(name) || blobName.MatchString(name) || checkpointName.MatchString(name)
}

// ErrNoJudgements is what a governing remote's List of RemoteJudgedDir answers
// when the remote serves no admitted markers: a venue older than the markers.
// A pull from it applies the verdicts it serves and no markers, as a pull did
// before the venue served them.
var ErrNoJudgements = errors.New("workspace: the remote serves no admitted markers")

// ValidJudgementName reports whether name is an admitted marker's path on a
// governing remote (RemoteJudgedDir). It is no path of the layout every remote
// keeps.
func ValidJudgementName(name string) bool {
	return judgementName.MatchString(name)
}

// checkObjectName refuses a name outside the layout, so no adapter is handed a
// path that climbs out of where it keeps the remote.
func checkObjectName(name string) error {
	if !ValidObjectName(name) {
		return fmt.Errorf("workspace: %q is not a name in the context layout", name)
	}
	return nil
}

// checkListDir refuses a directory the layout does not have.
func checkListDir(dir string) error {
	switch dir {
	case RemoteLogDir, RemoteBlobDir, RemoteCheckpointsDir:
		return nil
	}
	return fmt.Errorf("workspace: %q is not a directory of the context layout", dir)
}

// SegmentName is the object a segment of operations is kept in.
func SegmentName(writer, firstOpID string) string {
	return RemoteLogDir + writer + "/" + firstOpID + ".jsonl"
}

// SegmentWriter returns the writer a segment name belongs to.
func SegmentWriter(name string) string {
	rest, _ := strings.CutPrefix(name, RemoteLogDir)
	writer, _, _ := strings.Cut(rest, "/")
	return writer
}

// BlobObjectName is the object a blob is kept in.
func BlobObjectName(address string) string {
	return RemoteBlobDir + strings.TrimPrefix(address, BlobPrefix)
}

// CheckpointName is the object a checkpoint through an operation is kept in.
func CheckpointName(through string) string {
	return RemoteCheckpointsDir + through + ".kpz"
}

// CheckpointThrough returns the operation a checkpoint object stands at.
func CheckpointThrough(name string) string {
	return strings.TrimSuffix(path.Base(name), ".kpz")
}
