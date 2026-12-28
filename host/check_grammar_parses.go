package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/core/storage"
)

const (
	// grammarParsesPending is the number of new parses that are recorded
	// together, so an interrupted first run keeps most of its work.
	grammarParsesPending = 256
	// grammarParsesAge is how long a parse that no run reads is kept, and
	// grammarParsesTouch how old its date is before a run that reads it renews
	// the date.
	grammarParsesAge   = 90 * 24 * time.Hour
	grammarParsesTouch = 7 * 24 * time.Hour
)

// grammarParses are the parses in the check cache of a project, by the text and
// the version of the plugin and its model. They are kept across builds of kapi,
// because the rule reads them again. A nil store has no parses and keeps none.
type grammarParses struct {
	// ctx outlives the run, so a run that is stopped keeps its parses.
	ctx    context.Context
	db     *storage.DB
	parser string

	mu      sync.Mutex
	pending []grammarParseRow
	touched []string
}

type grammarParseRow struct {
	key   string
	words []byte
}

// openGrammarParses opens the parses of the project at recipe. It returns nil
// outside a project, and when the cache is off or cannot be opened.
func openGrammarParses(ctx context.Context, recipe, parser string) *grammarParses {
	if recipe == "" || os.Getenv("KAPI_NO_CHECK_CACHE") != "" {
		return nil
	}
	db := openCheckIndex(filepath.Dir(recipe))
	if db == nil {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	_, _ = db.ExecContext(ctx, `DELETE FROM parses WHERE used < ?`, time.Now().Add(-grammarParsesAge).Unix())
	return &grammarParses{ctx: ctx, db: db, parser: parser}
}

func (s *grammarParses) key(text string) string {
	sum := sha256.Sum256([]byte(partjoin.NUL(s.parser, text)))
	return hex.EncodeToString(sum[:])
}

// get returns the parse of a text.
func (s *grammarParses) get(text string) ([]check.GrammarWord, bool) {
	if s == nil {
		return nil, false
	}
	key := s.key(text)
	var data []byte
	var used int64
	if err := s.db.QueryRowContext(s.ctx, `SELECT words, used FROM parses WHERE key = ?`, key).Scan(&data, &used); err != nil {
		return nil, false
	}
	var words []check.GrammarWord
	if err := json.Unmarshal(data, &words); err != nil {
		return nil, false
	}
	if time.Since(time.Unix(used, 0)) > grammarParsesTouch {
		s.mu.Lock()
		s.touched = append(s.touched, key)
		s.mu.Unlock()
	}
	return words, true
}

// put records the parse of each text.
func (s *grammarParses) put(texts []string, parses [][]check.GrammarWord) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, text := range texts {
		if data, err := json.Marshal(parses[i]); err == nil {
			s.pending = append(s.pending, grammarParseRow{s.key(text), data})
		}
	}
	if len(s.pending) >= grammarParsesPending {
		s.flush()
	}
}

// flush writes what the run has gathered, in one transaction. After a failure
// the next run parses these texts again.
func (s *grammarParses) flush() {
	pending, touched := s.pending, s.touched
	s.pending, s.touched = nil, nil
	if len(pending)+len(touched) == 0 {
		return
	}
	tx, err := s.db.BeginTx(s.ctx, nil)
	if err != nil {
		return
	}
	now := time.Now().Unix()
	for _, row := range pending {
		if _, err := tx.ExecContext(s.ctx, `INSERT OR REPLACE INTO parses (key, words, used) VALUES (?, ?, ?)`, row.key, row.words, now); err != nil {
			_ = tx.Rollback()
			return
		}
	}
	for _, key := range touched {
		if _, err := tx.ExecContext(s.ctx, `UPDATE parses SET used = ? WHERE key = ?`, now, key); err != nil {
			_ = tx.Rollback()
			return
		}
	}
	_ = tx.Commit()
}

func (s *grammarParses) close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flush()
	_ = s.db.Close()
}
