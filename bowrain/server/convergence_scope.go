package server

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// What a view derives (#4398). A view of a stream settles, derives and checks
// the items its needs-work rows name, in the languages they name, and drafts
// those alone. It derives the whole stream instead when:
//
//   - a row names every item (a forge ingest, the deploy's seed);
//   - the stream has more rows than maxScopeRows;
//   - the stream has no rows at all (a converge-now with nothing marked);
//     a row that names a language the project no longer targets does not
//     count, and the view clears it;
//   - the project targets a language no whole-stream derive has answered
//     for (hasUncoveredLanguage);
//   - no view of the stream has derived the whole of it for fullPassEvery.
//     This is the slow safety net for work no mark names: a lost mark, or a
//     change that marks nothing.

// How a view settles the set. A view that ends deletes the rows its last
// derive found current. An item
// and language still owed keeps its row, read, so the next view of the
// stream derives it again; a whole-stream derive writes a row for each item
// and language it found owed (bstore.RecordOwedWork). Owed work it cannot
// name by item, or more of it than maxScopeRows, keeps a row that names
// every item, so the stream's views stay whole until it converges.

const (
	// maxScopeRows is the most rows of the needs-work set a view derives item
	// by item.
	maxScopeRows = 1000
	// fullPassEvery is how long a stream goes without a view that derives
	// the whole of it.
	fullPassEvery = 6 * time.Hour
)

// workKey names one row of the needs-work set: an item and a language.
type workKey struct{ item, locale string }

// viewWork is what one view derives, and what its last derive found.
type viewWork struct {
	o         *convergenceOrchestrator
	projectID string
	stream    string

	mu sync.Mutex
	// full says the view derives the whole stream. Once whole, a view stays
	// whole.
	full bool
	// rows are the needs-work rows the view has read, at the generation
	// read last.
	rows map[workKey]bstore.WorkRow
	// retired are the rows the view has read that name a language the
	// project no longer targets. No derive answers them, so they choose no
	// scope, and the view clears them when it ends.
	retired map[workKey]bstore.WorkRow
	// settled are the items the view has settled the source of; settledAll
	// says it settled the whole stream.
	settled    map[string]bool
	settledAll bool

	// The last derive's answer:
	//   - derived: there was one.
	//   - allLocales: it answered for every target language of the project.
	//   - locales: the languages it answered for.
	//   - owed: the items it found owing work, by language.
	//   - unnamed: it found owed work no item names.
	//   - derivedFull: it derived the whole stream.
	derived     bool
	derivedFull bool
	allLocales  bool
	locales     map[string]bool
	owed        map[string]map[string]bool
	unnamed     bool

	// waiting says the last derive left out the files of a first import
	// (convergence_first_import.go).
	waiting bool

	// What the view did, for the stream's activity
	// (convergence_activity.go).
	act viewActivity

	// changesFrom is the stream's change log cursor when the view opened,
	// set when changesKnown. The store logs a target only when its text
	// moved, so a change past it says the view's drafts wrote something.
	changesFrom  int64
	changesKnown bool

	// led counts for the decisions the marks name (convergence_decisions.go).
	led *viewDecisions
}

type viewWorkKey struct{}

// withViewWork carries the view's work to the derive and production the loop
// calls.
func withViewWork(ctx context.Context, vw *viewWork) context.Context {
	return context.WithValue(ctx, viewWorkKey{}, vw)
}

// viewWorkFrom returns the view's work, or nil outside a view: a derive or a
// production called on its own works the whole stream.
func viewWorkFrom(ctx context.Context) *viewWork {
	vw, _ := ctx.Value(viewWorkKey{}).(*viewWork)
	return vw
}

// newViewWork starts the work of a view of the stream. A store that cannot say
// when the stream last had a whole pass gives it one.
func (o *convergenceOrchestrator) newViewWork(ctx context.Context, projectID, stream string) *viewWork {
	vw := &viewWork{
		o: o, projectID: projectID, stream: runStream(stream),
		rows: map[workKey]bstore.WorkRow{}, retired: map[workKey]bstore.WorkRow{},
		settled: map[string]bool{},
	}
	if cs := o.server.ContentStore; cs != nil {
		if cur, err := cs.LatestCursor(ctx, projectID, vw.stream); err == nil {
			vw.changesFrom, vw.changesKnown = cur, true
		} else {
			slog.WarnContext(ctx, "convergence: reading a stream's change cursor failed; the view delivers only when it converges",
				"project", projectID, "stream", vw.stream, "error", err)
		}
	}
	runs := o.server.ConvergenceRunStore
	if runs == nil {
		vw.full = true
		return vw
	}
	due, err := runs.FullPassDue(ctx, projectID, vw.stream, time.Now().Add(-o.fullPassEvery))
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading a stream's last full pass failed; deriving the whole stream",
			"project", projectID, "stream", vw.stream, "error", err)
		due = true
	}
	vw.full = due || o.hasUncoveredLanguage(ctx, projectID, vw.stream)
	return vw
}

// hasUncoveredLanguage reports whether the project targets a language no
// whole-stream derive of the stream has answered for. No mark need name such
// a language, so only a view of the whole stream derives it. A project or
// record that cannot be read reports none: the stream keeps its scope, and
// the slow full pass still comes.
func (o *convergenceOrchestrator) hasUncoveredLanguage(ctx context.Context, projectID, stream string) bool {
	cs, runs := o.server.ContentStore, o.server.ConvergenceRunStore
	if cs == nil || runs == nil {
		return false
	}
	proj, err := cs.GetProject(ctx, projectID)
	if err != nil || proj == nil {
		return false
	}
	covered, err := runs.CoveredLanguages(ctx, projectID, stream)
	if err != nil {
		slog.WarnContext(ctx, "convergence: reading the languages a stream's full passes covered failed",
			"project", projectID, "stream", stream, "error", err)
		return false
	}
	for _, l := range proj.TargetLanguages {
		if !covered[string(l)] {
			return true
		}
	}
	return false
}

// read reads the stream's needs-work rows before a derive, and returns the
// items to settle before it: nil with all set when the view derives the whole
// stream and has not settled it yet.
func (vw *viewWork) read(ctx context.Context) (items []string, all bool) {
	runs := vw.o.server.ConvergenceRunStore
	var (
		rows []bstore.WorkRow
		more bool
		err  error
	)
	if runs != nil {
		rows, more, err = runs.ReadWork(ctx, vw.projectID, vw.stream, maxScopeRows)
		if err != nil {
			slog.WarnContext(ctx, "convergence: reading the needs-work set failed; deriving the whole stream",
				"project", vw.projectID, "stream", vw.stream, "error", err)
		}
	}
	targets := vw.targetLanguages(ctx)
	vw.mu.Lock()
	defer vw.mu.Unlock()
	for _, r := range rows {
		k := workKey{r.Item, r.Locale}
		if r.Locale != "" && targets != nil && !targets[r.Locale] {
			vw.retired[k] = r
			continue
		}
		vw.rows[k] = r
		if r.Item == "" {
			vw.full = true
		}
	}
	if err != nil || more || len(vw.rows) == 0 {
		vw.full = true
	}
	if vw.full {
		if vw.settledAll {
			return nil, false
		}
		vw.settledAll = true
		return nil, true
	}
	for k := range vw.rows {
		if !vw.settled[k.item] {
			vw.settled[k.item] = true
			items = append(items, k.item)
		}
	}
	slices.Sort(items)
	return items, false
}

// targetLanguages returns the project's target languages, or nil when the
// project cannot be read or targets none: every row then counts. A project
// with no target language is a configuration hold (errStallNoTargetLocales),
// not a project whose every language was removed, so its work stays.
func (vw *viewWork) targetLanguages(ctx context.Context) map[string]bool {
	cs := vw.o.server.ContentStore
	if cs == nil {
		return nil
	}
	proj, err := cs.GetProject(ctx, vw.projectID)
	if err != nil || proj == nil {
		slog.WarnContext(ctx, "convergence: reading the project's target languages failed; every needs-work row counts",
			"project", vw.projectID, "error", err)
		return nil
	}
	if len(proj.TargetLanguages) == 0 {
		return nil
	}
	targets := make(map[string]bool, len(proj.TargetLanguages))
	for _, l := range proj.TargetLanguages {
		targets[string(l)] = true
	}
	return targets
}

// whole reports whether the view derives the whole stream.
func (vw *viewWork) whole() bool {
	vw.mu.Lock()
	defer vw.mu.Unlock()
	return vw.full
}

// makeWhole makes the view derive the whole stream from its next settle on.
func (vw *viewWork) makeWhole() {
	vw.mu.Lock()
	defer vw.mu.Unlock()
	vw.full = true
}

// wholeOrNil reports whether a derive or production with vw works the whole
// stream: outside a view it does.
func wholeOrNil(vw *viewWork) bool { return vw == nil || vw.whole() }

// items returns the items the view derives in the language, sorted.
func (vw *viewWork) items(locale string) []string {
	vw.mu.Lock()
	defer vw.mu.Unlock()
	seen := map[string]bool{}
	var out []string
	for k := range vw.rows {
		if (k.locale == "" || k.locale == locale) && !seen[k.item] {
			seen[k.item] = true
			out = append(out, k.item)
		}
	}
	slices.Sort(out)
	return out
}

// covers reports whether the view derives the item in the language.
func (vw *viewWork) covers(item, locale string) bool {
	if wholeOrNil(vw) {
		return true
	}
	vw.mu.Lock()
	defer vw.mu.Unlock()
	_, one := vw.rows[workKey{item, locale}]
	_, every := vw.rows[workKey{item, ""}]
	return one || every
}

// owes reports whether the view's last derive found the item owing work in
// the language. Before any derive, every item is owed.
func (vw *viewWork) owes(item, locale string) bool {
	vw.mu.Lock()
	defer vw.mu.Unlock()
	return !vw.derived || vw.owed[locale][item]
}

// namesOwed reports whether the view's last derive named every item it found
// owing work, so owes answers for each item.
func (vw *viewWork) namesOwed() bool {
	vw.mu.Lock()
	defer vw.mu.Unlock()
	return vw.derived && !vw.unnamed
}

// leaveOut records whether a derive left out the files of a first import.
func (vw *viewWork) leaveOut(waiting bool) {
	if vw == nil {
		return
	}
	vw.mu.Lock()
	defer vw.mu.Unlock()
	vw.waiting = waiting
}

// leftOut reports whether the view's last derive left out the files of a first
// import.
func (vw *viewWork) leftOut() bool {
	if vw == nil {
		return false
	}
	vw.mu.Lock()
	defer vw.mu.Unlock()
	return vw.waiting
}

// derivedAs records a derive's answer: the languages it answered for, whether
// those are all the project's, the items it found owing work by language, and
// whether it found owed work no item names.
func (vw *viewWork) derivedAs(full bool, locales []string, allLocales bool, owed map[string]map[string]bool, unnamed bool) {
	vw.mu.Lock()
	defer vw.mu.Unlock()
	vw.derived = true
	vw.derivedFull = full
	vw.allLocales = allLocales
	vw.locales = map[string]bool{}
	for _, l := range locales {
		vw.locales[l] = true
	}
	vw.owed = owed
	vw.unnamed = unnamed
}

// finish settles the needs-work set when the view ends: it deletes the rows
// that name a language the project no longer targets and the rows the last
// derive found current, writes a read row for each item and language
// a whole-stream derive found owed, and records a whole-stream derive's time.
// It returns the rows it deleted.
//
// A canceled view settles nothing. A cancel stops the run and nothing else:
// the rows it read return to unread, as the view found them, and the
// stream's next view derives them.
func (vw *viewWork) finish(ctx context.Context, canceled bool) []bstore.WorkRow {
	runs := vw.o.server.ConvergenceRunStore
	if runs == nil {
		return nil
	}
	vw.mu.Lock()
	retired := slices.Collect(maps.Values(vw.retired))
	vw.mu.Unlock()
	if _, err := runs.ClearWork(ctx, vw.projectID, vw.stream, retired); err != nil {
		slog.WarnContext(ctx, "convergence: clearing the work of languages the project no longer targets failed",
			"project", vw.projectID, "stream", vw.stream, "error", err)
	}

	vw.mu.Lock()
	if canceled {
		read := slices.Collect(maps.Values(vw.rows))
		vw.mu.Unlock()
		if _, err := runs.ReturnWorkUnread(ctx, vw.projectID, vw.stream, read); err != nil {
			slog.WarnContext(ctx, "convergence: returning a canceled view's work to unread failed",
				"project", vw.projectID, "stream", vw.stream, "error", err)
		}
		return nil
	}
	if !vw.derived {
		vw.mu.Unlock()
		return nil
	}
	answered, owed := vw.settle()
	vw.mu.Unlock()
	vw.finishDecisions(ctx)
	vw.mu.Lock()
	full := vw.derivedFull
	covered := slices.Sorted(maps.Keys(vw.locales))
	allLocales := vw.allLocales
	vw.mu.Unlock()

	if err := runs.RecordOwedWork(ctx, vw.projectID, vw.stream, owed); err != nil {
		slog.WarnContext(ctx, "convergence: recording owed work failed",
			"project", vw.projectID, "stream", vw.stream, "error", err)
		// Nothing a whole-stream row covered is cleared without its owed
		// rows: the stream stays whole.
		answered = slices.DeleteFunc(answered, func(r bstore.WorkRow) bool { return r.Item == "" })
	}
	cleared, err := runs.ClearWork(ctx, vw.projectID, vw.stream, answered)
	if err != nil {
		slog.WarnContext(ctx, "convergence: clearing the work a view answered failed",
			"project", vw.projectID, "stream", vw.stream, "error", err)
	}
	if full {
		if err := runs.RecordFullPass(ctx, vw.projectID, vw.stream, time.Now()); err != nil {
			slog.WarnContext(ctx, "convergence: recording a stream's full pass failed",
				"project", vw.projectID, "stream", vw.stream, "error", err)
		}
		if err := runs.RecordCoveredLanguages(ctx, vw.projectID, vw.stream, covered, allLocales); err != nil {
			slog.WarnContext(ctx, "convergence: recording the languages a full pass covered failed",
				"project", vw.projectID, "stream", vw.stream, "error", err)
		}
	}
	return cleared
}

// settle returns the rows the last derive answered and the owed rows to
// write. vw.mu is held.
func (vw *viewWork) settle() (answered, owed []bstore.WorkRow) {
	owedIn := func(item, locale string) bool { return vw.owed[locale][item] }
	owedAnywhere := func(item string) bool {
		for _, items := range vw.owed {
			if items[item] {
				return true
			}
		}
		return false
	}

	// The items and languages owed that no row of their own names.
	for locale, items := range vw.owed {
		for item := range items {
			if item == "" {
				continue
			}
			if _, ok := vw.rows[workKey{item, locale}]; !ok {
				owed = append(owed, bstore.WorkRow{Item: item, Locale: locale, Kind: bstore.WorkDraft})
			}
		}
	}
	slices.SortFunc(owed, func(a, b bstore.WorkRow) int {
		if a.Item != b.Item {
			return cmp.Compare(a.Item, b.Item)
		}
		return cmp.Compare(a.Locale, b.Locale)
	})
	// Too much owed work to name, or work no item names, keeps the stream
	// whole: a row that names every item stays, or is written.
	keepWhole := vw.unnamed || len(vw.rows)+len(owed) > maxScopeRows
	if keepWhole {
		owed = []bstore.WorkRow{{Kind: bstore.WorkDraft}}
	}

	for k, r := range vw.rows {
		if r.State != bstore.WorkNeedsWork {
			continue
		}
		switch {
		case k.item == "":
			if !vw.derivedFull || keepWhole {
				continue
			}
		case k.locale == "":
			if !vw.allLocales || owedAnywhere(k.item) {
				continue
			}
		default:
			if !vw.locales[k.locale] || owedIn(k.item, k.locale) {
				continue
			}
		}
		answered = append(answered, r)
	}
	return answered, owed
}
