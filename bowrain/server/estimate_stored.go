package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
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
// longer than a person waits for a page. So the server keeps the counts of each
// stream (store.StreamEstimateStore) with a basis: what they were counted from.
// Each request compares the basis with what is there now, which reads no text,
// and the counts are current while it holds. No change has to be announced: a
// write that no event carries is found as well.
//
// What the credits cost, the balance and the provider are no part of the
// counts. The server works them out for each request.

const (
	// estimateCountLimit is how long one count may take.
	estimateCountLimit = 10 * time.Minute
	// estimateCountsAtOnce is how many streams a server counts at a time.
	estimateCountsAtOnce = 2
	// estimateSoon is how long a request that takes older counts waits for new
	// ones, so that a small project is shown current ones at once.
	estimateSoon = time.Second
	// estimateRest is how long a stream is not counted again for a request
	// that takes older counts. After a longer count it is estimateRestShare
	// times what that took, so that a stream that keeps changing is counted
	// for a fourth of the time at most.
	estimateRest      = 30 * time.Second
	estimateRestShare = 3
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

// estimateBasis is what the counts of a stream were counted from.
type estimateBasis struct {
	estimateRules
	// Content is the mark of the stream's content, of the project and its
	// settings (store.StreamEstimateStore.MarkStreamContent).
	Content string `json:"content"`
	// Memory is the mark of the workspace's content memory, empty for a
	// project without one.
	Memory string `json:"memory"`
	// Unread is true when a read failed and the counts went on without it.
	// Such a basis never holds.
	Unread bool `json:"unread,omitempty"`
}

// markedMemory is a content memory that can tell whether it changed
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
	// counting is true while the server counts them again, and outdated when
	// something changed since and it does not count yet.
	counting, outdated bool
}

// outOfDate returns older counts after a count that failed, or its error when
// there are none.
func (c countedEstimate) outOfDate(failed error) (countedEstimate, error) {
	if c.at.IsZero() {
		return c, failed
	}
	c.outdated = true
	return c, nil
}

// estimateCount is a count of one stream that is going on.
type estimateCount struct {
	done chan struct{} // closed when the fields below are set

	basis   estimateBasis
	counted countedEstimate
	err     error
}

// estimateFailure is a count that failed, kept for estimateRest.
type estimateFailure struct {
	at  time.Time
	err error
}

// streamEstimates counts what a run of a stream would do, keeps the counts, and
// answers from them while they hold.
type streamEstimates struct {
	o *convergenceOrchestrator

	// start runs a count beside the requests. Its context ends with the server
	// (stop), and not with the request that asked for the count.
	start func(count func(ctx context.Context))
	stop  context.CancelCauseFunc
	slots chan struct{}
	going sync.WaitGroup
	soon  time.Duration
	rest  time.Duration

	mu     sync.Mutex
	counts map[streamKey]*estimateCount
	failed map[streamKey]estimateFailure
}

func newStreamEstimates(o *convergenceOrchestrator) *streamEstimates {
	ctx, stop := context.WithCancelCause(context.Background())
	e := &streamEstimates{
		o: o, stop: stop, soon: estimateSoon, rest: estimateRest,
		slots:  make(chan struct{}, estimateCountsAtOnce),
		counts: map[streamKey]*estimateCount{}, failed: map[streamKey]estimateFailure{},
	}
	e.start = func(count func(ctx context.Context)) { e.going.Go(func() { count(ctx) }) }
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

// kept is the store of the counts, for a project whose stores can all tell
// whether they changed. ok is false otherwise, and each request then counts.
func (e *streamEstimates) kept(proj *platstore.Project) (platstore.StreamEstimateStore, bool) {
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

// digestedVoices is a voice store that can tell whether a profile changed
// (the PostgreSQL store).
type digestedVoices interface {
	ProfilesDigest(ctx context.Context) (string, error)
}

// current returns the counts of the stream as they are now. It counts when
// nothing kept holds, and waits for the end.
func (e *streamEstimates) current(ctx context.Context, proj *platstore.Project, stream string) (countedEstimate, error) {
	asked, stream := time.Now(), runStream(stream)
	held, ok := e.kept(proj)
	if !ok {
		est, err := e.o.countEstimate(ctx, proj, stream)
		return countedEstimate{ConvergenceEstimate: est, at: asked}, err
	}
	last, holds, err := e.last(ctx, held, proj, stream)
	if err != nil {
		return countedEstimate{}, err
	}
	for !holds {
		c := e.count(held, proj.ID, stream)
		select {
		case <-ctx.Done():
			return countedEstimate{}, ctx.Err()
		case <-c.done:
		}
		if c.err != nil {
			return countedEstimate{}, c.err
		}
		last = c.counted
		// A count another request began can be older than a change this caller
		// made before it asked.
		if holds = !last.at.Before(asked); !holds {
			if holds, err = e.holds(ctx, held, proj, stream, c.basis); err != nil {
				return countedEstimate{}, err
			}
		}
	}
	return last, nil
}

// latest returns the counts of the stream the server has now. Where they do
// not hold any more, it starts a count, waits a moment for its end, and
// otherwise returns the older ones as counting. There are none before the
// first count of a stream has ended.
func (e *streamEstimates) latest(ctx context.Context, proj *platstore.Project, stream string) (countedEstimate, error) {
	asked, stream := time.Now(), runStream(stream)
	held, ok := e.kept(proj)
	if !ok {
		return e.current(ctx, proj, stream)
	}
	last, holds, err := e.last(ctx, held, proj, stream)
	if err != nil || holds {
		return last, err
	}
	if failed, ok := e.failure(streamKey{proj.ID, stream}); ok {
		return last.outOfDate(failed.err)
	}
	if last.outdated {
		return last, nil
	}
	c := e.count(held, proj.ID, stream)
	moment := time.NewTimer(e.soon)
	defer moment.Stop()
	select {
	case <-ctx.Done():
		return countedEstimate{}, ctx.Err()
	case <-moment.C:
		last.counting = true
		return last, nil
	case <-c.done:
	}
	if c.err != nil {
		return last.outOfDate(c.err)
	}
	last = c.counted
	if last.at.Before(asked) {
		holds, err := e.holds(ctx, held, proj, stream, c.basis)
		if err != nil {
			return countedEstimate{}, err
		}
		last.outdated = !holds
	}
	return last, nil
}

// last returns the counts that are kept and whether they hold. outdated is set
// on ones that do not and that were counted a moment ago. Without any, the
// counts are zero.
func (e *streamEstimates) last(ctx context.Context, held platstore.StreamEstimateStore, proj *platstore.Project, stream string) (last countedEstimate, holds bool, err error) {
	kept, err := held.GetStreamEstimate(ctx, proj.ID, stream)
	if err != nil || kept == nil {
		return countedEstimate{}, false, err
	}
	var basis estimateBasis
	if json.Unmarshal(kept.Basis, &basis) != nil || json.Unmarshal(kept.Counts, &last.ConvergenceEstimate) != nil {
		// Another release kept them in another form.
		return countedEstimate{}, false, nil
	}
	last.at = kept.CountedAt.UTC()
	if holds, err = e.holds(ctx, held, proj, stream, basis); err != nil {
		return countedEstimate{}, false, err
	}
	rest := max(e.rest, estimateRestShare*kept.Took)
	last.outdated = !holds && time.Since(kept.CountedAt.Add(kept.Took)) < rest
	return last, holds, nil
}

// failure returns why the last count of a stream failed, for a moment after it.
func (e *streamEstimates) failure(key streamKey) (estimateFailure, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	maps.DeleteFunc(e.failed, func(_ streamKey, f estimateFailure) bool { return time.Since(f.at) >= e.rest })
	f, ok := e.failed[key]
	return f, ok
}

// count returns the count of the stream that is going on, or starts one.
func (e *streamEstimates) count(held platstore.StreamEstimateStore, projectID, stream string) *estimateCount {
	key := streamKey{projectID, stream}
	e.mu.Lock()
	defer e.mu.Unlock()
	if c, ok := e.counts[key]; ok {
		return c
	}
	c := &estimateCount{done: make(chan struct{})}
	e.counts[key] = c
	e.start(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, estimateCountLimit)
		defer cancel()
		select {
		case <-ctx.Done():
			c.err = context.Cause(ctx)
		case e.slots <- struct{}{}:
			ctx, end := observe.Transaction(ctx, "background.task", "estimate")
			observe.TagTransaction(ctx, "project_id", projectID)
			c.err = observe.Contain(ctx, "estimate", func() error { return e.countNow(ctx, held, projectID, stream, c) })
			if c.err != nil && ctx.Err() != nil {
				c.err = fmt.Errorf("estimate: the count was ended: %w", context.Cause(ctx))
			}
			end(c.err)
			<-e.slots
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.counts, key)
		if c.err != nil {
			e.failed[key] = estimateFailure{at: time.Now(), err: c.err}
		}
		close(c.done)
	})
	return c
}

// countNow counts the stream and keeps the counts. The basis is read first: a
// change during the count is one the basis does not hold.
func (e *streamEstimates) countNow(ctx context.Context, held platstore.StreamEstimateStore, projectID, stream string, c *estimateCount) error {
	began := time.Now()
	proj, err := e.o.server.ContentStore.GetProject(ctx, projectID)
	if err != nil {
		return fmt.Errorf("estimate: read the project: %w", err)
	}
	if c.basis, err = e.basis(ctx, held, proj, stream); err != nil {
		return fmt.Errorf("estimate: %w", err)
	}
	// Read again, now that a change of the project moves the basis.
	if proj, err = e.o.server.ContentStore.GetProject(ctx, projectID); err != nil {
		return fmt.Errorf("estimate: read the project: %w", err)
	}
	est, err := e.o.countEstimate(ctx, proj, stream)
	if err != nil {
		return err
	}
	c.basis.Unread = c.basis.Unread || est.Unread != nil
	// As the store returns it, so that each request gets the same time.
	at := began.UTC().Truncate(time.Microsecond)
	c.counted = countedEstimate{ConvergenceEstimate: est, at: at}

	kept := platstore.StreamEstimate{ProjectID: projectID, Stream: stream, CountedAt: at, Took: time.Since(began)}
	if kept.Basis, err = json.Marshal(c.basis); err != nil {
		return fmt.Errorf("estimate: encode the basis: %w", err)
	}
	if kept.Counts, err = json.Marshal(est); err != nil {
		return fmt.Errorf("estimate: encode the counts: %w", err)
	}
	if err := held.PutStreamEstimate(ctx, kept); err != nil {
		slog.WarnContext(ctx, "estimate: the counts were not kept, so the next request counts again",
			"project", projectID, "stream", stream, "error", err)
	}
	return nil
}

// basis reads what a count of the stream would be counted from now.
func (e *streamEstimates) basis(ctx context.Context, held platstore.StreamEstimateStore, proj *platstore.Project, stream string) (b estimateBasis, err error) {
	if b.estimateRules, err = e.rules(ctx, proj, stream); err != nil {
		return b, err
	}
	if b.Content, err = held.MarkStreamContent(ctx, proj.ID, stream); err != nil {
		return b, err
	}
	stores := e.o.estimateStores(ctx, proj)
	b.Unread = stores.unread != nil
	if stores.memory == nil {
		return b, nil
	}
	marked, ok := stores.memory.(markedMemory)
	if !ok {
		return b, fmt.Errorf("content memory %T cannot tell whether it changed", stores.memory)
	}
	b.Memory, err = marked.Mark(ctx)
	return b, err
}

// holds reports whether a count of the stream would be counted from basis now.
func (e *streamEstimates) holds(ctx context.Context, held platstore.StreamEstimateStore, proj *platstore.Project, stream string, basis estimateBasis) (bool, error) {
	if basis.Unread {
		return false, nil
	}
	now, err := e.rules(ctx, proj, stream)
	if err != nil || now != basis.estimateRules {
		return false, err
	}
	stores := e.o.estimateStores(ctx, proj)
	marked, _ := stores.memory.(markedMemory)
	if stores.unread != nil || (marked == nil) != (basis.Memory == "") {
		return false, nil
	}
	if marked != nil {
		if holds, err := marked.Holds(ctx, basis.Memory); err != nil || !holds {
			return false, err
		}
	}
	return held.StreamContentHolds(ctx, proj.ID, stream, basis.Content)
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
