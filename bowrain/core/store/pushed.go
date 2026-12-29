package store

import (
	"context"
	"errors"
	"time"

	"github.com/neokapi/neokapi/core/model"
)

// BlockVersion is one version of a block, by the hashes a sync compares: its
// source text, its name and properties, the revision of its source with the
// inline codes, where its document puts it and how it shows it, and whether it
// is translatable.
type BlockVersion struct {
	ContentHash    string
	ContextHash    string
	SourceRevision string
	LayoutHash     string
	Translatable   bool
}

// RecordHash is the version's transfer hash, as venue.RecordHash takes it of
// the block.
func (v BlockVersion) RecordHash() string {
	return model.ComputeRecordHash(v.ContentHash, v.ContextHash, v.SourceRevision, v.LayoutHash, v.Translatable)
}

// HeldSource is what a stream holds of one block, as a push compares it with
// the version the push's file holds.
//
// Three versions decide what the push does to the block's source: the one the
// file sends, the one the stream stores, and Pushed, the one the file held in
// the push before. A person who changed the source on the server made the
// stored one differ from Pushed; a person who changed the file made the sent
// one differ from it.
type HeldSource struct {
	BlockHashRow
	// Conflict is the id of the block's open conflict, or empty.
	Conflict string
	// ParentRevision is, on an overlay, the source revision of the same block
	// on the stream it lies over. It is empty on any other stream, and for a
	// block that stream does not hold.
	ParentRevision string
}

// PushedVersion is the version of one block its file holds after a push.
type PushedVersion struct {
	// BlockID is the row's id.
	BlockID string
	// Stored says the file holds the version the stream stores now, and
	// leaves the two fields below unread.
	Stored bool
	// ContentHash and SourceRevision are the file's own source, where the
	// stream keeps another. The rest of a version (its name, type,
	// properties and translatability) is always the file's, so the row's own
	// is recorded for it.
	ContentHash, SourceRevision string
	// Gone says the file no longer holds the block.
	Gone bool
}

// The fields a conflict can be about.
const (
	// ConflictSource is a source text that changed on the server and in the
	// file to two different texts.
	ConflictSource = "source"
	// ConflictRemoved is a block its file no longer holds, whose source was
	// changed on the server since the file last held it.
	ConflictRemoved = "removed"
)

// PushConflict is a conflict a push leaves on one block. The block keeps the
// source the stream holds.
type PushConflict struct {
	ID      string
	BlockID string
	// Field is ConflictSource or ConflictRemoved.
	Field string
	// ServerRevision is the revision of the source the stream keeps.
	ServerRevision string
	// PushedRevision, PushedContentHash and PushedSource are the source the
	// file holds, empty for ConflictRemoved.
	PushedRevision    string
	PushedContentHash string
	PushedSource      []model.Run
}

// OpenConflict is an open conflict with the block it is about, as a person
// reads it to answer it. PushConflict.ServerRevision is the revision of the
// source the stream holds now, which can be a later one than the push met.
type OpenConflict struct {
	PushConflict
	Stream   string
	ItemName string
	// Unit is the block's durable key in its item.
	Unit string
	// ServerSource is the source the stream holds now.
	ServerSource []model.Run
	// PushedBy is the member whose push it came with, and Since when the
	// block came into conflict.
	PushedBy string
	Since    time.Time
}

// OpenConflictKey is an open conflict's place in the order they came up.
type OpenConflictKey struct {
	Since time.Time
	ID    string
}

// SourceEditor is a member who may edit a project's source, with what decides
// whether they may edit the source of a restricted and of a published block.
// The zero value may edit the open blocks alone.
type SourceEditor struct {
	// UserID owns restricted blocks of their own.
	UserID string
	// Reviews reports a reviewer of the source language, who may edit every
	// restricted block.
	Reviews bool
	// Manages reports a manager of the project, who may edit every published
	// block.
	Manages bool
}

// BlockAccessError refuses a write to a block whose access state leaves it to
// other members.
type BlockAccessError struct {
	// Access is the block's access state.
	Access string
}

func (e *BlockAccessError) Error() string {
	return "a " + e.Access + " block takes an edit from other members"
}

// The answers to a conflict.
const (
	// AnswerServer keeps what the stream holds: its source, or the block its
	// file no longer has. A person who writes the source the stream holds
	// already gives this answer.
	AnswerServer = "server"
	// AnswerPushed takes the file's side: its source, or the removal.
	AnswerPushed = "pushed"
	// AnswerText is a source the person wrote.
	AnswerText = "text"
)

// ConflictAnswer settles one open conflict.
type ConflictAnswer struct {
	ID string
	// Answer is AnswerServer, AnswerPushed or AnswerText. One that changes the
	// block's source goes with the block write that changes it
	// (WithConflictAnswer).
	Answer string
	// By is the member who answered. The answer is refused with a
	// BlockAccessError when they may not edit the block's source.
	By SourceEditor
	// ServerRevision and PushedRevision are the versions the member was
	// shown. The answer is refused with ErrConflictMoved when either is
	// another one now.
	ServerRevision, PushedRevision string
}

type conflictAnswerKey struct{}

// WithConflictAnswer returns ctx for the block write that carries out a. The
// write settles the conflict in its own transaction: BeginBlockWrite returns
// the errors of AnswerConflict when the answer does not hold, and a write that
// is discarded leaves the conflict open.
func WithConflictAnswer(ctx context.Context, a ConflictAnswer) context.Context {
	return context.WithValue(ctx, conflictAnswerKey{}, a)
}

// ConflictAnswerOf returns the answer WithConflictAnswer set, and whether it
// set one.
func ConflictAnswerOf(ctx context.Context) (ConflictAnswer, bool) {
	a, ok := ctx.Value(conflictAnswerKey{}).(ConflictAnswer)
	return a, ok
}

var (
	// ErrConflictEnded reports a conflict that is no longer open.
	ErrConflictEnded = errors.New("the conflict is settled already")
	// ErrConflictMoved reports a conflict whose texts changed since they were
	// shown.
	ErrConflictMoved = errors.New("the conflict changed since it was read")
)

// ConflictStore is the optional capability of a content store that lists the
// conflicts pushes left and records what a person decides about them. A
// conflict whose two texts agree by now is not listed; the next push ends it.
type ConflictStore interface {
	// CountOpenConflicts counts the open conflicts of one stream on the blocks
	// whose source by may edit.
	CountOpenConflicts(ctx context.Context, projectID, stream string, by SourceEditor) (int, error)
	// ListOpenConflicts returns up to limit of the conflicts
	// CountOpenConflicts counts, oldest first, after the key when there is one.
	ListOpenConflicts(ctx context.Context, projectID, stream string, by SourceEditor, after *OpenConflictKey, limit int) ([]OpenConflict, error)
	// GetOpenConflict reads one open conflict of a project. It returns
	// ErrConflictEnded for one that is settled or not there, and a
	// BlockAccessError for one that by may not answer.
	GetOpenConflict(ctx context.Context, projectID, conflictID string, by SourceEditor) (*OpenConflict, error)
	// AnswerConflict settles a conflict in one transaction: it records the
	// answer and who gave it, and takes the file's version as the base, so a
	// push that repeats the version does not ask again. AnswerPushed to a
	// ConflictRemoved removes the block. It writes no source: an answer that
	// changes one goes with the block write (WithConflictAnswer). It returns
	// ErrConflictEnded, ErrConflictMoved or a BlockAccessError when the answer
	// does not hold.
	AnswerConflict(ctx context.Context, projectID string, a ConflictAnswer) error
}

// AnsweredConflict names a clash a person already settled for the server: the
// stream's source at ServerRevision, against a file's at PushedRevision.
type AnsweredConflict struct {
	BlockID, ServerRevision, PushedRevision string
}

// PushMergeStore is the part of PushApplier that settles which source a push
// leaves on each block it names. Each verb is one statement, whatever the
// number of blocks.
type PushMergeStore interface {
	// HeldSources reads what the stream holds of the blocks of the named items
	// that a push may have to settle, with the version each block's file held
	// in the last push: the rows sent names by id, the ones with no such
	// version, the ones whose source differs from it, the ones the file no
	// longer holds, and the ones with an open conflict. Any other row holds
	// what its file last pushed and is left out, so a push that changes
	// nothing reads nothing.
	HeldSources(ctx context.Context, projectID, stream string, items, sent []string) ([]HeldSource, error)
	// EditedOnServer reports which of the blocks hold a source a person or a
	// tool wrote on the server: the last source change of the block is one
	// the change service recorded, and no push came after it. It is asked
	// for a block with no pushed version, and reads the change log and the
	// audit log. A change neither log names reads as the file's own.
	EditedOnServer(ctx context.Context, projectID, stream string, blockIDs []string) (map[string]bool, error)
	// TranslationsEditedOnServer reports which of the translations hold wording
	// that was written on the server: the last change of its wording, on the
	// stream or on the nearest one it took its content over from, is one the
	// change service recorded. Wording that a push brought is not among them,
	// whoever wrote it.
	TranslationsEditedOnServer(ctx context.Context, projectID, stream string, translations []TargetRef) (map[TargetRef]bool, error)
	// AnsweredConflicts returns the clashes on the blocks that a person
	// settled for the server, so the same two texts are not asked about
	// twice.
	AnsweredConflicts(ctx context.Context, projectID, stream string, blockIDs []string) (map[AnsweredConflict]bool, error)
	// RecordPushedVersions records the version of each block its file holds
	// after this push. A block the stream does not hold is left out.
	RecordPushedVersions(ctx context.Context, projectID, stream string, versions []PushedVersion) error
	// OpenConflicts records the conflicts a push leaves. A block has one open
	// conflict at a time, so one that is open already takes the new versions
	// and keeps its id and its age. It returns, by block, the id of each
	// conflict it wrote; one that names the same versions already is not
	// written.
	OpenConflicts(ctx context.Context, projectID, stream, pushedBy, pushID string, conflicts []PushConflict) (map[string]string, error)
	// EndConflicts closes the open conflicts of the blocks because the two
	// sides no longer differ.
	EndConflicts(ctx context.Context, projectID, stream string, blockIDs []string) error
}
