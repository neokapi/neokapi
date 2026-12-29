package change

import (
	"context"
	"errors"
	"io"

	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/model"
)

// A home holds the text of documents and decides when two writers of one
// document conflict. The service reads and writes every document through it:
//
//   - the file home (package filehome) keeps a file and commits by renaming a
//     staged file under a lock;
//   - a workspace home keeps content that has no file in the workspace log;
//   - a server keeps a stream's documents in rows and commits in a
//     transaction.
//
// A session opens one document for one change set. It commits a staged change
// only onto the head it read, or after applying it again to the head it finds.

// Home holds documents.
type Home interface {
	// Name is the home as a result reports it: file, workspace or stream:<id>.
	Name() string
	// Open starts work on the document doc names: a project-relative path,
	// container!entry for an archive member, a stream item path or a workspace
	// document key. A document that does not exist is an *Error with
	// CodeNotFound.
	Open(ctx context.Context, doc string) (Session, error)
}

// Homes picks the home of each document a change set names.
type Homes interface {
	For(doc string) (Home, error)
}

// OneHome is Homes that keeps every document in h.
func OneHome(h Home) Homes { return oneHome{h} }

type oneHome struct{ h Home }

func (o oneHome) For(string) (Home, error) { return o.h, nil }

// DocInfo describes a document open in its home.
type DocInfo struct {
	// Doc is the document's canonical reference. A reference sent in another
	// spelling (./docs/guide.md, or the file of one of its editions) resolves
	// to it, and results echo it.
	Doc string
	// Format is the name of the document's format.
	Format string
	// SourceLocale is the language the document is written in.
	SourceLocale model.LocaleID
	// Editions says how the format holds editions.
	Editions Editions
	// Edition is set when the reference as sent named a file that holds one
	// edition of Doc, such as the German file of an English page: it is that
	// edition, and an operation sent to that file with no edition addresses
	// it.
	Edition *model.EditionKey
	// Derived lists the editions of the document that live in files of their
	// own and exist, so a change to the document's own edition can name them
	// among the editions it leaves on an older basis.
	Derived []model.EditionKey
	// LanguageNamed says SourceLocale is the language the document's path
	// names, outside a project, rather than a default: a read names the
	// document's own edition by it in each block's ref, as OwnEdition asks.
	LanguageNamed bool
	// Capabilities is what the document's writer can write beyond what its
	// reader read (WriterCapabilities, or DeclaredCapabilities for a writer
	// outside the process). The service applies every operation on the
	// document with it (BlockEnv.Format) and describes the document's format
	// by its declaration. The zero value declares nothing.
	Capabilities Capabilities
}

// Place is where an edition of a document lives.
type Place struct {
	// Kind says whether the edition lives in the document, in a file of its
	// own, or nowhere.
	Kind PlaceKind
	// File is the edition's own file, as a document reference, for
	// PlaceOwnFile.
	File string
	// Home, for PlaceOwnFile, names the home that keeps the edition when it
	// is not the document's: "workspace" for an edition whose file has not
	// been written yet and whose text the workspace home keeps until a
	// delivery writes it there. Empty is the document's home.
	Home string
	// Why says, for PlaceNone, why the edition has no home, as a refusal
	// reports it.
	Why string
	// Keeps says what the format of the file that holds the edition keeps of
	// a block's content (format.ContentKeeper), when the home holds the
	// edition in a file of a format that does not keep every character. An
	// edit that differs from the edition only in what that format does not
	// keep is unchanged. Nil, as for an edition no file holds, compares an
	// edit with the edition whole.
	Keeps format.ContentKeeper
}

// PlaceKind says where an edition lives.
type PlaceKind string

const (
	// PlaceInDocument: the document holds the edition: its own edition, or
	// one a bilingual file holds.
	PlaceInDocument PlaceKind = "in-document"
	// PlaceOwnFile: the edition is a file of its own.
	PlaceOwnFile PlaceKind = "own-file"
	// PlaceNone: the edition has no home. A monolingual document outside a
	// project holds one edition and nowhere to keep another.
	PlaceNone PlaceKind = "none"
)

// Session is one document open in its home.
type Session interface {
	// Info describes the document.
	Info() DocInfo
	// Place says where edition k of the document lives.
	Place(k model.EditionKey) Place
	// Read calls fn with each block of the document at its head, in document
	// order, with the editions want names joined in from their own files. It
	// returns the head's digest. fn returning ErrStop ends the read early with
	// no error.
	Read(ctx context.Context, want Want, fn func(*model.Block) error) (head string, err error)
	// Stage applies e to the document and holds the result ready to commit.
	// Nothing a reader of the home sees changes. When e.End reports a
	// refusal, Stage returns that error and holds nothing.
	Stage(ctx context.Context, want Want, e Editor) (Staged, error)
	// Close releases what the session holds. A staged result must be
	// released first.
	Close() error
}

// GuessingSession is a Session that reads an edition from a file which can hold
// more or fewer texts than the document.
type GuessingSession interface {
	Session
	// Guessed reports whether edition k was joined into block by its place
	// alone, where nothing says that it translates that block. It answers for
	// the block a Read's callback is given.
	Guessed(block string, k model.EditionKey) bool
}

// KeepingSession is a Session whose document can have editions that a keeper has
// until a delivery writes them to their file.
type KeepingSession interface {
	Session
	// Kept reports whether edition k of block is the keeper's and not the one in
	// its file. It answers for the block a Read's callback is given.
	Kept(block string, k model.EditionKey) bool
}

// PictureSession is a Session that gives the pictures its document holds.
type PictureSession interface {
	Session
	// Picture opens the picture that model.Picture.Part names. The caller closes
	// it. It is an *Error with CodeNotFound where the document has none by that
	// name.
	Picture(part string) (io.ReadCloser, error)
}

// ErrStop, returned by a Read callback, ends the read early.
var ErrStop = errors.New("change: stop reading")

// ErrRefused is what an Editor's End returns when an operation of the pass
// was refused. The results say which and why.
var ErrRefused = errors.New("change: an operation was rejected")

// StageRefusal is what a home's Stage may return in place of ErrRefused: the
// refusal, with the files the stage read and the digest it read each at, so
// a refused result lists the documents it read as not written. errors.Is
// reports it as ErrRefused.
type StageRefusal struct {
	// Files are the files the stage read; After equals Before, and none is
	// written.
	Files []StagedFile
}

func (e *StageRefusal) Error() string { return ErrRefused.Error() }

// Unwrap makes a StageRefusal ErrRefused to errors.Is.
func (e *StageRefusal) Unwrap() error { return ErrRefused }

// Want says what a read or a stage needs from a document.
type Want struct {
	// Blocks are the keys of the blocks the caller needs; empty is every
	// block. A home that reads a document whole passes every block anyway,
	// and one that reads by key looks up only these.
	Blocks []string
	// Editions are the editions living in files of their own to join into
	// the blocks.
	Editions []model.EditionKey
	// Own says the document's own file is written: an operation changes its
	// own edition, or an edition it holds in-file. Without it a stage only
	// reads the document.
	Own bool
	// Structural says the change set adds blocks to the document or removes
	// them. The service sets it only for a session that is a
	// StructuralSession, whose home then runs the editor's Restructurer
	// before each pass.
	Structural bool
	// Pictures is told, by a home that reads a file, of every picture the document
	// shows and the block it stands at (model.Picture), nil for one before the
	// first block. A picture at a block comes before the block after it.
	Pictures func(at *model.Block, p model.Picture)
}

// StructuralSession is a session whose home can add blocks to its document
// and remove them: insert_block and delete_block.
type StructuralSession interface {
	Session
	// Structural lists the structural operations the home can write in this
	// document; none when the document's format writes none.
	Structural() []Kind
}

// ContestedSession is a session whose home can hold, for an edition, a write
// that did not land: two machines wrote one edition from one head, and the
// write that sorts later is kept beside the head until a person or an agent
// decides the blocks it changed (core/workhome). A person's or an agent's
// operation that leaves such a block's edition as it stands is then the
// decision to keep that wording, and the home records it as a write.
type ContestedSession interface {
	Session
	// Contested reports whether a write that did not land still names edition
	// k of the block keyed block. The answer holds for the stage in progress.
	Contested(k model.EditionKey, block string) bool
}

// DivergentSession is a session whose home keeps a document whole and can
// hold, beside its head, writes to the document that did not land
// (core/workhome.Documents). A read reports them in Page.Divergent. A block a
// rebase of such a write left contested answers true to Contested when the
// session is also a ContestedSession, so keeping its held wording records the
// decision as for an edition.
type DivergentSession interface {
	Session
	// Divergent lists the writes to the document that did not land, in the
	// order they were recorded.
	Divergent() []DivergentWrite
}

// Restructurer is the part of the service's editor that adds blocks to a
// document and removes them. Before each pass of a stage whose Want is
// Structural, the home reads the document as it stands. It calls
// StartStructure, then Locate with every block in document order, with the
// editions Want names joined in. It then calls Structure, which returns the
// edits to make in the order of the change set, or ErrRefused when an
// operation was refused. The home writes each edit into the document's file and the files
// of its editions; an edit it cannot write it hands to Refuse, and it returns
// ErrRefused. The pass that follows reads what the home wrote: Edit sees each
// added block, and no removed one.
type Restructurer interface {
	StartStructure()
	Locate(b *model.Block)
	Structure() ([]StructuralEdit, error)
	Refuse(e StructuralEdit, err *Error)
}

// EditionRefuser is the part of the service's editor that refuses an edition
// change a home finds, after the pass, that it cannot write in the edition's
// file, such as a translation whose block the format's writer cannot take out
// of that file. RefuseEdition refuses with err the operations of the pass
// that changed edition k of the block the document keys key, and reports
// whether there was one. The home's Stage or Settle then returns ErrRefused,
// and every other operation of the change set is not applied, blocked by the
// refusal, as a refusal in the pass leaves it. A home whose editor is no
// EditionRefuser, or finds no such operation, refuses the document instead.
type EditionRefuser interface {
	RefuseEdition(key string, k model.EditionKey, err *Error) bool
}

// StructuralEdit is one block a change set adds to a document or removes from
// it, as a Restructurer hands it to the home.
type StructuralEdit struct {
	// Kind is KindInsertBlock or KindDeleteBlock.
	Kind Kind
	// Key is the key of the block removed, or of the block added.
	Key string
	// Block is the block removed, as the read before the pass found it with
	// its editions joined, and Index its position in document order.
	Block *model.Block
	Index int
	// Anchor is the key of the block the new one goes after, or before it
	// when Before is set; empty puts the new block last. AnchorBlock and
	// AnchorIndex are that block as read and its position, nil and -1 when
	// an earlier edit of the change set adds it.
	Anchor      string
	AnchorBlock *model.Block
	AnchorIndex int
	Before      bool
	// Editions is the content of each edition of the new block, keyed as
	// the block keys them (the document's own edition by its language).
	Editions map[model.EditionKey][]model.Run
	// op is the index of the operation in the change set.
	op int
}

// Editor applies a change set's operations to the blocks of one document. A
// home calls Begin before each pass over the document, Edit with every block
// in document order, and End after the last. A home that finds at commit that
// the document moved under it makes a second pass over the document as it now
// stands; the editor then starts afresh.
type Editor interface {
	Begin()
	// Edit applies the operations addressed to b, in place, and returns the
	// keys of the editions it changed (b.EditionKeyOf of each).
	Edit(b *model.Block) (changed []model.EditionKey, err error)
	// End finishes a pass. It returns ErrRefused when an operation of the
	// pass was refused.
	End() error
}

// StagedFile is one file a staged change writes, or reads and leaves alone.
type StagedFile struct {
	// File is the file as a document reference.
	File string
	// Edition is set for a file that holds one edition of the document.
	Edition *model.EditionKey
	// Before and After are the file's digests around the change. Before is
	// empty for a file the change creates. After equals Before for a file the
	// change leaves as it was.
	Before string
	After  string
	// Written says Commit put the file's new content in place. A commit an
	// I/O error interrupted leaves some files written and others not.
	Written bool
	// Home names the home that keeps the file's change when it is not the
	// document's (Place.Home); empty is the document's home.
	Home string
	// Recorded says the commit records the file's change itself: a home
	// whose text lives in the log commits by appending the change's record
	// (RecordingStaged), and the service's recorder records nothing more
	// for it.
	Recorded bool
}

// RecordingStaged is a staged change part of which commits by recording it:
// an edition the workspace home keeps, whose text lives in the project's log.
// Before Commit the service hands it the record of the document's change, and
// its commit appends the share of that record its files hold
// (StagedFile.Recorded) only while their head is still the one the stage
// read, which is how two writers of such an edition take turns.
type RecordingStaged interface {
	Staged
	// Recording is given the record of the change, before Commit.
	Recording(rec Record)
	// RecordID is the id of the record the commit appended, empty when it
	// appended none.
	RecordID() string
}

// PlacingStaged is a staged change that can have one edition in two of its Files:
// the blocks a delivery still has to write are in another home (StagedFile.Home),
// and the others in the edition's file. It gives the service the place of each
// block, where Session.Place has one place for the edition.
type PlacingStaged interface {
	Staged
	// FileOf is the index in Files of the place that has edition k of the block
	// the document keys key, or -1 where Session.Place is enough.
	FileOf(key string, k model.EditionKey) int
}

// ContentStaged is a staged change that returns the new content of its files
// before the commit.
type ContentStaged interface {
	Staged
	// Content is what file i of Files will contain, nil when the change
	// writes no such file.
	Content(i int) ([]byte, error)
}

// Staged is a change held ready to commit.
type Staged interface {
	// Files lists the files the change touches.
	Files() []StagedFile
	// Diff renders what the change writes, for a person reading a preview,
	// as a unified diff; empty when the home renders none.
	Diff() string
	// LockKeys names the commit locks the change needs, sorted: for the file
	// home, one per file it reads or writes. The service takes the locks of
	// every staged document of a change set in the order of their keys, so
	// two change sets take the locks they share in one order and cannot
	// deadlock. It refuses a change set two of whose documents need one
	// lock, which is one file named twice.
	LockKeys() []string
	// Lock takes the commit lock key names, blocking until it holds it or
	// ctx ends.
	Lock(ctx context.Context, key string) error
	// Settle makes sure the staged change still applies to the head, with
	// every lock LockKeys names held; it takes any the caller has not. When
	// the head moved since the stage, the home applies the editor to the head
	// as it now stands, once. A refused operation in that pass returns
	// ErrRefused; a head that keeps moving returns an *Error with
	// CodeDocChanged.
	Settle(ctx context.Context) error
	// Commit makes the staged change the head. Settle must have succeeded.
	// After an error, Files reports which files were written.
	Commit(ctx context.Context) error
	// Release drops the commit locks and any staged data. It is safe after
	// Commit, without Settle, and more than once.
	Release() error
}
