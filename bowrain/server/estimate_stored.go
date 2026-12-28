package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/core/version"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms"
)

// The counts of an estimate take a read of every text of the stream, which is
// longer than a person waits for a page. So the server stores the counts of each
// stream (store.StreamEstimateStore) with what they were counted from. A read
// compares that with what is there now, which reads no text. No change has to be
// announced: a write that no event carries makes the counts stale as well.
//
// Reading an estimate writes nothing. A count that is stored begins with a
// request to count (begin), and after a run or a first import (refresh).
//
// What the credits cost, the balance and the provider are no part of the
// counts. The server works them out for each request.

const (
	// estimateCountLimit is how long one count may take. After that, another
	// count of the stream can begin.
	estimateCountLimit = 5 * time.Minute
	// estimateCountsAtOnce is how many streams a server counts at a time.
	estimateCountsAtOnce = 2
)

// estimateRules is the part of a basis that is compared value by value.
type estimateRules struct {
	// Release is the build that counted. Another one may count differently.
	Release string `json:"release"`
	// Day is the day of the count: a term, and a rule of the governance
	// document, can hold from one date to another.
	Day string `json:"day"`
	// Terms is the revision of the workspace's terms.
	Terms string `json:"terms"`
	// Voices is a digest of the workspace's voice profiles, and Voice the one
	// the workspace is written in by default.
	Voices string `json:"voices"`
	Voice  string `json:"voice"`
	// LeftToAPerson are the files that a run leaves to a person, by language.
	LeftToAPerson string `json:"left_to_a_person"`
}

// estimateBasis is what the counts of a stream were counted from, beside the
// content the store compares itself.
type estimateBasis struct {
	estimateRules
	// Memory is the mark of the workspace's content memory, empty for a
	// project without one.
	Memory string `json:"memory"`
}

// storedCounts are the counts of a stream as they are stored.
type storedCounts struct {
	jobs.ConvergenceEstimate
	// Incomplete is true when a read failed and the counts went on without it.
	// Such counts are stale from the start.
	Incomplete bool `json:"incomplete,omitempty"`
}

// markedMemory is a content memory that finds out whether it changed
// (the PostgreSQL store).
type markedMemory interface {
	Mark(ctx context.Context) (string, error)
	Holds(ctx context.Context, mark string) (bool, error)
}

// countedEstimate are the counts of a stream, and how current they are.
type countedEstimate struct {
	jobs.ConvergenceEstimate
	// at is when they were counted. It is zero when there are none yet.
	at time.Time
	// stale is true when something changed since, and counting while a server
	// counts the stream.
	stale, counting bool
}

// isCurrent reports whether there are counts and nothing changed since.
func (c countedEstimate) isCurrent() bool { return !c.at.IsZero() && !c.stale }

// streamEstimates reads and stores what a run of each stream would do.
type streamEstimates struct {
	o     *convergenceOrchestrator
	slots chan struct{}
	limit time.Duration

	// work runs beside the requests. Its context ends with the server (stop),
	// and not with the request that asked for it. After stop it runs nothing
	// and returns false.
	work  func(do func(ctx context.Context) error) bool
	stop  context.CancelCauseFunc
	going sync.WaitGroup
}

func newStreamEstimates(o *convergenceOrchestrator) *streamEstimates {
	ctx, stop := context.WithCancelCause(context.Background())
	e := &streamEstimates{o: o, slots: make(chan struct{}, estimateCountsAtOnce), limit: estimateCountLimit}
	var mu sync.Mutex // a wait for the work begins after the last work is added
	e.stop = func(cause error) {
		mu.Lock()
		defer mu.Unlock()
		stop(cause)
	}
	e.work = func(do func(ctx context.Context) error) bool {
		mu.Lock()
		defer mu.Unlock()
		if ctx.Err() != nil {
			return false
		}
		e.going.Go(func() {
			if err := observe.Contain(ctx, "estimate", func() error { return do(ctx) }); err != nil && ctx.Err() == nil {
				slog.WarnContext(ctx, "estimate: the stream was not counted", "error", err)
			}
		})
		return true
	}
	return e
}

// close ends the counts that are going on and waits for them until ctx ends.
func (e *streamEstimates) close(ctx context.Context) {
	e.stop(errServerStopping)
	ended := make(chan struct{})
	go func() { e.going.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-ctx.Done():
	}
}

// store is the store of the counts, for a project whose stores all find out
// whether they changed. ok is false otherwise, and each request then counts.
func (e *streamEstimates) store(proj *platstore.Project) (platstore.StreamEstimateStore, bool) {
	s := e.o.server
	held, ok := platstore.StreamEstimates(s.ContentStore)
	if !ok || (s.wsStores != nil && s.wsStores.pgDB == nil) {
		return nil, false
	}
	if s.VoiceStore != nil && proj.WorkspaceID != "" {
		if _, ok := voicescope.InWorkspace(s.VoiceStore, proj.WorkspaceID).(digestedVoices); !ok {
			return nil, false
		}
	}
	return held, true
}

// digestedVoices is a voice store that finds out whether a profile changed
// (the PostgreSQL store).
type digestedVoices interface {
	ProfilesDigest(ctx context.Context) (string, error)
}

// current returns the counts of the stream as they are now. Where the stored
// ones are stale or missing it counts, and stores nothing.
func (e *streamEstimates) current(ctx context.Context, proj *platstore.Project, stream string) (countedEstimate, error) {
	if held, ok := e.store(proj); ok {
		if last, err := e.read(ctx, held, proj, stream); err != nil || last.isCurrent() {
			return last, err
		}
	}
	began := time.Now().UTC()
	est, err := e.o.countEstimate(ctx, proj, runStream(stream))
	return countedEstimate{ConvergenceEstimate: est, at: began}, err
}

// stored returns the stored counts of the stream, and counts nothing. There are
// none before the first count of the stream has ended.
func (e *streamEstimates) stored(ctx context.Context, proj *platstore.Project, stream string) (countedEstimate, error) {
	held, ok := e.store(proj)
	if !ok {
		return e.current(ctx, proj, stream)
	}
	return e.read(ctx, held, proj, stream)
}

func (e *streamEstimates) read(ctx context.Context, held platstore.StreamEstimateStore, proj *platstore.Project, stream string) (countedEstimate, error) {
	kept, err := held.StreamEstimate(ctx, proj.ID, runStream(stream))
	if err != nil || kept == nil {
		return countedEstimate{}, err
	}
	out := countedEstimate{counting: !kept.StartedAt.IsZero() && time.Since(kept.StartedAt) < e.limit}
	var counts storedCounts
	var basis estimateBasis
	if kept.CountedAt.IsZero() || json.Unmarshal(kept.Counts, &counts) != nil || json.Unmarshal(kept.Basis, &basis) != nil {
		return out, nil // none, or those of another release in another form
	}
	out.ConvergenceEstimate, out.at = counts.ConvergenceEstimate, kept.CountedAt
	out.stale = kept.Stale || counts.Incomplete
	if !out.stale {
		holds, err := e.holds(ctx, proj, stream, basis)
		if err != nil {
			return countedEstimate{}, err
		}
		out.stale = !holds
	}
	return out, nil
}

// begin starts a count of the stream, unless the stored counts are current or a
// count is going on already, on this server or another. It returns the stored
// counts, and does not wait for the new ones.
func (e *streamEstimates) begin(ctx context.Context, proj *platstore.Project, stream string) (countedEstimate, error) {
	held, ok := e.store(proj)
	if !ok {
		return e.current(ctx, proj, stream)
	}
	stream = runStream(stream)
	last, err := e.read(ctx, held, proj, stream)
	if err != nil || last.counting || last.isCurrent() {
		return last, err
	}
	// The basis and the state of the content are read before the texts: a
	// change during the count then makes its counts stale.
	basis, err := e.basis(ctx, proj, stream)
	if err != nil {
		return last, fmt.Errorf("estimate: %w", err)
	}
	b, err := json.Marshal(basis)
	if err != nil {
		return last, fmt.Errorf("estimate: encode the basis: %w", err)
	}
	started, err := held.StartStreamEstimate(ctx, proj.ID, stream, b, e.limit)
	if err != nil {
		return last, err
	}
	last.counting = true
	if started.IsZero() {
		return last, nil // another request was first
	}
	began := e.work(func(ctx context.Context) error {
		ctx, end := observe.Transaction(ctx, "background.task", "estimate")
		observe.TagTransaction(ctx, "project_id", proj.ID)
		err := e.count(ctx, held, proj.ID, stream, started)
		end(err)
		return err
	})
	if !began { // the server stops
		last.counting = false
		return last, held.FinishStreamEstimate(ctx, proj.ID, stream, started, nil)
	}
	return last, nil
}

// count counts the stream and ends the count that began at started, with its
// counts or without any.
func (e *streamEstimates) count(ctx context.Context, held platstore.StreamEstimateStore, projectID, stream string, started time.Time) error {
	counts, err := e.countTexts(ctx, projectID, stream, started)
	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("estimate: the count was ended: %w", context.Cause(ctx))
	}
	// A server that stops ends its count, so that another one can begin.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return errors.Join(err, held.FinishStreamEstimate(ctx, projectID, stream, started, counts))
}

func (e *streamEstimates) countTexts(ctx context.Context, projectID, stream string, started time.Time) ([]byte, error) {
	ctx, cancel := context.WithDeadline(ctx, started.Add(e.limit))
	defer cancel()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case e.slots <- struct{}{}:
	}
	defer func() { <-e.slots }()
	proj, err := e.o.server.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("estimate: read the project: %w", err)
	}
	est, err := e.o.countEstimate(ctx, proj, stream)
	if err != nil {
		return nil, err
	}
	return json.Marshal(storedCounts{ConvergenceEstimate: est, Incomplete: est.Unread != nil})
}

// refresh starts a count after something that changes the numbers a person looks
// at next: a run, or a first import. Of the other streams it counts those that
// were counted before.
func (e *streamEstimates) refresh(projectID, stream string) {
	stream = runStream(stream)
	e.work(func(ctx context.Context) error {
		proj, err := e.o.server.ContentStore.GetProject(ctx, projectID)
		if err != nil {
			return fmt.Errorf("estimate: read the project: %w", err)
		}
		held, ok := e.store(proj)
		if !ok {
			return nil
		}
		if stream != mainStream {
			if last, err := held.StreamEstimate(ctx, projectID, stream); err != nil || last == nil {
				return err
			}
		}
		_, err = e.begin(ctx, proj, stream)
		return err
	})
}

// basis reads what a count of the stream would be counted from now, beside the
// content.
func (e *streamEstimates) basis(ctx context.Context, proj *platstore.Project, stream string) (b estimateBasis, err error) {
	if b.estimateRules, err = e.rules(ctx, proj, stream); err != nil {
		return b, err
	}
	stores := e.o.estimateStores(ctx, proj)
	if stores.memory == nil {
		return b, nil
	}
	marked, ok := stores.memory.(markedMemory)
	if !ok {
		return b, fmt.Errorf("content memory %T has no mark of its state", stores.memory)
	}
	b.Memory, err = marked.Mark(ctx)
	return b, err
}

// holds reports whether a count of the stream would be counted from basis now.
func (e *streamEstimates) holds(ctx context.Context, proj *platstore.Project, stream string, basis estimateBasis) (bool, error) {
	now, err := e.rules(ctx, proj, runStream(stream))
	if err != nil || now != basis.estimateRules {
		return false, err
	}
	stores := e.o.estimateStores(ctx, proj)
	marked, _ := stores.memory.(markedMemory)
	if stores.unread != nil || (marked == nil) != (basis.Memory == "") {
		return false, nil
	}
	if marked == nil {
		return true, nil
	}
	return marked.Holds(ctx, basis.Memory)
}

// rules reads the part of the basis that is compared value by value.
func (e *streamEstimates) rules(ctx context.Context, proj *platstore.Project, stream string) (estimateRules, error) {
	s := e.o.server
	r := estimateRules{
		Release: version.Version + " " + version.Commit,
		Day:     time.Now().UTC().Format(time.DateOnly),
	}
	var err error
	if r.LeftToAPerson, err = e.o.leftToAPersonDigest(ctx, proj.ID, stream); err != nil {
		return r, err
	}
	if s.wsStores != nil {
		tb, err := s.workspaceTermsByID(ctx, proj.WorkspaceID)
		if err != nil {
			return r, err
		}
		if revised, ok := tb.(revisionedTerms); ok {
			if r.Terms, err = revised.Revision(ctx); err != nil {
				return r, err
			}
		}
	}
	if s.VoiceStore != nil {
		// A project nobody has claimed yet holds no profile.
		if voices, ok := voicescope.InWorkspace(s.VoiceStore, proj.WorkspaceID).(digestedVoices); ok {
			if r.Voices, err = voices.ProfilesDigest(ctx); err != nil {
				return r, err
			}
		}
	}
	if wd := s.editorVoiceContext().WorkspaceDefault; wd != nil {
		if r.Voice, err = wd.WorkspaceVoiceProfileID(ctx, proj.WorkspaceID); err != nil {
			return r, fmt.Errorf("read the voice bound at the workspace: %w", err)
		}
	}
	return r, nil
}

// estimateStores are the content memory and the terms an estimate reads. unread
// is why one could not be opened: the count then goes on without it.
type estimateStores struct {
	memory memory.Store
	terms  terms.Terminology
	unread error
}

func (o *convergenceOrchestrator) estimateStores(ctx context.Context, proj *platstore.Project) (out estimateStores) {
	s := o.server
	if s.wsStores == nil {
		return out
	}
	tm, err := s.wsStores.memoryOf(ctx, proj.WorkspaceID)
	if err != nil {
		out.unread = fmt.Errorf("open the content memory: %w", err)
	} else {
		out.memory = tm
	}
	tb, err := s.projectTermsByID(ctx, proj.WorkspaceID, proj.ID)
	switch {
	case err != nil:
		out.unread = fmt.Errorf("open the terms: %w", err)
	case tb != nil:
		out.terms = tb
	}
	return out
}

// countEstimate counts what a run of the stream would do.
func (o *convergenceOrchestrator) countEstimate(ctx context.Context, proj *platstore.Project, stream string) (jobs.ConvergenceEstimate, error) {
	s := o.server
	stores := o.estimateStores(ctx, proj)
	est, err := jobs.EstimateConvergence(ctx, s.ContentStore, stores.memory, stores.terms, s.sourceRules(proj), proj, stream,
		o.leftToAPerson(ctx, proj.ID, stream).skip)
	if err == nil && est.Unread == nil {
		est.Unread = stores.unread
	}
	return est, err
}

// leftToAPersonDigest is what leftToAPerson reads, as text.
func (o *convergenceOrchestrator) leftToAPersonDigest(ctx context.Context, projectID, stream string) (string, error) {
	runs := o.server.ConvergenceRunStore
	if runs == nil {
		return "", nil
	}
	rows, err := runs.NeedsPerson(ctx, projectID, stream)
	if err != nil {
		return "", fmt.Errorf("read the work that needs a person: %w", err)
	}
	b, err := json.Marshal(rows) // the keys of a map are sorted
	if err != nil {
		return "", fmt.Errorf("encode the work that needs a person: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
