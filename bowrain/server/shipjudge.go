package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/core/model"
	coreobserve "github.com/neokapi/neokapi/core/observe"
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
	// shipJudgeRefresh is how many pairs without an earlier verdict a pass
	// judges before it refreshes the statistics of the database.
	shipJudgeRefresh = 3 * shipJudgePage
	// shipJudgeAfterEdit is how long after a change a pass records what the
	// stream's voice scores add up to. The changes made meanwhile are in it.
	shipJudgeAfterEdit = 5 * time.Minute
)

// shipStats reads a project's coverage on a stream and derives its ship states
// (applyShipStates), judging what changed since the last pass when that is
// little enough to wait for. The rest it leaves to the background pass.
func (s *Server) shipStats(ctx context.Context, proj *store.Project, stream, wsID string) (*store.TranslationDashboardStats, error) {
	countCtx, span := shipSpan(ctx, "count texts")
	stats, err := editorGetDashboardStats(countCtx, s.ContentStore, proj, stream)
	if stats != nil {
		span.SetAttr("texts", strconv.Itoa(stats.TotalBlocks))
		span.SetAttr("files", strconv.Itoa(len(stats.ItemStats)))
	}
	span.End(err)
	if err != nil {
		return nil, err
	}
	locales := ratedLocales(stats)
	gateCtx, span := shipSpan(ctx, "read rules")
	gate, err := s.resolveTermGate(gateCtx, proj, stream, wsID, localeIDs(locales))
	span.SetAttr("languages", strconv.Itoa(len(locales)))
	span.End(err)
	if err != nil {
		return nil, err
	}
	budget := math.MaxInt
	if s.shipJudge != nil {
		budget = shipJudgeInline
	}
	stateCtx, span := shipSpan(ctx, "derive states")
	pass, err := applyShipStates(stateCtx, s.ContentStore, proj.ID, stream, gate, stats, budget)
	span.SetAttr("judged", strconv.Itoa(pass.judged))
	span.SetAttr("waiting", strconv.Itoa(pass.waiting))
	span.End(err)
	if err != nil {
		return nil, err
	}
	switch {
	case s.shipJudge == nil:
	case pass.waiting > 0:
		s.shipJudge.want(proj.ID, runStream(stream), locales)
	case pass.judged > 0:
		s.shipJudge.later(proj.ID, runStream(stream), shipJudgeAfterEdit)
	}
	return stats, nil
}

// shipSpan traces one step of reading a stream's coverage and ship states. A
// trace leaves the workspace, so a span holds the step and counts, and no text,
// name or id.
func shipSpan(ctx context.Context, step string) (context.Context, coreobserve.Span) {
	return coreobserve.Start(ctx, "ship.stats", "ship stats: "+step)
}

// shipPass says what deriving a stream's ship states did about the pairs that
// waited to be judged: how many it judged, and how many it left.
type shipPass struct{ judged, waiting int }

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
func deriveShipGate(ctx context.Context, cs store.ContentStore, projectID, stream string, gate *termGate, locales []string, collByItem map[string]string, budget int) (rollup store.ShipGateRollup, judged int, err error) {
	vs, keepsVerdicts := store.ShipVerdicts(cs)
	if !keepsVerdicts {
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
			return rollup, judged, fmt.Errorf("load blocks for ship-state checks: %w", err)
		}
		return rollup, judged, nil
	}

	q := shipGateQuery(projectID, stream, gate, locales)
	rollup, err = tracedRollup(ctx, vs, q)
	if err != nil {
		return rollup, judged, fmt.Errorf("roll up ship-gate verdicts: %w", err)
	}
	if waiting := rollup.Pending(); waiting == 0 || waiting > budget {
		return rollup, judged, nil
	}
	if judged, err = judgeWaiting(ctx, cs, vs, q, gate); err != nil {
		return rollup, judged, err
	}
	if rollup, err = tracedRollup(ctx, vs, q); err != nil {
		return rollup, judged, fmt.Errorf("roll up ship-gate verdicts: %w", err)
	}
	return rollup, judged, nil
}

// judgeWaiting judges every pair that waits, a page at a time, and counts them.
func judgeWaiting(ctx context.Context, cs store.ContentStore, vs store.ShipVerdictStore, q store.ShipGateQuery, gate *termGate) (judged int, err error) {
	ctx, span := shipSpan(ctx, "judge")
	defer func() {
		span.SetAttr("judged", strconv.Itoa(judged))
		span.End(err)
	}()
	var after store.ShipGateRef
	for {
		page, err := judgeShipGatePage(ctx, cs, vs, q, gate, after)
		if err != nil {
			return judged, err
		}
		if page.done {
			return judged, nil
		}
		judged += page.stored
		after = page.last
	}
}

func tracedRollup(ctx context.Context, vs store.ShipVerdictStore, q store.ShipGateQuery) (store.ShipGateRollup, error) {
	ctx, span := shipSpan(ctx, "tally verdicts")
	rollup, err := vs.ShipGateRollup(ctx, q)
	span.End(err)
	return rollup, err
}

// shipGateQuery asks for the verdicts judged under gate, each collection's
// under the rules in force there.
func shipGateQuery(projectID, stream string, gate *termGate, locales []string) store.ShipGateQuery {
	return store.ShipGateQuery{
		ProjectID: projectID, Stream: stream, Locales: locales,
		Gate: gate.fingerprint("", locales), CollectionGates: gate.collectionFingerprints(locales),
	}
}

// verdictsHeld asks for the verdicts that hold for a stream's translations now, the
// ones shipStats counts, and returns the gate they are judged under. After a change
// of the rules it has the translations judged first. sourceOnly are the collections with no target language. Nil is none: the
// store keeps no verdicts, or nothing is translated.
func (s *Server) verdictsHeld(ctx context.Context, proj *store.Project, stream string, sourceOnly []string) (*store.ShipGateQuery, *termGate, error) {
	vs, ok := store.ShipVerdicts(s.ContentStore)
	if !ok {
		return nil, nil, nil
	}
	languages := make([]string, len(proj.TargetLanguages))
	for i, l := range proj.TargetLanguages {
		languages[i] = string(l)
	}
	locales, err := vs.RatedLanguages(ctx, proj.ID, stream, languages, sourceOnly)
	if err != nil || len(locales) == 0 {
		return nil, nil, err
	}
	gate, err := s.resolveTermGate(ctx, proj, stream, proj.WorkspaceID, localeIDs(locales))
	if err != nil {
		return nil, nil, err
	}
	q := shipGateQuery(proj.ID, stream, gate, locales)
	if err := s.judgeUnderRules(ctx, q, gate); err != nil {
		return nil, nil, err
	}
	return &q, gate, nil
}

// judgeUnderRules has a stream judged when the rules in force are not the ones its
// verdicts were last seen complete under. A write judges the translations it changes
// (shipInputsChanged), but a rule changes in another place and leaves every verdict
// out of date. Like shipStats it judges a few before it answers and leaves many to
// the background pass. The rules are the same at almost every read, which then costs
// a comparison.
func (s *Server) judgeUnderRules(ctx context.Context, q store.ShipGateQuery, gate *termGate) error {
	at := shipStream{q.ProjectID, runStream(q.Stream)}
	rules := fmt.Sprint(q.Gate, q.CollectionGates, q.Locales)
	if seen, ok := s.rulesJudged.Load(at); ok && seen == rules {
		return nil
	}
	budget := math.MaxInt
	if s.shipJudge != nil {
		budget = shipJudgeInline
	}
	rollup, _, err := deriveShipGate(ctx, s.ContentStore, q.ProjectID, q.Stream, gate, q.Locales, nil, budget)
	if err != nil {
		return err
	}
	if rollup.Pending() > budget {
		s.shipJudge.want(q.ProjectID, runStream(q.Stream), q.Locales)
		return nil
	}
	s.rulesJudged.Store(at, rules)
	return nil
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
	voice, score := g.voice(b.Block, b.ItemName, loc)
	failing, sameText := blockFailure(ctx, b.Block, loc, g.keptTexts(loc))
	v := store.ShipGateVerdict{
		BlockID: b.Block.ID, Locale: l,
		Fails:    failing || terms == store.TermComplianceViolation,
		SameText: sameText && terms != store.TermComplianceViolation,
		Checks:   shipGateAlgorithm,
		Terms:    terms,
		Voice:    voice,
	}
	if voice == store.VoiceCompliancePassing || voice == store.VoiceComplianceBelowBar {
		v.VoiceScore = store.VoiceTallyOf(score)
	}
	return v
}

// shipGatePage is what judging one page of pairs did.
type shipGatePage struct {
	// last is the last pair of the page, where the next one goes on. done says
	// there was none after the last.
	last store.ShipGateRef
	done bool
	// stored is how many verdicts the page recorded.
	stored int
	// due counts its pairs by what made them due.
	due shipJudgeDue
}

// shipJudgeDue counts pairs by what made them due to be judged.
type shipJudgeDue map[store.ShipGateDue]int

// shipGateDueChecks is a pair whose last verdict another revision of the checks
// made. The store reports it as due for the rules, because the revision is a part
// of their fingerprint.
const shipGateDueChecks store.ShipGateDue = "checks"

func (d shipJudgeDue) note(st store.ShipGateStale) {
	if st.Due == store.ShipGateDueRules && st.LastChecks != shipGateAlgorithm {
		d[shipGateDueChecks]++
		return
	}
	d[st.Due]++
}

func (d shipJudgeDue) add(o shipJudgeDue) {
	for due, n := range o {
		d[due] += n
	}
}

// most is what made most of the pairs due, "none" for no pairs.
func (d shipJudgeDue) most() string {
	most := store.ShipGateDue("none")
	for _, due := range slices.Sorted(maps.Keys(d)) {
		if d[due] > d[most] {
			most = due
		}
	}
	return string(most)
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
	due := shipJudgeDue{}
	for _, st := range stale {
		due.note(st)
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
	return shipGatePage{last: stale[len(stale)-1].ShipGateRef, stored: stored, due: due}, nil
}

// shipJudge judges in the background what a request leaves: a project whose
// terms or voice changed, a large push, or the first pass after an upgrade
// that judges something new. It takes one stream at a time, a slice each, so a
// large project does not keep the others waiting and the database serves one
// pass. Every verdict it stores is counted at once, and it goes on from there
// after a restart: what is judged is no longer listed.
//
// A pass that ends records what the stream's voice scores add up to
// (recordVoiceDay). For what a request judged itself, a pass is asked for some
// minutes later, which finds nothing to judge and records them.
//
// Every server task runs one. An advisory lock per stream keeps two of them
// from judging the same content.
type shipJudge struct {
	s  *Server
	db *sql.DB

	mu    sync.Mutex
	queue []*shipJudgeWork
	// waits are the streams whose pass starts at a set time. A stream is in
	// queue or in waits, and never in both.
	waits []*shipJudgeWork
	// asked are the streams a pass was asked for because nothing had recorded
	// their voice scores (first).
	asked map[shipStream]bool

	kick chan struct{}
	stop chan struct{}
	done chan struct{}
	once sync.Once
}

// shipStream names a stream of a project.
type shipStream struct{ projectID, stream string }

// shipJudgeWork is one stream waiting for the pass.
type shipJudgeWork struct {
	shipStream
	// locales are the languages to judge, nil for a pass that reads them when
	// it starts.
	locales []string
	// due is when a pass in waits starts.
	due time.Time
	// after is where the next slice goes on, and round how many verdicts were
	// stored since the listing last started from the beginning.
	after store.ShipGateRef
	round int
	// stored, of, why and since describe the whole pass, for its log line. of is
	// how many translations the stream has.
	stored, of int
	why        shipJudgeDue
	since      time.Time
	// unjudged is how many pairs without an earlier verdict the pass judged,
	// and refreshed whether it refreshed the statistics of the database.
	unjudged  int
	refreshed bool
}

// startShipJudge starts the pass over the server's PostgreSQL database.
func (s *Server) startShipJudge(db *sql.DB) *shipJudge {
	j := &shipJudge{s: s, db: db, kick: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
	go j.loop()
	return j
}

// note adds the reasons of a slice to those of the pass, and counts the
// translations of the stream when the pass judged any.
func (w *shipJudgeWork) note(ctx context.Context, vs store.ShipVerdictStore, q store.ShipGateQuery, why shipJudgeDue) {
	if w.why == nil {
		w.why = shipJudgeDue{}
	}
	w.why.add(why)
	if w.stored == 0 {
		return
	}
	rollup, err := vs.ShipGateRollup(ctx, q)
	if err != nil {
		slog.WarnContext(ctx, "ship judge: the translations were not counted", "project", w.projectID, "stream", w.stream, "error", err)
		return
	}
	w.of = rollup.Pairs()
	observe.CountOnTransaction(ctx, "translations", w.of)
}

// workOn is the work on a stream among works, removed from them, or nil.
func workOn(works *[]*shipJudgeWork, stream shipStream) *shipJudgeWork {
	i := slices.IndexFunc(*works, func(w *shipJudgeWork) bool { return w.shipStream == stream })
	if i < 0 {
		return nil
	}
	w := (*works)[i]
	*works = slices.Delete(*works, i, i+1)
	return w
}

// wake has the loop look at the queue again.
func (j *shipJudge) wake() {
	select {
	case j.kick <- struct{}{}:
	default:
	}
}

// want asks for a pass over a stream. A stream already waiting keeps its place.
func (j *shipJudge) want(projectID, stream string, locales []string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	at := shipStream{projectID, stream}
	if i := slices.IndexFunc(j.queue, func(w *shipJudgeWork) bool { return w.shipStream == at }); i >= 0 {
		j.queue[i].locales = locales
		return
	}
	w := workOn(&j.waits, at)
	if w == nil {
		w = &shipJudgeWork{shipStream: at}
	}
	w.locales = locales
	j.queue = append(j.queue, w)
	j.wake()
}

// later asks for a pass over a stream in a while. A stream that has a pass
// coming keeps that one.
func (j *shipJudge) later(projectID, stream string, in time.Duration) {
	j.putBack(&shipJudgeWork{shipStream: shipStream{projectID, stream}}, in)
}

// first asks, once in the life of the server, for a pass over a stream nobody
// has recorded voice scores of: a list of projects shows them, and a project
// that is neither opened nor changed would never have any.
func (j *shipJudge) first(projectID, stream string) {
	at := shipStream{projectID, stream}
	j.mu.Lock()
	asked := j.asked[at]
	if j.asked == nil {
		j.asked = map[shipStream]bool{}
	}
	j.asked[at] = true
	j.mu.Unlock()
	if !asked {
		j.later(projectID, stream, 0)
	}
}

// putBack has w go on in a while, or in the pass the stream has coming.
func (j *shipJudge) putBack(w *shipJudgeWork, in time.Duration) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, coming := range slices.Concat(j.queue, j.waits) {
		if coming.shipStream == w.shipStream {
			coming.stored += w.stored
			return
		}
	}
	w.due = time.Now().Add(in)
	j.waits = append(j.waits, w)
	j.wake()
}

// next is the stream whose turn it is. When there is none, in is how long until
// one is due, 0 for none.
func (j *shipJudge) next() (w *shipJudgeWork, in time.Duration) {
	j.mu.Lock()
	defer j.mu.Unlock()
	now := time.Now()
	for _, w := range slices.Clone(j.waits) {
		left := w.due.Sub(now)
		switch {
		case left <= 0:
			j.queue = append(j.queue, workOn(&j.waits, w.shipStream))
		case in == 0 || left < in:
			in = left
		}
	}
	if len(j.queue) == 0 {
		return nil, in
	}
	w = j.queue[0]
	j.queue = j.queue[1:]
	return w, 0
}

// again puts a stream whose slice ended back at the end of the queue.
func (j *shipJudge) again(w *shipJudgeWork) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if asked := workOn(&j.queue, w.shipStream); asked != nil {
		// Asked for again meanwhile, perhaps for other languages.
		w.locales = asked.locales
	}
	workOn(&j.waits, w.shipStream)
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
		w, in := j.next()
		if w == nil {
			var due <-chan time.Time
			if in > 0 {
				due = time.After(in)
			}
			select {
			case <-j.stop:
				return
			case <-j.kick:
			case <-due:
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
	if w.since.IsZero() {
		w.since = time.Now()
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
		// Another server task judges this stream. It announces and records what
		// it finds, and may have nothing left to find of what this one stored.
		j.putBack(w, shipJudgeSlice)
		return false, nil
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext($1))`, lock)
	}()

	// One transaction for each slice, and in it a span for each page read. It
	// holds numbers and the reason, no id and no name of what it judges.
	judged, why := 0, shipJudgeDue{}
	ctx, end := observe.Transaction(ctx, "background.task", "ship judge")
	defer func() {
		observe.TagTransaction(ctx, "reason", why.most())
		observe.CountOnTransaction(ctx, "judged", judged)
		for due, n := range why {
			observe.CountOnTransaction(ctx, "due_"+string(due), n)
		}
		end(err)
	}()

	proj, err := j.s.ContentStore.GetProject(ctx, w.projectID)
	if errors.Is(err, sql.ErrNoRows) {
		// Deleted while the pass waited.
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the project: %w", err)
	}
	if w.locales == nil {
		stats, err := editorGetDashboardStats(ctx, j.s.ContentStore, proj, w.stream)
		if err != nil {
			return false, fmt.Errorf("read the languages: %w", err)
		}
		w.locales = ratedLocales(stats)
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
		judged += page.stored
		why.add(page.due)
		w.stored += page.stored
		w.round += page.stored
		w.after = page.last
		j.refreshStatistics(ctx, w, page.due[store.ShipGateDueNew])
		if !page.done {
			continue
		}
		if w.round == 0 {
			w.note(ctx, vs, q, why)
			j.finish(ctx, proj, w, q, gate)
			return false, nil
		}
		w.after, w.round = store.ShipGateRef{}, 0
	}
	w.note(ctx, vs, q, why)
	// What the slice judged is counted by the next read of the dashboard.
	j.s.keptDashboards.drop(dashboardKey{proj.WorkspaceID, proj.ID, w.stream})
	return true, nil
}

// refreshStatistics takes the statistics of the database anew, once in a pass,
// when the pass has judged shipJudgeRefresh pairs without an earlier verdict. A
// project nothing has judged has no row in the table of verdicts, and the
// database plans the listing of each page for an empty table until it has new
// statistics. judged is how many such pairs the last page had.
func (j *shipJudge) refreshStatistics(ctx context.Context, w *shipJudgeWork, judged int) {
	w.unjudged += judged
	if w.refreshed || w.unjudged < shipJudgeRefresh {
		return
	}
	w.refreshed = true
	st, ok := store.Capability[store.StatisticsStore](j.s.ContentStore)
	if !ok {
		return
	}
	if err := st.RefreshStatistics(ctx, w.projectID); err != nil {
		slog.WarnContext(ctx, "ship judge: the statistics of the database were not refreshed", "project", w.projectID, "error", err)
	}
}

// finish announces the gates a pass that judged something has changed. The
// write that caused the pass left them unannounced, because their result was
// not known. It records what the voice scores add up to, whatever it judged.
func (j *shipJudge) finish(ctx context.Context, proj *store.Project, w *shipJudgeWork, q store.ShipGateQuery, gate *termGate) {
	if w.stored > 0 {
		j.s.keptDashboards.drop(dashboardKey{proj.WorkspaceID, proj.ID, w.stream})
		j.s.announceShipGatesForProject(ctx, proj.ID, w.stream)
		slog.InfoContext(ctx, "ship judge: judged translations",
			"project", w.projectID, "stream", w.stream, "count", w.stored, "of", w.of, "due", w.why, "took", time.Since(w.since).Round(time.Millisecond))
	}
	j.s.refreshShipFeed(ctx, proj, w.stream)
	j.s.recordVoiceDay(ctx, q, gate)
}
