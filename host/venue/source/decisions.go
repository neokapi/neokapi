package source

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/reconcile"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host"
)

// The decisions content type, client half. A push carries the decisions that
// apply to this checkout, read from the project's ledger; a pull records the
// server's ledger into it. Records reconcile last-writer-wins by their Updated
// stamp in both directions.

// workingStore returns the project's decision ledger and this checkout's view
// of it.
//
// Not opened here and not closed by the caller: the App owns the handle, one per
// project root however many times a push or a pull asks for it. Both directions
// write through the handle the surrounding process already holds, which is the
// only way the in-process write gate can order them against whatever else that
// process is writing.
func (c *Connector) workingStore(ctx context.Context) (*state.WorkStore, error) {
	if c.app == nil {
		return nil, errors.New("connector has no host app, so block state cannot reach the project store")
	}
	return c.app.OpenProjectState(ctx, c.project.Root)
}

// bindRefsToStore ties this project's recorded positions to the store they were
// consumed into, dropping them when that store has been replaced.
//
// Best-effort: a connector with no App and a store that will not open both
// leave the positions where they are. None of
// them is evidence that the store changed, and replaying a change feed on a
// guess would be a full re-pull on every contact.
func (c *Connector) bindRefsToStore(ctx context.Context) {
	if c.app == nil || c.refs == nil {
		return
	}
	db, err := c.app.ProjectDB(ctx, c.project.Root)
	if err != nil {
		return
	}
	id, err := db.InstanceID(ctx)
	if err != nil {
		return
	}
	c.refs.BindStore(id)
}

// variantText renders an EditionKey in its wire text form ("nb", "fr;tone=…").
func variantText(k model.EditionKey) string {
	b, err := k.MarshalText()
	if err != nil {
		return string(k.Locale)
	}
	return string(b)
}

// projectDecisions reads the decisions that apply to this checkout and maps
// them to the wire form.
//
// It reads the ledger rather than the committed shards, so a decision reaches
// the venue as soon as it is made rather than waiting for someone to write the
// record out. What it sends is what the checkout holds: for each unit, the
// entry recorded for the source and the translation the checkout has now.
//
// The item each unit is scoped to is the path of the document its key names
// (itemPaths), and the scope verbatim when the scope is a path already or names
// no document the project holds: the document the unit was decided in, as the
// connector names items.
func (c *Connector) projectDecisions(ctx context.Context) ([]venue.UnitDecision, error) {
	st, err := c.workingStore(ctx)
	if err != nil {
		return nil, fmt.Errorf("open project state: %w", err)
	}
	// The committed shards are read first, so a push carries what a `git pull`
	// brought into this checkout as well as what was decided in it.
	if err := st.Import(ctx); err != nil {
		return nil, fmt.Errorf("read the project's committed record: %w", err)
	}
	if !c.preview {
		// The venue files each decision under the block its name resolves to,
		// so every decision is sent under the name its text has now.
		if err := c.app.RefileDecisions(ctx, c.project.RecipePath()); err != nil {
			return nil, err
		}
	}
	units, err := st.All(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the project's decisions: %w", err)
	}
	if len(units) == 0 {
		return nil, nil
	}

	docPaths := c.itemPaths(ctx, st)

	out := make([]venue.UnitDecision, 0, len(units))
	for _, u := range units {
		item := u.Scope
		if p, ok := docPaths[u.Scope]; ok && p != "" {
			item = p
		}
		out = append(out, wireDecision(item, u))
	}
	return out, nil
}

// wireDecision is the wire form of a record of the project, made in the
// document the venue names item.
func wireDecision(item string, u state.UnitState) venue.UnitDecision {
	// The note travels as the person typed it and the agent host as its
	// own field, whichever form the record holds.
	note, host := u.Decision.Said()
	return venue.UnitDecision{
		ItemName: item,
		Unit:     u.Unit,
		Variant:  variantText(u.Variant),
		Status:   string(u.Status),
		// The pairing travels by revision, so the venue's ledger names the
		// content the decision was made on as the project's record does,
		// inline codes included.
		Revision:    u.Revision,
		Basis:       u.Basis,
		ReviewState: u.Decision.ReviewState,
		DecidedBy:   u.Decision.By,
		DecidedAt:   u.Decision.At,
		Note:        note,
		AgentHost:   host,
		Reasons:     u.Decision.Reasons,
		Parked:      u.Decision.Parked,
		Assignee:    u.Decision.Assignee,
		// The context the answer stands under travels with the decision,
		// so the venue's ledger says what the project's record says and a
		// pull brings it back to a checkout that never recorded it.
		GoverningFingerprint: u.GoverningFingerprint,
		Updated:              u.Updated,
	}
}

// itemPaths maps each document key the project's records may name to the
// path of its document. A key this checkout resolved maps to the path it
// resolved it at (state.WorkStore.DocumentPaths), and one the project adopted
// elsewhere to the path of its latest adoption. A source file neither names
// maps under the key its path derives to (reconcile.DocumentKeyFor), which is
// the key the change service files a decision under for a document no
// extraction has resolved yet.
func (c *Connector) itemPaths(ctx context.Context, st *state.WorkStore) map[string]string {
	out := map[string]string{}
	if m, err := st.DocumentPaths(ctx); err == nil {
		maps.Copy(out, m)
	}
	if adopted, err := st.AdoptedDocuments(ctx); err == nil {
		for _, d := range adopted {
			if out[d.Key] == "" && d.Key != "" {
				out[d.Key] = d.Path
			}
		}
	}
	for _, rel := range c.contentPaths() {
		item := filepath.ToSlash(rel)
		if key := reconcile.DocumentKeyFor(item); out[key] == "" {
			out[key] = item
		}
	}
	return out
}

// checkoutKeyed names each pulled decision's unit by the key the checkout's
// records name its block by.
//
// The venue files a unit under the key a push resolved its block to
// (Block.Key), and the checkout names the block by the key its reader gives
// it. A pull resolves the checkout's source against the venue's tree, as a push
// does, and files each decision under the reader's key of the block that
// resolves to its unit, so the change service and a flow read it on the block
// it judges. A decision whose unit no block of the checkout resolves to, and
// every decision when the tree cannot be read, keeps the venue's key.
//
// A decision is left out when its unit is no block here and the venue has or had
// the text it judges under another unit. The venue keeps the decisions of a unit
// its document no longer has, and an equal text still there has its own decision
// or none.
func (c *Connector) checkoutKeyed(ctx context.Context, pulled []venue.UnitDecision) keyedPull {
	if len(pulled) == 0 || c.client == nil {
		return keyedPull{decisions: pulled}
	}
	tree, err := c.client.Tree(ctx, c.pushScope(nil))
	if err != nil {
		slog.DebugContext(ctx, "read the venue's tree to key pulled decisions", "error", err)
		return keyedPull{decisions: pulled}
	}
	scan, err := c.scanLocal(ctx, nil)
	if err != nil {
		slog.DebugContext(ctx, "read the source to key pulled decisions", "error", err)
		return keyedPull{decisions: pulled}
	}
	local := localBlockKeys(scan.blocks)
	fetched := tree.Tree()
	known := map[string][]*model.Block{} // the texts of each item that the venue has or had a unit for
	for _, doc := range host.ResolveIdentity(scan.blocks, host.Priors{Documents: fetched.Units(), Units: fetched.Priors(), Keyed: c.namesByKey}) {
		for _, b := range doc.Blocks {
			if b.Kind == reconcile.Unchanged || b.Kind == reconcile.Moved || b.Unsettled {
				known[doc.Path] = append(known[doc.Path], b.Block)
			}
		}
	}
	out := keyedPull{decisions: make([]venue.UnitDecision, 0, len(pulled)), units: map[textAt]string{}}
	byVenue := map[textAt]string{}
	for item, blocks := range scan.blocks {
		for _, b := range blocks {
			unit := convergence.BlockKey(b)
			byVenue[textAt{item, unit}], out.units[textAt{item, local[b]}] = local[b], unit
		}
	}
	type wordsAt struct{ item, basis string }
	held, read := map[wordsAt]bool{}, map[string]bool{}
	elsewhere := func(d venue.UnitDecision) bool {
		if !read[d.ItemName] {
			read[d.ItemName] = true
			for _, b := range known[d.ItemName] {
				for _, basis := range b.SourceRevisions(c.sourceLanguage()) {
					held[wordsAt{d.ItemName, basis}] = true
				}
			}
		}
		return d.Basis != "" && held[wordsAt{d.ItemName, d.Basis}]
	}
	for _, d := range pulled {
		k := byVenue[textAt{d.ItemName, d.Unit}]
		if k == "" && elsewhere(d) {
			out.gone = append(out.gone, d)
			continue
		}
		d.Unit = cmp.Or(k, d.Unit)
		out.decisions = append(out.decisions, d)
	}
	return out
}

// textAt names a text of a document by the path of the document and a key.
type textAt struct{ item, key string }

// keyedPull is what a pull says about decisions, in the checkout's own keys.
type keyedPull struct {
	// decisions are the pulled decisions the checkout records.
	decisions []venue.UnitDecision
	// gone are those on a text the document no longer has, where it has others
	// with the same words.
	gone []venue.UnitDecision
	// units is the unit the venue files each text of the checkout under. It is
	// nil when no decision was pulled or the tree cannot be read.
	units map[textAt]string
}

// leaveOutCopies leaves out each record of the checkout that is a copy of a
// decision the venue has on another text of the document. A checkout that does
// not know the document its record was made in, as a fresh clone does not, can
// have filed the decision under a text with the same words. A copy goes when the
// pull brings a decision of the text's own, which takes its place, or when the
// venue has given that text no verdict (WorkStore.VerdictTimes). Where the venue
// gave one in an earlier pull, the next push settles it. A record whose own text
// is gone is named, because no text has the decision then.
func (c *Connector) leaveOutCopies(ctx context.Context, st *state.WorkStore, pulled keyedPull) error {
	type target struct{ item, key, variant string }
	brought := map[target]venue.MadeDecision{} // the decision of each text here, as the pull has it
	made := map[venue.MadeDecision]bool{}      // whether a text here has the decision
	for _, d := range pulled.gone {
		if m, decides := d.Made(); decides {
			made[m] = false
		}
	}
	for _, d := range pulled.decisions {
		_, here := pulled.units[textAt{d.ItemName, d.Unit}]
		if m, decides := d.Made(); decides && here {
			brought[target{d.ItemName, d.Unit, d.Variant}], made[m] = m, true
		}
	}
	if len(made) == 0 {
		return nil
	}
	records, err := st.All(ctx)
	if err != nil {
		return fmt.Errorf("read the project's decisions: %w", err)
	}
	times, err := st.VerdictTimes(ctx, c.verdictVenue())
	if err != nil {
		return err
	}
	docPaths := c.itemPaths(ctx, st)
	for _, u := range records {
		d := wireDecision(cmp.Or(docPaths[u.Scope], u.Scope), u)
		m, _ := d.Made()
		onAText, copied := made[m]
		unit, here := pulled.units[textAt{d.ItemName, d.Unit}]
		if !copied || !here {
			continue
		}
		own, hasOwn := brought[target{d.ItemName, d.Unit, d.Variant}]
		_, earlier := times[state.VenueUnit{Item: d.ItemName, Unit: unit, Variant: d.Variant}]
		if hasOwn && own == m || !hasOwn && earlier {
			continue
		}
		if err := st.LeaveOut(ctx, u.Key()); err != nil {
			return err
		}
		if !onAText {
			slog.WarnContext(ctx, "a decision was dropped, because the document has more or fewer blocks with the same words than before and no record shows which one was decided; decide it again with `kapi status --review`",
				"file", d.ItemName, "block", d.Unit, "variant", d.Variant)
		}
	}
	return nil
}

// newestPerUnit keeps one record for each unit and variant the venue keys:
// the one with the latest Updated, which is the record the venue's store keeps
// when it receives several. Two records come to share a key when the project
// holds a pulled record under the document's path and one decided here under
// the document's key. The record hash (venue.DecisionRecordsHash) keeps one
// record for each key, so a push that sent both could compare the older one
// with what the venue holds, find them equal, and send neither. At an equal
// Updated the later record in the list is kept, as the venue keeps the later
// write.
func newestPerUnit(decisions []venue.UnitDecision) []venue.UnitDecision {
	type unitKey struct{ item, unit, variant string }
	at := make(map[unitKey]int, len(decisions))
	out := decisions[:0:0]
	for _, d := range decisions {
		k := unitKey{d.ItemName, d.Unit, d.Variant}
		i, seen := at[k]
		if !seen {
			at[k] = len(out)
			out = append(out, d)
			continue
		}
		if !state.UpdatedBefore(d.Updated, out[i].Updated) {
			out[i] = d
		}
	}
	return out
}

// verdictVenue names the venue, project and stream whose verdict times this
// connector keeps (state.WorkStore.VerdictTimes).
func (c *Connector) verdictVenue() string {
	return strings.Join([]string{c.refs.ServerURL, c.refs.ProjectID, heldStream(c.stream)}, "\x00")
}

// recordVerdictTimes keeps the verdict time of each pulled record, under the
// venue's own item and unit keys, whether or not the record is one the project
// records: a push names it beside the record, and the venue takes a changed
// verdict only while the time is still its own.
func (c *Connector) recordVerdictTimes(ctx context.Context, pulled []venue.UnitDecision) error {
	if len(pulled) == 0 {
		return nil
	}
	st, err := c.workingStore(ctx)
	if err != nil {
		return fmt.Errorf("open project state: %w", err)
	}
	times := make(map[state.VenueUnit]string, len(pulled))
	for _, d := range pulled {
		times[state.VenueUnit{Item: d.ItemName, Unit: d.Unit, Variant: d.Variant}] = d.VerdictAt
	}
	return st.RecordVerdictTimes(ctx, c.verdictVenue(), times)
}

// attachVerdictTimes names, beside each record a push sends, the verdict time
// the venue last reported for it. decisions are keyed as the venue keys them.
// A record the venue never reported goes without one.
func (c *Connector) attachVerdictTimes(ctx context.Context, decisions []venue.UnitDecision) error {
	if len(decisions) == 0 {
		return nil
	}
	st, err := c.workingStore(ctx)
	if err != nil {
		return fmt.Errorf("open project state: %w", err)
	}
	times, err := st.VerdictTimes(ctx, c.verdictVenue())
	if err != nil {
		return err
	}
	for i, d := range decisions {
		decisions[i].VerdictAt = times[state.VenueUnit{Item: d.ItemName, Unit: d.Unit, Variant: d.Variant}]
	}
	return nil
}

// recordPushedVerdictTimes keeps the verdict time the venue reported for each
// record a push wrote, so the next push names the time the venue holds now and
// not the one this checkout read before it. sent are the records the push
// carried. A record the venue did not write keeps its time.
//
// When the venue did not confirm the push, or reported only some of the times,
// the records it may have written go without a time until the next pull. Naming
// the time from before the push would have the venue refuse this checkout's next
// change to them as stale.
func (c *Connector) recordPushedVerdictTimes(ctx context.Context, sent []venue.UnitDecision, report *venue.PushGovernance, applied bool) error {
	if len(sent) == 0 {
		return nil
	}
	times := map[state.VenueUnit]string{}
	if !applied || (report != nil && report.VerdictsTruncated) {
		for _, d := range sent {
			times[state.VenueUnit{Item: d.ItemName, Unit: d.Unit, Variant: d.Variant}] = ""
		}
	}
	if applied && report != nil {
		for _, v := range report.Verdicts {
			times[state.VenueUnit{Item: v.ItemName, Unit: v.Unit, Variant: v.Variant}] = v.VerdictAt
		}
	}
	if len(times) == 0 {
		return nil
	}
	st, err := c.workingStore(ctx)
	if err != nil {
		return fmt.Errorf("open project state: %w", err)
	}
	return st.RecordVerdictTimes(ctx, c.verdictVenue(), times)
}

// completes reports whether d is the decision prev, not a later one, and names
// the translation it judged where prev names none. A venue that finds out which
// one a stored decision was about serves it again with that, and nothing else in
// it has moved.
func completes(d venue.UnitDecision, prev state.UnitState) bool {
	return d.Revision != "" && !prev.NamesTranslation() &&
		d.ReviewState == prev.Decision.ReviewState && d.Status == string(prev.Status) &&
		!state.UpdatedBefore(d.Updated, prev.Updated)
}

// textHashes is the content hash of each text of the checkout, by the path of
// its document and the key its reader gives it. A rejection can name neither the
// translation nor the source it was made on. It is recorded with the text it is
// filed on, so that it stays with that text when another takes its key. The
// push does not send the hash: it is this checkout's text, and not what the
// reviewer saw.
func (c *Connector) textHashes(ctx context.Context) map[[2]string]string {
	scan, err := c.scanLocal(ctx, nil)
	if err != nil {
		slog.DebugContext(ctx, "read the source of pulled rejections", "error", err)
		return nil
	}
	out := map[[2]string]string{}
	for item, blocks := range scan.blocks {
		for _, b := range blocks {
			out[[2]string{item, change.BlockKey(b)}] = state.SourceHash(b.SourceText())
		}
	}
	return out
}

// recordPulledDecisions reconciles the server's decision ledger into the
// project's: a record newer than the local one (by Updated) is recorded, and
// one of the same time that completes it; an older or identical one is left
// alone. `kapi commit` writes it into the shards.
//
// Recording is idempotent. An entry is addressed by what it says, so a
// decision the ledger already holds is held once however often it arrives.
// The position in the ledger is bound to the store that consumed it
// (refcache.Cache.BindStore), so a project whose store was deleted gets its
// decisions back with the next pull.
//
// It also counts the records it could not record. A decision whose variant
// does not parse is skipped, which is not fatal, and the count says the
// reviewer's verdict is missing from this checkout.
func (c *Connector) recordPulledDecisions(ctx context.Context, pulled keyedPull) (recorded, skipped int, err error) {
	st, err := c.workingStore(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("open project state: %w", err)
	}
	if len(pulled.decisions)+len(pulled.gone) > 0 {
		// The committed shards are read first, as a push reads them. A fresh
		// clone has every decision of the project there, under the names the
		// texts had, and reading them after the pull would put those beside
		// what it recorded.
		if err := st.Import(ctx); err != nil {
			return 0, 0, fmt.Errorf("read the project's committed record: %w", err)
		}
	}
	// A record is filed under its document's key, as the change service files
	// a decision made here (host.DocumentIndex.Scope), so the project holds one
	// record for each unit. Records an earlier pull filed under the path move
	// there first.
	docs, err := c.app.DocumentIndex(ctx, c.project.Root)
	if err != nil {
		return 0, 0, fmt.Errorf("read the project's documents: %w", err)
	}
	if err := st.RekeyAddresses(ctx, docs.Key); err != nil {
		return 0, 0, fmt.Errorf("file pulled records under their documents' keys: %w", err)
	}
	if len(pulled.decisions)+len(pulled.gone) == 0 {
		return 0, 0, nil
	}
	// The pulled decisions carry the names the texts have now, and one of
	// those names may still hold the decision on another text.
	if err := c.app.RefileDecisions(ctx, c.project.RecipePath()); err != nil {
		return 0, 0, err
	}
	// A copy of a decision on another text would stand against the text's own.
	if err := c.leaveOutCopies(ctx, st, pulled); err != nil {
		return 0, 0, err
	}
	texts := sync.OnceValue(func() map[[2]string]string { return c.textHashes(ctx) })

	for _, d := range pulled.decisions {
		if !d.IsDecision() {
			// A record of what the venue produced (a translation and the
			// source it was made from) decides nothing, and the ledger holds
			// decisions only. The translation itself arrives as content, and
			// the pull records its write in the block history.
			continue
		}
		var variant model.EditionKey
		if err := variant.UnmarshalText([]byte(d.Variant)); err != nil || variant.Locale == "" {
			skipped++
			continue
		}
		// A venue older than AgentHost sends the agent host inside the note.
		d = venue.SplitNote(d)
		scope := d.ItemName
		if scope != "" && !reconcile.IsDocumentKey(scope) {
			scope = docs.Key(scope)
		}
		k := state.Key{Scope: scope, Unit: d.Unit, Variant: variant}
		prev, ok, err := st.Held(ctx, k)
		if err != nil {
			return recorded, skipped, fmt.Errorf("read the decision on %s in %s: %w", d.Unit, d.ItemName, err)
		}
		if ok {
			if prev.Updated != "" && d.Updated != "" && !state.UpdatedBefore(prev.Updated, d.Updated) && !completes(d, prev) {
				continue // local record is as new or newer: leave it
			}
		}
		next := state.UnitState{
			Unit:    d.Unit,
			Variant: variant,
			Status:  model.TargetStatus(d.Status),
			// The pairing rides down with the decision. Without the basis a
			// pulled approval would arrive with nothing to say which source it
			// blessed, and every unit reviewed on the server would read as
			// current here however far its source had moved since.
			Revision: d.Revision,
			Basis:    d.Basis,
			Decision: state.Decision{
				ReviewState: d.ReviewState,
				By:          d.DecidedBy,
				At:          d.DecidedAt,
				Note:        d.Note,
				AgentHost:   d.AgentHost,
				Reasons:     d.Reasons,
				Parked:      d.Parked,
				Assignee:    d.Assignee,
			},
			GoverningFingerprint: d.GoverningFingerprint,
			Updated:              d.Updated,
			Scope:                scope,
		}
		if next.RejectsUnknown() && !next.BasisKnown() {
			next.ContentHash = texts()[[2]string{d.ItemName, d.Unit}]
		}
		if err := st.RecordEntry(ctx, next, d.DecidedBy, state.OriginVenue); err != nil {
			return recorded, skipped, fmt.Errorf("record block state %s/%s: %w", d.Unit, d.Variant, err)
		}
		recorded++
	}
	return recorded, skipped, nil
}
