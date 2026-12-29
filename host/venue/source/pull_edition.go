package source

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/state"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// A pulled translation lands in a local file one of two ways. When the recipe
// claims the item and its target template keeps the source's format, the
// translation is an edition of the source. The pull compiles the runs the
// server holds into set_content operations, each naming the revision the
// local read found, and the change service writes the translation's file from
// the source's skeleton. Any other target (one in another format, or an item
// no collection claims) is a projection the target's own writer writes
// (pullProjection).

// pullActor is who a pull sends its change sets as: the tool that brings the
// server's translations down.
var pullActor = change.Actor{Kind: change.ActorTool, Name: "pull"}

// pulledTargets maps each pulled block's match key (targetMatchKey) to its
// translation into locale, as runs.
func pulledTargets(blocks []apiclient.SyncBlock, locale string) map[string][]model.Run {
	out := map[string][]model.Run{}
	for _, sb := range blocks {
		if _, ok := sb.Targets[locale]; !ok {
			continue
		}
		t, ok := apiclient.SyncBlockToBlock(sb).TargetEdition(model.LocaleID(locale))
		if !ok || !hasText(t.Runs) {
			continue
		}
		out[syncMatchKey(sb)] = t.Runs
	}
	return out
}

// pulledOrigins maps each pulled block's match key (targetMatchKey) to who made
// its translation into locale, from the venue's record of it.
func pulledOrigins(blocks []apiclient.SyncBlock, locale string) map[string]model.Origin {
	out := map[string]model.Origin{}
	for _, sb := range blocks {
		if _, ok := sb.Targets[locale]; !ok {
			continue
		}
		if t, ok := apiclient.SyncBlockToBlock(sb).TargetEdition(model.LocaleID(locale)); ok {
			out[syncMatchKey(sb)] = t.Origin
		}
	}
	return out
}

// pulledBasis is the source a pulled translation was made from, as the
// venue's record of it names it: the revision of that source.
type pulledBasis string

// names reports whether the basis is the source of b as this checkout holds
// it, under any key a read of the document gives the source.
func (p pulledBasis) names(b *model.Block, source model.LocaleID) bool {
	return p != "" && state.ReadSource(b, source).HoldsBasis(string(p))
}

// pulledBases maps each pulled block's match key (targetMatchKey) to the
// source its translation into locale was made from. That is the basis of the
// venue's decision on it, or of a draft the venue made, as the venue's record
// of that translation says. Failing that, it is the derivation the translation
// itself carries across the wire (model.Edition.Derived) when it was made from
// the edition the block is written in. records is the venue's ledger as the pull
// carries it. A translation neither describes, and one whose source the venue
// does not know (a person wrote it there), are left out.
func pulledBases(blocks []apiclient.SyncBlock, locale string, records []venue.UnitDecision) map[string]pulledBasis {
	type unitAt struct{ item, unit, variant string }
	byUnit := make(map[unitAt]venue.UnitDecision, len(records))
	for _, d := range records {
		byUnit[unitAt{d.ItemName, d.Unit, d.Variant}] = d
	}
	out := map[string]pulledBasis{}
	for _, sb := range blocks {
		if _, ok := sb.Targets[locale]; !ok {
			continue
		}
		unit := sb.Unit
		if unit == "" {
			unit = sb.Name
		}
		b := apiclient.SyncBlockToBlock(sb)
		t, ok := b.TargetEdition(model.LocaleID(locale))
		if !ok {
			continue
		}
		if d, ok := byUnit[unitAt{sb.ItemName, unit, locale}]; ok && d.Basis != "" &&
			d.Revision == model.RunsRevision(model.Variant(model.LocaleID(locale)), t.Runs) {
			out[syncMatchKey(sb)] = pulledBasis(d.Basis)
			continue
		}
		if t.Derived != nil && t.Derived.Rev != "" && derivedFromSource(b, t.Derived.From) {
			out[syncMatchKey(sb)] = pulledBasis(t.Derived.Rev)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// holdQuoteLimit is the longest the reason of a held translation quotes the
// translation and its source, in characters.
const holdQuoteLimit = 100

// recordedHolds returns the rule by which the pull holds back a translation of
// blocks into locale for what the server's record says of it:
//
//   - The server made it from an earlier source and has not made it again
//     (venue.TranslationStale). It can be the translation of other words
//     altogether.
//   - A reviewer rejected this wording (venue.RejectsWording), or a wording that
//     the record doesn't name, which can be this one.
//
// approved, if any, then answers for what this checkout holds (approvedHere).
// The gate asks once it knows that both sides hold one source.
//
// records is the venue's ledger as the pull carries it. whole says that it is
// all there is to know: the feed from its start, a release tag or a bundle. Any
// other pull is sent what changed, so where it was sent no decision, the one the
// project recorded counts. A decision on another translation says nothing here.
func (c *Connector) recordedHolds(ctx context.Context, blocks []apiclient.SyncBlock, locale string, records []venue.UnitDecision, whole bool, approved approvedRule) func(string, *model.Block) *gateHold {
	source := c.project.Recipe.Defaults.SourceLanguage
	key := model.EditionKey{Locale: model.LocaleID(locale)}
	// The last block of a match key is the one the pull writes, as in
	// pulledTargets: one the server sent after a held one takes its place.
	served := map[string]apiclient.SyncBlock{}
	items := map[string]bool{}
	for _, sb := range blocks {
		if _, ok := sb.Targets[locale]; ok {
			served[syncMatchKey(sb)] = sb
			items[sb.ItemName] = true
		}
	}
	type unitOf struct{ item, unit string }
	sent := map[unitOf]venue.UnitDecision{}
	for _, d := range records {
		if d.Variant == locale && items[d.ItemName] {
			sent[unitOf{d.ItemName, d.Unit}] = d
		}
	}
	recorded := sync.OnceValue(func() recordedUnit { return c.recordedDecisions(ctx, key) })
	return func(match string, local *model.Block) *gateHold {
		sb, ok := served[match]
		if !ok {
			return nil
		}
		b := apiclient.SyncBlockToBlock(sb)
		e, ok := b.TargetEdition(key.Locale)
		if !ok {
			return nil
		}
		d, ok := sent[unitOf{sb.ItemName, cmp.Or(sb.Unit, sb.Name)}]
		if !ok && !whole {
			u, _ := recorded()(sb.ItemName, local)
			d = venue.UnitDecision{Basis: u.Basis, Revision: u.Revision, ReviewState: u.Decision.ReviewState}
		}
		d.Basis = venue.Basis(b, source, d.Basis)
		held := func(rule, why string) *gateHold {
			return &gateHold{Rule: rule, Detail: fmt.Sprintf(why,
				termtext.Quoted(model.RunsText(e.Runs), holdQuoteLimit), termtext.Quoted(b.SourceText(), holdQuoteLimit))}
		}
		switch {
		case venue.TranslationStale(b, key, d, venue.SourceRevision(b, source)):
			return held(gateStale, "the server made %s from an earlier source than %s, and has no newer translation")
		case venue.RejectsWording(d, key, e.Runs):
			return held(gateRejected, "a reviewer rejected %s as the translation of %s, and the server has no newer translation")
		case d.ReviewState == venue.ReviewStateRejected && d.Revision == "":
			return held(gateRejected, "a reviewer rejected a translation of %[2]s, and the server has no record of whether it was %[1]s")
		case approved != nil:
			return approved(local, e)
		}
		return nil
	}
}

// approvedRule returns why the file keeps the translation it holds of a block,
// rather than get the one the server sends.
type approvedRule func(b *model.Block, sent model.Edition) *gateHold

// approvedHere returns the rule that keeps a translation of itemName into locale
// somebody approved, while the server has a machine's other one for the same
// source. A push sends the approved text only to a server that has none, so the
// server can hold a draft beside the approval.
//
// The project's record answers, with the server's decisions merged into it
// (recordPulledDecisions). A later approval of the server's wording therefore
// ends the rule, and a checkout that has the approval from the server and the
// file from git keeps its text too. What a person or an agent wrote on the
// server is newer work on the text, and comes down. So does a translation that
// names no origin.
//
// It is for a translation the change service writes. The service reads no
// target in another format than its source, so nobody approves one here.
func (c *Connector) approvedHere(ctx context.Context, itemName, locale string) approvedRule {
	source := c.project.Recipe.Defaults.SourceLanguage
	key := model.EditionKey{Locale: model.LocaleID(locale)}
	recorded := sync.OnceValue(func() recordedUnit { return c.recordedDecisions(ctx, key) })
	return func(b *model.Block, sent model.Edition) *gateHold {
		now, ok := b.TargetEdition(key.Locale)
		if !ok || !machineMade(sent.Origin) || sameProjected(now.Runs, sent.Runs) {
			return nil
		}
		u, ok := recorded()(itemName, b)
		if read := state.ReadTarget(b, key.Locale, source); !ok || !u.Established(read) || u.SourceStale(read) {
			return nil
		}
		return &gateHold{Rule: gateApproved, Detail: fmt.Sprintf("the file has %s, which somebody approved, and the server has %s, which a machine made",
			termtext.Quoted(model.RunsText(now.Runs), holdQuoteLimit), termtext.Quoted(model.RunsText(sent.Runs), holdQuoteLimit))}
	}
}

// machineMade reports whether a run made a translation: a model, a machine
// translation engine, the content memory, or a tool that states no kind.
func machineMade(o model.Origin) bool {
	switch o.Kind {
	case model.OriginAI, model.OriginMT, model.OriginLLMRefined, model.OriginMemory:
		return true
	}
	return o.Kind == "" && o.Tool != ""
}

// recordedUnit returns the project's decision on a block of an item, as this
// checkout reads the block, and whether it holds one.
type recordedUnit func(itemName string, b *model.Block) (state.UnitState, bool)

// recordedDecisions reads the decisions this project holds on the translations
// key. It finds none where the project cannot be read.
func (c *Connector) recordedDecisions(ctx context.Context, key model.EditionKey) recordedUnit {
	none := func(string, *model.Block) (state.UnitState, bool) { return state.UnitState{}, false }
	st, err := c.workingStore(ctx)
	if err != nil {
		return none
	}
	docs, err := c.app.DocumentIndex(ctx, c.project.Root)
	if err != nil {
		return none
	}
	return func(itemName string, b *model.Block) (state.UnitState, bool) {
		return st.Get(ctx, state.Key{Scope: docs.Key(itemName), Unit: change.BlockKey(b), Variant: key})
	}
}

// derivedFromSource reports whether from names the edition b is written in:
// the zero key, or a key in the block's source language with no tone and no
// channel.
func derivedFromSource(b *model.Block, from model.EditionKey) bool {
	if from.IsZero() {
		return true
	}
	return from.Tone == "" && from.Channel == "" && b.SourceLocale != "" &&
		model.NormalizeLocale(from.Locale) == model.NormalizeLocale(b.SourceLocale)
}

// hasText reports whether runs hold any content: text, or an inline code or
// structure.
func hasText(runs []model.Run) bool {
	for _, r := range runs {
		if r.Text == nil || r.Text.Text != "" {
			return true
		}
	}
	return false
}

// pullsAnEdition reports whether the translation of itemName at outPath is an
// edition of its source the change service writes: a collection claims the
// item with a target template, and the target keeps the source's extension.
func (c *Connector) pullsAnEdition(itemName, outPath string) bool {
	recipe := c.project.Recipe
	for _, it := range recipe.IterateContent() {
		entryLang := string(it.Item.ResolvedSourceLanguage(it.Collection, recipe.Defaults))
		if coreproj.MatchGlob(coreproj.ResolvePathPattern(it.Item.Path, entryLang), itemName) {
			return it.Item.Target != "" && strings.EqualFold(filepath.Ext(itemName), filepath.Ext(outPath))
		}
	}
	return false
}

// pullServices holds, for one pull, the change service each language's
// translations are written through.
//
// A service's commit check reads the voice profile the recipe binds, to
// fingerprint the governance a translation was written under. A machine whose
// store does not hold that profile (a fresh runner, with the server that
// shares the context down) would then refuse every write. A pull's own gate
// needs no voice, so the pull writes on without the check and says so
// (unchecked).
type pullServices struct {
	byLocale map[string]*change.Service
	// unchecked is why the services check nothing, once the voice profile
	// could not be read: empty while they check.
	unchecked string
	// made lists the translations of an item the server is known to hold
	// (serverMade), and is nil where the pull knows none.
	made func(itemName string, locale model.LocaleID) []state.UnitState
}

// serverMade lists the translations into locale that blocks hold, each with the
// text it is of (host.ChangeServiceOptions.Made). A checkout that recorded
// nothing, such as a fresh clone in CI, learns from it which text each
// translation in a file belongs to once the document gained or lost one.
func serverMade(blocks []apiclient.SyncBlock, locale, source model.LocaleID) []state.UnitState {
	var out []state.UnitState
	for _, sb := range blocks {
		if len(sb.Targets[string(locale)]) == 0 {
			continue
		}
		b := apiclient.SyncBlockToBlock(sb)
		e, ok := b.TargetEdition(locale)
		if !ok || !hasText(e.Runs) {
			continue
		}
		// The text is the one the server holds the translation for. The source
		// the translation was made from can be an earlier wording of it.
		of := state.ReadSource(b, source)
		out = append(out, state.UnitState{Basis: of.Basis, ContentHash: of.ContentHash,
			Revision: model.RunsRevision(model.Variant(locale), e.Runs), TargetHash: state.TargetHash(model.RunsText(e.Runs))})
	}
	return out
}

// uncheckedNote says that the pull wrote without the commit check and why,
// or is empty when every write was checked.
func (s *pullServices) uncheckedNote() string {
	if s.unchecked == "" {
		return ""
	}
	return "the voice profile was not available, so the translations were written without the commit check and no finding was recorded for them; " +
		"the pull still checked each one against its source (" + s.unchecked + ")"
}

// withNote is reason with note after it, when there is one.
func withNote(reason, note string) string {
	if note == "" {
		return reason
	}
	return reason + "; " + note
}

func newPullServices() *pullServices {
	return &pullServices{byLocale: map[string]*change.Service{}}
}

// uncheck reports whether err is the commit check failing for a voice profile
// this machine does not hold, and if so drops the services built so far, so
// the next one is built without the check.
func (s *pullServices) uncheck(err error) bool {
	if s.unchecked != "" || !errors.Is(err, host.ErrVoiceProfileNotFound) {
		return false
	}
	s.unchecked = err.Error()
	clear(s.byLocale)
	return true
}

// refusedEdition is one translation of a document the change service refused
// to write, or the pull gate held back (pullGate).
type refusedEdition struct {
	// match is the translation's match key (targetMatchKey), and block the
	// key the change service names its block by.
	match, block string
	reason       *change.Error
	// hold is set when the pull gate held the translation back, and reason
	// is then nil.
	hold *gateHold
	// left says why the pull left the whole file as it is, and is empty for
	// a translation refused for itself.
	left string
}

// why is the reason the translation was not written.
func (r refusedEdition) why() string {
	switch {
	case r.left != "":
		return r.left
	case r.hold != nil:
		return r.hold.Error()
	default:
		return r.reason.Error()
	}
}

// editionBlocks names the blocks of itemName that hold a translation into
// locale, by the key the change service names each block by: the
// translations a written file of that language holds.
func (c *Connector) editionBlocks(ctx context.Context, services *pullServices, itemName, locale string) ([]string, error) {
	svc, err := c.pullService(ctx, services, locale, nil)
	if err != nil {
		return nil, err
	}
	key := model.EditionKey{Locale: model.LocaleID(locale)}
	var keys []string
	_, err = svc.ReadEach(ctx, change.ReadRequest{Doc: itemName, Editions: []model.EditionKey{key}}, func(b *model.Block, r change.BlockRead) error {
		if e, ok := b.Edition(key); ok && hasText(e.Runs) {
			keys = append(keys, r.Ref.Block)
		}
		return nil
	})
	return keys, err
}

// pullService is the change service the translations into locale are
// written through. media are the locale variants of a document's media, which
// the writer substitutes as it writes; a document with none shares its
// language's service, built once per pull and kept in services.
func (c *Connector) pullService(ctx context.Context, services *pullServices, locale string, media []MediaReplacement) (*change.Service, error) {
	if svc := services.byLocale[locale]; svc != nil && len(media) == 0 {
		return svc, nil
	}
	opts := host.ChangeServiceOptions{
		Project: c.project.RecipePath(), Origin: history.OriginPull, TargetLocale: model.LocaleID(locale), Materialize: true,
		Unchecked: services.unchecked != "", Made: services.made,
	}
	if len(media) > 0 {
		opts.WriterHook = func(w format.DataFormatWriter) {
			if mrs, ok := w.(MediaReplacementSetter); ok {
				for _, mr := range media {
					mrs.SetMediaReplacement(mr.ZipPath, mr.Media)
				}
			}
		}
	}
	svc, err := c.app.ChangeService(ctx, opts)
	if err != nil {
		return nil, err
	}
	if len(media) == 0 {
		services.byLocale[locale] = svc
	}
	return svc, nil
}

// applyPull applies set to the translation into locale, through svc. When the
// commit check cannot read the voice profile, it applies set again through a
// service with no check (pullServices.uncheck).
func (c *Connector) applyPull(ctx context.Context, services *pullServices, svc *change.Service, locale string, media []MediaReplacement, set change.Set, made []host.StatedOrigin) (*change.Result, error) {
	as := host.WithChangeActor(host.WithStatedOrigins(host.WithStatedBases(ctx, set), made), pullActor)
	res, err := svc.Apply(as, set, pullActor)
	if err == nil || !services.uncheck(err) {
		return res, err
	}
	if svc, err = c.pullService(ctx, services, locale, media); err != nil {
		return nil, err
	}
	return svc.Apply(as, set, pullActor)
}

// pullEdition gives the translation of itemName into locale the runs targets
// holds for its blocks, through the change service. It reports whether the
// change service applied any, and the ones it refused. A change set with a
// refused operation writes nothing, so the refused operations are taken out
// and the rest is sent again. media are the locale variants of the document's
// media, which the writer substitutes as it writes (pullService).
//
// bases (pulledBases) says which source the venue made each translation
// from. A translation made from the source this checkout holds is recorded
// with that source as its basis, so it reads stale here once the source
// moves. Any other is recorded with none (host.WithStatedBases), because
// nothing says that it was made from that source. origins (pulledOrigins) has
// the maker of each one, for the record of the write (host.WithStatedOrigins).
// unsent, where given, leaves out what would replace a wording the venue never
// had (unsentHere).
func (c *Connector) pullEdition(ctx context.Context, services *pullServices, itemName, locale string, targets map[string][]model.Run, gate *pullGateFor, unsent unsentRule, bases map[string]pulledBasis, origins map[string]model.Origin, media []MediaReplacement) (bool, []refusedEdition, error) {
	svc, err := c.pullService(ctx, services, locale, media)
	if err != nil {
		return false, nil, err
	}
	key := model.EditionKey{Locale: model.LocaleID(locale)}
	// matches holds, for each operation, the match key of its translation.
	var ops []change.Op
	var matches []string
	var made []host.StatedOrigin
	var wordings []fileWording
	// A translation the pull gate holds back is never sent, so the block
	// keeps what the file holds for it.
	var refused []refusedEdition
	found, near := map[string]bool{}, []refusedEdition(nil)
	_, err = svc.ReadEach(ctx, change.ReadRequest{Doc: itemName, Editions: []model.EditionKey{key}}, func(b *model.Block, r change.BlockRead) error {
		match, own := gate.find(b)
		sent, ok := targets[match]
		if !ok {
			return nil
		}
		runs, hold := gate.admit(match, b, sent)
		var held []refusedEdition
		if hold != nil && !(hold.lagsBehind() && holdsWording(b, key, sent)) {
			held = []refusedEdition{{match: match, block: r.Ref.Block, hold: hold}}
		}
		if !own {
			near = append(near, held...)
			return nil
		}
		found[match] = true
		if hold != nil {
			refused = append(refused, held...)
			return nil
		}
		op := change.Op{
			Kind: change.KindSetContent, At: change.Ref{Doc: itemName, Block: r.Ref.Block, Edition: key},
			IfMatch: model.EditionRevision(b, key),
			Body:    &change.SetContent{Runs: runs},
		}
		if basis, known := bases[match]; known && basis.names(b, c.project.Recipe.Defaults.SourceLanguage) {
			op.Basis = r.Rev
		}
		if w, other := fileWordingOf(b, key, runs); other {
			w.op, w.unit, w.block = len(ops), gate.units[match], r.Ref.Block
			wordings = append(wordings, w)
		}
		ops = append(ops, op)
		matches = append(matches, match)
		made = append(made, host.StatedOrigin{At: op.At, Origin: origins[match]})
		return nil
	})
	if err != nil {
		return false, nil, err
	}
	for _, r := range near {
		if !found[r.match] {
			refused = append(refused, r)
		}
	}
	if unsent != nil && len(wordings) > 0 {
		holds, err := unsent(ctx, wordings)
		if err != nil {
			return false, nil, err
		}
		var held []refusedEdition
		ops, matches, held = withoutHeld(ops, matches, holds)
		refused = append(refused, held...)
	}
	for len(ops) > 0 {
		set := change.Set{Gate: change.GateReport, Note: "pull " + locale, Ops: ops}
		res, err := c.applyPull(ctx, services, svc, locale, media, set, made)
		if err != nil {
			return false, nil, err
		}
		if res.Status == change.SetApplied {
			return true, refused, nil
		}
		// A refused change set names each refused operation. When it names
		// none, or does not answer for every operation, it did not land for
		// another reason, such as an interrupted write. Each pass below takes
		// at least one operation out, so the loop ends.
		if len(res.Ops) != len(ops) {
			return false, nil, fmt.Errorf("the change set was %s", res.Status)
		}
		var rest []change.Op
		var restMatches []string
		for i, r := range res.Ops {
			if r.Status == change.OpRefused && r.Error != nil {
				refused = append(refused, refusedEdition{match: matches[i], block: ops[i].At.Block, reason: r.Error})
				continue
			}
			rest, restMatches = append(rest, ops[i]), append(restMatches, matches[i])
		}
		if len(rest) == len(ops) {
			return false, nil, fmt.Errorf("the change set was %s", res.Status)
		}
		ops, matches = rest, restMatches
	}
	return false, refused, nil
}
