package server

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

const (
	// shipJudgeInline is the most pairs a request judges before it answers: an
	// edit, a review or a small push. More than that wait for the background
	// pass, and the request counts them as not checked yet.
	shipJudgeInline = 1000
	// shipJudgePage is how many pairs a pass reads, judges and stores at a time.
	shipJudgePage = 1000
	// shipJudgeSlice is how long the background pass stays with one stream
	// before the next one waiting has its turn.
	shipJudgeSlice = 30 * time.Second
)

// shipStats reads a project's coverage on a stream and derives its ship states
// (applyShipStates), judging what changed since the last pass when that is
// little enough to wait for. The rest it leaves to the background pass.
func (s *Server) shipStats(ctx context.Context, proj *store.Project, stream, wsID string) (*store.TranslationDashboardStats, error) {
	stats, err := editorGetDashboardStats(ctx, s.ContentStore, proj, stream)
	if err != nil {
		return nil, err
	}
	locales := ratedLocales(stats)
	gate, err := s.resolveTermGate(ctx, proj, stream, wsID, localeIDs(locales))
	if err != nil {
		return nil, err
	}
	budget := math.MaxInt
	if s.shipJudge != nil {
		budget = shipJudgeInline
	}
	waiting, err := applyShipStates(ctx, s.ContentStore, proj.ID, stream, gate, stats, budget)
	if err != nil {
		return nil, err
	}
	if waiting > 0 && s.shipJudge != nil {
		s.shipJudge.want(proj.ID, runStream(stream), locales)
	}
	return stats, nil
}

// deriveShipGate produces the per-(collection, locale) ship-gate tallies the
// dashboard reports, judging as few blocks as it can.
//
// Where the content store keeps verdicts, the counting happens in the database
// and only the pairs whose stored verdict no longer matches the content or the
// governance are judged: none, over a project nothing has touched. When more
// than budget wait, none is judged here and the tallies count them as not
// judged. Where the store keeps no verdicts, every translated pair is judged,
// walking the corpus a batch at a time so peak memory is the batch rather than
// the project.
func deriveShipGate(ctx context.Context, cs store.ContentStore, projectID, stream string, gate *termGate, locales []string, collByItem map[string]string, budget int) (store.ShipGateRollup, error) {
	vs, keepsVerdicts := store.ShipVerdicts(cs)
	if !keepsVerdicts {
		var rollup store.ShipGateRollup
		err := store.EachBlockBatch(ctx, cs, store.BlockQuery{ProjectID: projectID, Stream: stream}, store.DefaultBlockBatch,
			func(batch []*venue.StoredBlock) error {
				for _, b := range batch {
					if b.Block == nil || !b.Block.Translatable {
						continue
					}
					for _, l := range locales {
						if _, ok := b.Block.TargetEdition(model.LocaleID(l)); ok {
							rollup.Count(collByItem[b.ItemName], l, gate.judge(ctx, b, l))
						}
					}
				}
				return nil
			})
		if err != nil {
			return rollup, fmt.Errorf("load blocks for ship-state checks: %w", err)
		}
		return rollup, nil
	}

	q := shipGateQuery(projectID, stream, gate, locales)
	rollup, err := vs.ShipGateRollup(ctx, q)
	if err != nil {
		return rollup, fmt.Errorf("roll up ship-gate verdicts: %w", err)
	}
	if waiting := rollup.Pending(); waiting == 0 || waiting > budget {
		return rollup, nil
	}
	var after store.ShipGateRef
	for {
		page, err := judgeShipGatePage(ctx, cs, vs, q, gate, after)
		if err != nil {
			return rollup, err
		}
		if page.done {
			break
		}
		after = page.last
	}
	if rollup, err = vs.ShipGateRollup(ctx, q); err != nil {
		return rollup, fmt.Errorf("roll up ship-gate verdicts: %w", err)
	}
	return rollup, nil
}

// shipGateQuery asks for the verdicts judged under gate, each collection's
// under the rules in force there.
func shipGateQuery(projectID, stream string, gate *termGate, locales []string) store.ShipGateQuery {
	return store.ShipGateQuery{
		ProjectID: projectID, Stream: stream, Locales: locales,
		Gate: gate.fingerprint("", locales), CollectionGates: gate.collectionFingerprints(locales),
	}
}

// ratedLocales are the locales the pass judges: every one with a translated
// block, sorted, because they take part in the gate's fingerprint.
func ratedLocales(stats *store.TranslationDashboardStats) []string {
	var out []string
	note := func(ls store.LocaleTranslationStats) {
		if ls.TranslatedBlocks > 0 && !slices.Contains(out, ls.Locale) {
			out = append(out, ls.Locale)
		}
	}
	for _, ls := range stats.LocaleStats {
		note(ls)
	}
	for _, coll := range stats.CollectionStats {
		for _, ls := range coll.Locales {
			note(ls)
		}
	}
	slices.Sort(out)
	return out
}

// judge holds one block's translation to every dimension governing its place.
// It fails the ship gate when its rule-based checks flag an error-severity
// finding OR it violates the terminology in force, and the two are treated
// identically for both FailingChecks and the compliance rate. A terminology
// verdict that is unchecked or not governed fails nothing, and the voice never
// does: the rollup counts each in its own state.
func (g *termGate) judge(ctx context.Context, b *venue.StoredBlock, l string) store.ShipGateVerdict {
	loc := model.LocaleID(l)
	terms := g.compliance(ctx, b.Block, b.ItemName, loc)
	voice, _ := g.voice(b.Block, b.ItemName, loc)
	return store.ShipGateVerdict{
		BlockID: b.Block.ID, Locale: l,
		Fails: blockFailsChecks(ctx, b.Block, loc) || terms == store.TermComplianceViolation,
		Terms: terms,
		Voice: voice,
	}
}

// shipGatePage is what judging one page of pairs did.
type shipGatePage struct {
	// last is the last pair of the page, where the next one goes on. done says
	// there was none after the last.
	last store.ShipGateRef
	done bool
	// stored is how many verdicts the page recorded.
	stored int
}

// judgeShipGatePage judges the next shipJudgePage pairs after a pair and stores
// their verdicts. A page is recorded before the next is read, so a pass that is
// stopped leaves behind what it finished, and the page is what peak memory
// costs.
func judgeShipGatePage(ctx context.Context, cs store.ContentStore, vs store.ShipVerdictStore, q store.ShipGateQuery, gate *termGate, after store.ShipGateRef) (shipGatePage, error) {
	stale, err := vs.StaleShipGate(ctx, q, after, shipJudgePage)
	if err != nil {
		return shipGatePage{}, err
	}
	if len(stale) == 0 {
		return shipGatePage{last: after, done: true}, nil
	}
	// A block's locales stay together, so each block is read once.
	var ids []string
	for _, st := range stale {
		if len(ids) == 0 || ids[len(ids)-1] != st.BlockID {
			ids = append(ids, st.BlockID)
		}
	}
	blocks, err := cs.GetBlocks(ctx, store.BlockQuery{ProjectID: q.ProjectID, Stream: q.Stream, IDs: ids})
	if err != nil {
		return shipGatePage{}, fmt.Errorf("load blocks for ship-state checks: %w", err)
	}
	byID := make(map[string]*venue.StoredBlock, len(blocks))
	for _, b := range blocks {
		if b != nil && b.Block != nil {
			byID[b.Block.ID] = b
		}
	}
	verdicts := make([]store.ShipGateVerdict, 0, len(stale))
	for _, st := range stale {
		// A block the listing named and the read did not return was deleted
		// between the two. It has nothing to judge.
		b := byID[st.BlockID]
		if b == nil {
			continue
		}
		v := gate.judge(ctx, b, st.Locale)
		v.Basis, v.Gate = st.Basis, q.GateFor(gate.collectionOf(b.ItemName))
		verdicts = append(verdicts, v)
	}
	// A check that was cut short counts as failing, so a cancelled pass stores
	// nothing of its page.
	if err := ctx.Err(); err != nil {
		return shipGatePage{}, err
	}
	stored, err := vs.PutShipGateVerdicts(ctx, q.ProjectID, q.Stream, verdicts)
	if err != nil {
		return shipGatePage{}, fmt.Errorf("store ship-gate verdicts: %w", err)
	}
	return shipGatePage{last: stale[len(stale)-1].ShipGateRef, stored: stored}, nil
}

// shipJudge judges in the background what a request leaves: a project whose
// terms or voice changed, a large push, or the first pass after an upgrade
// that judges something new. It takes one stream at a time, a slice each, so a
// large project does not keep the others waiting and the database serves one
// pass. Every verdict it stores is counted at once, and it goes on from there
// after a restart: what is judged is no longer listed.
//
// Every server task runs one. An advisory lock per stream keeps two of them
// from judging the same content.
type shipJudge struct {
	s  *Server
	db *sql.DB

	mu    sync.Mutex
	queue []*shipJudgeWork

	kick chan struct{}
	stop chan struct{}
	done chan struct{}
	once sync.Once
}

// shipJudgeWork is one stream waiting for the pass.
type shipJudgeWork struct {
	projectID, stream string
	locales           []string
	// after is where the next slice goes on, and round how many verdicts were
	// stored since the listing last started from the beginning.
	after store.ShipGateRef
	round int
	// stored and since describe the whole pass, for its log line.
	stored int
	since  time.Time
}

// startShipJudge starts the pass over the server's PostgreSQL database.
func (s *Server) startShipJudge(db *sql.DB) *shipJudge {
	j := &shipJudge{s: s, db: db, kick: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
	go j.loop()
	return j
}

// want asks for a pass over a stream. A stream already waiting keeps its place.
func (j *shipJudge) want(projectID, stream string, locales []string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	i := slices.IndexFunc(j.queue, func(w *shipJudgeWork) bool { return w.projectID == projectID && w.stream == stream })
	if i >= 0 {
		j.queue[i].locales = locales
		return
	}
	j.queue = append(j.queue, &shipJudgeWork{projectID: projectID, stream: stream, locales: locales, since: time.Now()})
	select {
	case j.kick <- struct{}{}:
	default:
	}
}

func (j *shipJudge) next() *shipJudgeWork {
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.queue) == 0 {
		return nil
	}
	w := j.queue[0]
	j.queue = j.queue[1:]
	return w
}

// again puts a stream whose slice ended back at the end of the queue.
func (j *shipJudge) again(w *shipJudgeWork) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if i := slices.IndexFunc(j.queue, func(o *shipJudgeWork) bool { return o.projectID == w.projectID && o.stream == w.stream }); i >= 0 {
		// Asked for again meanwhile, perhaps for other languages.
		w.locales = j.queue[i].locales
		j.queue = slices.Delete(j.queue, i, i+1)
	}
	j.queue = append(j.queue, w)
}

func (j *shipJudge) loop() {
	defer close(j.done)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-j.stop
		cancel()
	}()
	for {
		w := j.next()
		if w == nil {
			select {
			case <-j.stop:
				return
			case <-j.kick:
			}
			continue
		}
		more := false
		err := observe.Contain(ctx, "ship judge", func() error {
			var err error
			more, err = j.slice(ctx, w)
			return err
		})
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			slog.WarnContext(ctx, "ship judge: the pass stopped, and the next read or push of the project starts it again",
				"project", w.projectID, "stream", w.stream, "stored", w.stored, "error", err)
		case more:
			j.again(w)
		case w.stored > 0:
			slog.InfoContext(ctx, "ship judge: judged translations",
				"project", w.projectID, "stream", w.stream, "count", w.stored, "took", time.Since(w.since).Round(time.Millisecond))
		}
	}
}

// Close stops the pass and waits for a running page to stop.
func (j *shipJudge) Close() {
	j.once.Do(func() {
		close(j.stop)
		<-j.done
	})
}

// slice judges a stream for up to shipJudgeSlice and reports whether something
// is left. It reads the rules anew, so a pass goes on under the ones in force.
//
// The listing starts from the beginning again when it reaches the end, because
// content changes while the pass runs. The pass is over when a listing from the
// beginning finds nothing, or when a whole round stored nothing.
func (j *shipJudge) slice(ctx context.Context, w *shipJudgeWork) (more bool, err error) {
	vs, ok := store.ShipVerdicts(j.s.ContentStore)
	if !ok {
		return false, nil
	}
	conn, err := j.db.Conn(ctx)
	if err != nil {
		return false, fmt.Errorf("connect: %w", err)
	}
	defer conn.Close()
	lock := "bowrain_ship_judge:" + w.projectID + ":" + w.stream
	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtext($1))`, lock).Scan(&locked); err != nil {
		return false, fmt.Errorf("lock: %w", err)
	}
	if !locked {
		// Another server task judges this stream, and announces it.
		return false, nil
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, lock)
	}()

	proj, err := j.s.ContentStore.GetProject(ctx, w.projectID)
	if err != nil {
		return false, fmt.Errorf("read the project: %w", err)
	}
	gate, err := j.s.resolveTermGate(ctx, proj, w.stream, proj.WorkspaceID, localeIDs(w.locales))
	if err != nil {
		return false, err
	}
	q := shipGateQuery(proj.ID, w.stream, gate, w.locales)
	for until := time.Now().Add(shipJudgeSlice); time.Now().Before(until); {
		page, err := judgeShipGatePage(ctx, j.s.ContentStore, vs, q, gate, w.after)
		if err != nil {
			return false, err
		}
		w.stored += page.stored
		w.round += page.stored
		w.after = page.last
		if !page.done {
			continue
		}
		if w.round == 0 {
			j.finish(ctx, proj, w)
			return false, nil
		}
		w.after, w.round = store.ShipGateRef{}, 0
	}
	// What the slice judged is counted by the next read of the dashboard.
	j.s.invalidateDashboardCache(proj.WorkspaceID, proj.ID)
	return true, nil
}

// finish announces the gates a pass that judged something has changed. The
// write that caused the pass left them unannounced, because their result was
// not known.
func (j *shipJudge) finish(ctx context.Context, proj *store.Project, w *shipJudgeWork) {
	if w.stored > 0 {
		j.s.invalidateDashboardCache(proj.WorkspaceID, proj.ID)
		j.s.announceShipGatesForProject(ctx, proj.ID, w.stream)
	}
	j.s.refreshShipFeed(ctx, proj, w.stream)
}
