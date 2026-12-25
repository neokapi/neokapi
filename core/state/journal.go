package state

import (
	"context"
	"fmt"
	"time"

	"github.com/neokapi/neokapi/core/storage"
)

// Journal is the operation log a ledger records its entries in before they are
// written (core/projector). The ledger is then a projection of the log: every
// entry the ledger holds is one the log carries, so replaying the log rebuilds
// the ledger, and a log merged from another machine brings its decisions.
//
// RecordEntries returns once the log holds the entries and they are applied to
// the ledger, which the journal does through ApplyEntries. RecordAdoptions
// does the same for document adoptions, through ApplyAdoptions.
type Journal interface {
	RecordEntries(ctx context.Context, entries []JournalEntry) error
	RecordAdoptions(ctx context.Context, adoptions []Adoption) error
}

// JournalEntry is one ledger write, as the log carries it.
type JournalEntry struct {
	// ID is the entry's content address (Address). An entry recorded for the
	// first time is one operation in every log that holds it, however many
	// times and on however many machines it is recorded.
	ID string `json:"id"`
	// State is the record the entry asserts.
	State UnitState `json:"state"`
	// Actor and Origin are who recorded it and how it arrived.
	Actor  string      `json:"actor,omitempty"`
	Origin EntryOrigin `json:"origin,omitempty"`
	// Revoked marks a withdrawal.
	Revoked bool `json:"revoked,omitempty"`
	// Recorded is the moment the entry was written, which orders the entries
	// of one pairing.
	Recorded time.Time `json:"recorded"`
	// Reassert moves the moment of an entry the ledger already holds forward,
	// so it answers for its pairing again. An entry written without it is
	// left as the ledger holds it, which is what reading a record in does.
	Reassert bool `json:"reassert,omitempty"`
	// Held reports that the ledger held the entry when it was written, so the
	// write re-asserts an old decision rather than recording a new one.
	Held bool `json:"held,omitempty"`
	// Beside is Entry.Beside.
	Beside string `json:"beside,omitempty"`
}

// SetJournal routes every ledger write through a journal. A store opened in a
// workspace has one; the embedded layout, with no log, writes directly.
func (w *WorkStore) SetJournal(j Journal) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.journal = j
}

// ApplyEntries writes journal entries into the ledger of a context database, in
// one transaction. It is how a journal applies what it recorded, and how a
// rebuild replays it. An entry that decides nothing (UnitState.Decides), which
// only a log an earlier release wrote can carry, is left out.
func ApplyEntries(ctx context.Context, db *storage.DB, entries []JournalEntry) error {
	if len(entries) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("state: apply entries: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, e := range entries {
		if !e.Revoked && !e.State.Decides() {
			continue
		}
		if err := insertEntry(ctx, tx, e); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("state: apply entries: %w", err)
	}
	return nil
}
