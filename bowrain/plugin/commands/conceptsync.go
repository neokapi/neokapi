package commands

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/graph"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/ref/refcache"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/config"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	bconn "github.com/neokapi/neokapi/host/venue/source"
	"github.com/neokapi/neokapi/host/venue/transfer"
	"github.com/neokapi/neokapi/terms"
	"golang.org/x/sync/errgroup"
)

// conceptsync.go folds the workspace knowledge graph into the project sync. A
// pull fetches the workspace's governed concepts and relations into the
// project's bound terms and records a baseline in the sync cache. A push
// reconciles local terms edits against that baseline. Ordinary edits apply
// directly: definitions, notes, new proposed terms and non-governed relations.
// Governed edits travel as one change-set on the reviewed path: a term banned
// or promoted, a forbidden status removed, a REPLACED_BY relation added or
// removed, a concept deleted. Both ride the push (apiclient.TermsEdits), and the server applies
// them in the transaction that stores the content.

const (
	// conceptPullPageSize is the page size used when paginating the workspace
	// concept search during a concept pull.
	conceptPullPageSize = 200

	// conceptPullRelationConcurrency bounds the number of concurrent relation
	// fetches issued to a server that answers for one concept at a time.
	conceptPullRelationConcurrency = 8
)

// Change-set op type wire strings (mirror knowledge.OpType; the plugin module
// cannot import the server-side knowledge package, so the stable wire strings
// are declared here).
const (
	opConceptCreate  = "concept.create"
	opConceptUpdate  = "concept.update"
	opConceptDelete  = "concept.delete"
	opTermAdd        = "term.add"
	opTermRemove     = "term.remove"
	opTermStatus     = "term.status"
	opRelationAdd    = "relation.add"
	opRelationRemove = "relation.remove"
)

// ---------------------------------------------------------------------------
// Change-set op payloads (mirror knowledge.*Payload JSON shapes)
// ---------------------------------------------------------------------------

type termStatusPayload struct {
	ConceptID string `json:"concept_id"`
	Locale    string `json:"locale"`
	Text      string `json:"text"`
	From      string `json:"from"`
	To        string `json:"to"`
}

type conceptCreatePayload struct {
	Concept termtypes.Concept `json:"concept"`
}

type conceptUpdatePayload struct {
	ConceptID      string `json:"concept_id"`
	DoNotTranslate *bool  `json:"do_not_translate,omitempty"`
}

type conceptDeletePayload struct {
	ConceptID string `json:"concept_id"`
}

type termAddPayload struct {
	ConceptID string         `json:"concept_id"`
	Term      termtypes.Term `json:"term"`
}

type termRemovePayload struct {
	ConceptID string `json:"concept_id"`
	Locale    string `json:"locale"`
	Text      string `json:"text"`
	From      string `json:"from"`
}

type relationAddPayload struct {
	Relation termtypes.ConceptRelation  `json:"relation"`
	Replaces *termtypes.ConceptRelation `json:"replaces,omitempty"`
}

type relationRemovePayload struct {
	RelationID string                     `json:"relation_id"`
	Relation   *termtypes.ConceptRelation `json:"relation,omitempty"`
}

// ---------------------------------------------------------------------------
// Results
// ---------------------------------------------------------------------------

// PullConceptsResult holds the counts a concept pull reports, plus what it
// left on the project's context record.
type PullConceptsResult struct {
	Concepts  int
	Terms     int
	Relations int
	// Recorded is the id of the context operation the pull left in the
	// project's history, empty when the workspace's terminology stood where
	// this checkout last saw it.
	Recorded string
	// TermsRef is the terms component of the ref the server published for this
	// workspace at the moment of the pull. It is what a later governed push
	// asserts, and what replaces asking a timestamp whether a snapshot is
	// still current. Empty when the server did not publish one.
	TermsRef string
}

// PushConceptsResult holds what a push's terminology part applied directly
// versus proposed through a change-set. ConceptsApplied/RelationsApplied are
// the ordinary edits that took effect; ConceptsProposed is the number of governed ops bundled
// into ChangesetID (with ChangesetURL a best-effort link to review it). DryRun
// reports a dry-run plan rather than executed work, and Pending edits the
// server has not yet confirmed applying.
type PushConceptsResult struct {
	ConceptsApplied  int
	RelationsApplied int
	ConceptsProposed int
	ChangesetID      string
	ChangesetURL     string
	// ChangesetUnchanged: the proposed ops were identical to the change-set
	// already in review, so ChangesetID names that one and nothing new was
	// created.
	ChangesetUnchanged bool
	// Suggested counts the direct edits the server saved as suggestions.
	Suggested int
	// Waiting names the governed terms whose change waits for review in
	// the change-set: it takes effect when the change-set merges.
	Waiting []string
	DryRun  bool
	Pending bool
}

// conceptPushOrigin is the origin every kapi-push concept change-set carries;
// the server admits one open change-set per origin.
const conceptPushOrigin = "kapi-push/concepts"

// ---------------------------------------------------------------------------
// Pull
// ---------------------------------------------------------------------------

// PullConcepts paginates the workspace concept search, fetches the typed
// relations touching the pulled concepts, writes them into tb (refreshing by
// concept ID), and returns the counts plus a baseline snapshot the caller
// records in the sync cache so a later push can diff against it. When dryRun is
// set it fetches and counts but writes nothing.
//
// The store is where terminology arrives and where every term-aware command
// reads it, so the pull ends there. The project's context history gets a line
// for the arrival, which conceptPull records once it has the project in hand.
//
// others reads the project's terms as the log holds them without what the
// checkout changed and has not pushed. The pull makes what the workspace changed
// since in the store, so the checkout's own edits stay. It is read once the
// server has answered, so an edit made meanwhile stays too. Nil is a store
// whose writes no log holds, which takes the workspace's records as they are.
//
// tb is the project's terms store, handed in rather than opened: it is a schema
// of the project's one store, and the handle belongs to the caller's App.
func PullConcepts(ctx context.Context, client *apiclient.Client, tb terms.Store, others func(context.Context) (*projector.Theirs, error), dryRun bool) (*PullConceptsResult, *bproject.ConceptBaseline, error) {
	concepts, kept, err := fetchServerConcepts(ctx, client)
	if err != nil {
		return nil, nil, err
	}

	res := &PullConceptsResult{Relations: len(kept)}
	for _, c := range concepts {
		res.Concepts++
		res.Terms += len(c.Terms)
	}

	if !dryRun {
		var theirs *projector.Theirs
		if others != nil {
			if theirs, err = others(ctx); err != nil {
				return nil, nil, err
			}
		}
		if err := writeConceptsToTerms(ctx, tb, concepts, kept, theirs); err != nil {
			return nil, nil, err
		}
		// The terms component the workspace stands at, taken from the server
		// rather than folded from what was just fetched. The two ought to
		// agree, and asking removes the "ought": a client-side fold that
		// disagreed by one relation would refuse every later governed push
		// with a conflict nobody could find. Best-effort, a server too old to
		// publish a ref leaves the component unobserved, and an unobserved
		// component asserts nothing.
		if current, rerr := client.Ref(ctx); rerr == nil {
			res.TermsRef = current.Terms
		}
	}

	return res, buildBaseline(concepts, kept), nil
}

// fetchServerConcepts reads the workspace's governed terminology without
// touching the local store: every concept that applies in the client's
// project, plus the typed relations whose endpoints were pulled (the terms
// store rejects dangling edges). A term another project of the workspace
// keeps is not part of the answer.
//
// Split out of PullConcepts so a PUSH can ask the same question. Terminology is
// recipe-owned (the local store is the authority) so the only thing a push
// needs from the server is what it already holds, to avoid proposing something
// twice. That is a re-askable fact, not state the client must have persisted.
func fetchServerConcepts(ctx context.Context, client *apiclient.Client) ([]termtypes.Concept, []termtypes.ConceptRelation, error) {
	known := map[string]bool{}
	var (
		concepts   []termtypes.Concept
		conceptIDs []string
	)

	offset := 0
	for {
		page, err := client.ListConcepts(ctx, apiclient.ListConceptsParams{
			Project: client.ProjectID(),
			Offset:  offset,
			Limit:   conceptPullPageSize,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("list workspace concepts: %w", err)
		}
		if len(page.Concepts) == 0 {
			break
		}
		for _, ci := range page.Concepts {
			c := conceptInfoToConcept(ci)
			concepts = append(concepts, c)
			known[c.ID] = true
			conceptIDs = append(conceptIDs, c.ID)
		}
		offset += len(page.Concepts)
		if offset >= page.TotalCount || len(page.Concepts) < conceptPullPageSize {
			break
		}
	}

	relations, all, err := client.ListRelations(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list workspace relations: %w", err)
	}
	if !all {
		if relations, err = fetchConceptRelations(ctx, client, conceptIDs); err != nil {
			return nil, nil, err
		}
	}
	// Keep only edges whose endpoints were pulled (the terms store rejects dangling
	// relations), in one order.
	kept := make([]termtypes.ConceptRelation, 0, len(relations))
	for _, rel := range relations {
		if known[rel.SourceID] && known[rel.TargetID] {
			kept = append(kept, rel)
		}
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].ID < kept[j].ID })
	return concepts, kept, nil
}

// writeConceptsToTerms makes in the project's terms store what the workspace
// changed in its concepts and relations since the log last saw them
// (projector.Theirs.Take). Relations are added after all concepts so the
// store's referential check (both endpoints must exist) is satisfied. What the
// store already holds is not written again: each write is recorded in the
// project's log.
//
// It neither opens nor closes: the store is a schema of the project's one store
// and the App owns the pool, so closing it here would take the content memory,
// the block cache and the working set with it.
func writeConceptsToTerms(ctx context.Context, tb terms.Store, concepts []termtypes.Concept, relations []termtypes.ConceptRelation, theirs *projector.Theirs) error {
	if tb == nil {
		return errors.New("write concepts: the project has no terms store")
	}
	// The concepts the checkout removed and the workspace has not changed.
	removed := map[string]bool{}
	for _, c := range concepts {
		at, held, err := tb.GetConcept(ctx, c.ID)
		if err != nil {
			return fmt.Errorf("read concept %s: %w", c.ID, err)
		}
		var here *termtypes.Concept
		if held {
			here = &at
		}
		taken, changed, err := theirs.Take(here, c)
		if err != nil {
			return fmt.Errorf("take in concept %s: %w", c.ID, err)
		}
		if !changed {
			removed[c.ID] = !held
			continue
		}
		if err := tb.AddConcept(ctx, taken); err != nil {
			return fmt.Errorf("write concept %s: %w", c.ID, err)
		}
	}
	local, err := tb.ListRelations(ctx, nil)
	if err != nil {
		return fmt.Errorf("list local relations: %w", err)
	}
	held := make(map[string]termtypes.ConceptRelation, len(local))
	for _, rel := range local {
		held[rel.ID] = rel
	}
	for _, rel := range relations {
		if have, ok := held[rel.ID]; ok && sameRelation(have, rel) {
			continue
		}
		if removed[rel.SourceID] || removed[rel.TargetID] || theirs.KeepsRelation(rel, sameRelation) {
			continue
		}
		if err := tb.AddRelation(ctx, rel); err != nil {
			return fmt.Errorf("write relation %s: %w", rel.ID, err)
		}
	}
	return nil
}

// fetchConceptRelations fetches the typed relations touching every concept in
// conceptIDs from a server without the route for all relations
// (Client.ListRelations), using a bounded parallel fan-out, de-duplicated by
// relation ID.
func fetchConceptRelations(ctx context.Context, client *apiclient.Client, conceptIDs []string) ([]termtypes.ConceptRelation, error) {
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(conceptPullRelationConcurrency)

	var (
		mu        sync.Mutex
		seen      = map[string]bool{}
		relations []termtypes.ConceptRelation
	)

	for _, id := range conceptIDs {
		g.Go(func() error {
			rels, err := client.ListConceptRelations(ctx, id, "", "")
			if err != nil {
				return fmt.Errorf("list relations for concept %s: %w", id, err)
			}
			mu.Lock()
			defer mu.Unlock()
			for _, rel := range rels {
				if rel.ID == "" || seen[rel.ID] {
					continue
				}
				seen[rel.ID] = true
				relations = append(relations, rel)
			}
			return nil
		})
	}
	return relations, g.Wait()
}

// buildBaseline snapshots the pulled concepts + relations into the diff-relevant
// baseline recorded in the sync cache.
func buildBaseline(concepts []termtypes.Concept, relations []termtypes.ConceptRelation) *bproject.ConceptBaseline {
	b := &bproject.ConceptBaseline{
		Concepts:  make(map[string]bproject.BaselineConcept, len(concepts)),
		Relations: make(map[string]bproject.BaselineRelation, len(relations)),
	}
	for _, c := range concepts {
		b.Concepts[c.ID] = bproject.BaselineConcept{
			Domain: c.Domain, Definition: c.Definition, DoNotTranslate: c.DoNotTranslate,
			Terms: baselineTerms(venue.TermInfos(c.Terms)),
		}
	}
	for _, r := range relations {
		b.Relations[r.ID] = bproject.BaselineRelation{
			SourceID:     r.SourceID,
			TargetID:     r.TargetID,
			RelationType: r.RelationType,
			Note:         r.Note,
			Pulled:       &r,
		}
	}
	return b
}

// baselineTerms is a concept's terms as the baseline records them.
func baselineTerms(infos []apiclient.TermInfo) []bproject.BaselineTerm {
	var out []bproject.BaselineTerm
	for _, t := range infos {
		out = append(out, bproject.BaselineTerm(t))
	}
	return out
}

// baselineAfterPush is the baseline a project diffs against once the server
// applied edits: base with every direct edit the server holds under the id
// the push named. An edit waiting in a change-set or as a suggestion is left
// out, so the next push still carries it. It returns base when the server
// does not report what it holds, and nil for a project with no baseline,
// whose next push reads the workspace for one.
func baselineAfterPush(base *bproject.ConceptBaseline, edits *apiclient.TermsEdits, outcome *venue.PushTermsOutcome) *bproject.ConceptBaseline {
	if base == nil || edits.Empty() || outcome == nil || !outcome.KeepsIDs {
		return base
	}
	waits := make(map[string]bool, len(outcome.Suggested))
	for _, id := range outcome.Suggested {
		waits[id] = true
	}
	out := &bproject.ConceptBaseline{
		Concepts:  make(map[string]bproject.BaselineConcept, len(base.Concepts)+len(edits.Creates)),
		Relations: make(map[string]bproject.BaselineRelation, len(base.Relations)+len(edits.RelationAdds)),
	}
	maps.Copy(out.Concepts, base.Concepts)
	maps.Copy(out.Relations, base.Relations)
	for _, c := range edits.Creates {
		if !waits[c.ID] {
			out.Concepts[c.ID] = bproject.BaselineConcept{Domain: c.Domain, Definition: c.Definition, Terms: baselineTerms(c.Terms)}
		}
	}
	for _, u := range edits.Updates {
		if !waits[u.ConceptID] {
			// The terms an update carries keep the status a change-set has yet
			// to change, so what it proposes stays a difference.
			held := out.Concepts[u.ConceptID]
			held.Domain, held.Definition, held.Terms = u.Concept.Domain, u.Concept.Definition, baselineTerms(u.Concept.Terms)
			out.Concepts[u.ConceptID] = held
		}
	}
	for _, a := range edits.RelationAdds {
		if r := a.Relation; !waits[r.ID] {
			out.Relations[r.ID] = bproject.BaselineRelation{
				SourceID: a.SourceID, TargetID: r.TargetID, RelationType: r.RelationType, Note: r.Note,
				Pulled: &termtypes.ConceptRelation{
					ID: r.ID, SourceID: a.SourceID, TargetID: r.TargetID, RelationType: r.RelationType, Note: r.Note, Validity: r.Validity,
				},
			}
		}
	}
	for _, r := range edits.RelationRemoves {
		if !waits[r.RelationID] {
			delete(out.Relations, r.RelationID)
		}
	}
	return out
}

// advanceConceptBaseline records on conn, which saves it when it closes, what
// the server confirmed of a push's terminology edits. A push the server has
// not confirmed yet changes nothing: the next push sends the edits again
// under the same ids, and the server holds them already.
func advanceConceptBaseline(proj *bproject.Project, conn *bconn.Connector, edits *apiclient.TermsEdits, pr *transfer.PushResult) {
	if edits.Empty() || pr.DryRun || pr.PartsPending || pr.Terms == nil {
		return
	}
	base := bproject.LoadSyncCache(proj.Layout).ConceptBaseline
	if base == nil {
		return
	}
	conn.SetConceptBaseline(baselineAfterPush(base, edits, pr.Terms))
}

// conceptInfoToConcept maps a server concept DTO into the framework terms
// concept type, parsing the RFC3339 timestamps.
func conceptInfoToConcept(ci apiclient.ConceptInfo) termtypes.Concept {
	concept := termtypes.Concept{
		ID:             ci.ID,
		ProjectID:      ci.ProjectID,
		Domain:         ci.Domain,
		Definition:     ci.Definition,
		Properties:     ci.Properties,
		DoNotTranslate: ci.DoNotTranslate,
		Advisory:       ci.Advisory,
		Source:         ci.Source,
		Terms:          make([]termtypes.Term, len(ci.Terms)),
	}
	for i, t := range ci.Terms {
		concept.Terms[i] = t.Term()
	}
	if ts, err := time.Parse(time.RFC3339, ci.CreatedAt); err == nil {
		concept.CreatedAt = ts
	}
	if ts, err := time.Parse(time.RFC3339, ci.UpdatedAt); err == nil {
		concept.UpdatedAt = ts
	}
	return concept
}

// ---------------------------------------------------------------------------
// Push
// ---------------------------------------------------------------------------

// PlanConcepts classifies the project's terminology edits against the
// workspace baseline: ordinary edits that apply directly, and governed ones
// bundled into one proposal. It returns nil when tb is nil or nothing changed.
// When no baseline was pulled yet it reads the workspace's terminology to
// establish one (seedBaseline), so an empty workspace makes every local
// concept a create, and a push from a project that never pulled removes
// nothing.
//
// expectedTerms is the terms component of the ref this project last observed,
// carried on the proposal. The plan is a DIFF against the baseline, so a
// workspace whose terminology moved since makes every governed op a proposal
// about a state that no longer exists, and the server refuses the push.
func PlanConcepts(ctx context.Context, client *apiclient.Client, tb terms.Store, baseline *bproject.ConceptBaseline, expectedTerms string) (*apiclient.TermsEdits, error) {
	if tb == nil {
		return nil, nil
	}
	local, err := tb.Concepts(ctx)
	if err != nil {
		return nil, fmt.Errorf("read local concepts: %w", err)
	}
	localRels, err := tb.ListRelations(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("read local relations: %w", err)
	}
	if baseline == nil {
		serverConcepts, serverRels, err := fetchServerConcepts(ctx, client)
		if err != nil {
			return nil, fmt.Errorf("read workspace terminology to seed against: %w", err)
		}
		local, baseline = seedBaseline(local, localRels, serverConcepts, serverRels)
	}

	plan, err := buildPushPlan(local, localRels, baseline)
	if err != nil {
		return nil, err
	}
	if plan.isEmpty() {
		return nil, nil
	}
	name := "kapi push " + time.Now().UTC().Format("2006-01-02 15:04")
	desc := fmt.Sprintf("Governed terminology edits proposed by kapi push: %d operation(s).", len(plan.governed))
	return plan.edits(name, desc, expectedTerms), nil
}

// seedBaseline is what a project that never pulled diffs against: what the
// workspace holds of the concepts and relations the project has too. Nothing
// says the project removed what it lacks, since it never had it. So the rest
// of the workspace is left out, and each concept both hold is returned with
// the values only the workspace has.
func seedBaseline(local []termtypes.Concept, localRels []termtypes.ConceptRelation, server []termtypes.Concept, serverRels []termtypes.ConceptRelation) ([]termtypes.Concept, *bproject.ConceptBaseline) {
	held := make(map[string]termtypes.Concept, len(server))
	for _, c := range server {
		held[c.ID] = c
	}
	merged := make([]termtypes.Concept, 0, len(local))
	var shared []termtypes.Concept
	for _, c := range local {
		if at, ok := held[c.ID]; ok {
			shared = append(shared, at)
			c = fillConcept(c, at)
		}
		merged = append(merged, c)
	}
	here := make(map[string]bool, len(localRels))
	for _, r := range localRels {
		here[r.ID] = true
	}
	var rels []termtypes.ConceptRelation
	for _, r := range serverRels {
		if here[r.ID] {
			rels = append(rels, r)
		}
	}
	return merged, buildBaseline(shared, rels)
}

// fillConcept is c with each value it leaves empty, and each term it lacks,
// taken from what the workspace holds.
func fillConcept(c, held termtypes.Concept) termtypes.Concept {
	c.Domain = cmp.Or(c.Domain, held.Domain)
	c.Definition = cmp.Or(c.Definition, held.Definition)
	c.DoNotTranslate = c.DoNotTranslate || held.DoNotTranslate
	at := make(map[termtypes.TermKey]int, len(c.Terms))
	c.Terms = slices.Clone(c.Terms)
	for i, t := range c.Terms {
		at[termIdentity(t)] = i
	}
	for _, h := range held.Terms {
		i, ok := at[termIdentity(h)]
		if !ok {
			c.Terms = append(c.Terms, h)
			continue
		}
		t := &c.Terms[i]
		t.PartOfSpeech = cmp.Or(t.PartOfSpeech, h.PartOfSpeech)
		t.Gender = cmp.Or(t.Gender, h.Gender)
		t.Note = cmp.Or(t.Note, h.Note)
		t.CompetitorTerm = t.CompetitorTerm || h.CompetitorTerm
		if len(t.Forms) == 0 {
			t.Forms = h.Forms
		}
		t.Exact = t.Exact || h.Exact
		if t.Validity == nil {
			t.Validity = h.Validity
		}
	}
	return c
}

// pushPlan is the classified diff a concept push executes: ordinary edits that
// go up directly, plus governed ops bundled into one change-set.
type pushPlan struct {
	creates    []apiclient.CreateConceptParams // ordinary new concepts
	updates    []conceptUpdate                 // ordinary edits to existing concepts
	relAdds    []relationAdd                   // ordinary relation adds
	relRemoves []relationRemove                // relation removes
	governed   []apiclient.ChangeSetOpInput    // governed ops → change-set
}

type conceptUpdate struct {
	conceptID string
	params    apiclient.UpdateConceptParams
	changes   []venue.FieldChange
}

type relationAdd struct {
	sourceID string
	params   apiclient.AddRelationParams
}

type relationRemove struct {
	sourceID   string
	relationID string
}

func (p pushPlan) isEmpty() bool {
	return len(p.creates) == 0 && len(p.updates) == 0 &&
		len(p.relAdds) == 0 && len(p.relRemoves) == 0 && len(p.governed) == 0
}

// edits renders the plan as the terminology part of a push. The governed ops
// become one proposal named name, under the origin every kapi-push concept
// change-set carries.
func (p pushPlan) edits(name, desc, expectedTerms string) *apiclient.TermsEdits {
	e := &apiclient.TermsEdits{Creates: p.creates}
	for _, u := range p.updates {
		e.Updates = append(e.Updates, apiclient.ConceptEdit{ConceptID: u.conceptID, Concept: u.params, Changes: u.changes})
	}
	for _, a := range p.relAdds {
		e.RelationAdds = append(e.RelationAdds, apiclient.RelationEdit{SourceID: a.sourceID, Relation: a.params})
	}
	for _, r := range p.relRemoves {
		e.RelationRemoves = append(e.RelationRemoves, apiclient.RelationRemoval{SourceID: r.sourceID, RelationID: r.relationID})
	}
	if len(p.governed) > 0 {
		e.Proposal = &apiclient.TermsProposal{
			Name:             name,
			Description:      desc,
			Origin:           conceptPushOrigin,
			Ops:              p.governed,
			ExpectedTermsRef: expectedTerms,
		}
	}
	return e
}

// buildPushPlan classifies every local concept/relation change against the
// baseline. The classification is precise and never silently clobbers a governed
// edit: a governed term transition, a governed term add/remove, a REPLACED_BY
// relation, a concept create carrying a governed term, and a concept delete all
// become change-set ops, while the ordinary remainder goes up directly. An
// ordinary concept update keeps any governed terms pinned to their baseline
// status so the direct PUT never entails a governed transition the server would
// refuse with a 409.
func buildPushPlan(local []termtypes.Concept, localRels []termtypes.ConceptRelation, baseline *bproject.ConceptBaseline) (pushPlan, error) {
	var plan pushPlan

	localByID := make(map[string]termtypes.Concept, len(local))
	localIDs := make([]string, 0, len(local))
	for _, c := range local {
		localByID[c.ID] = c
		localIDs = append(localIDs, c.ID)
	}
	sort.Strings(localIDs)

	for _, id := range localIDs {
		c := localByID[id]
		base, inBaseline := baseline.Concepts[id]
		if !inBaseline {
			// A new local concept. One with a forbidden or preferred term, a
			// rival's name or the do-not-translate flag is governed and goes
			// through a change-set as a whole. Any other is created directly.
			if terms.GovernedCreate(c.Terms) || c.DoNotTranslate {
				plan.governed = append(plan.governed, newOp(opConceptCreate, conceptCreatePayload{Concept: c}))
			} else {
				plan.creates = append(plan.creates, apiclient.CreateConceptParams{
					ID:         c.ID,
					ProjectID:  c.ProjectID,
					Domain:     c.Domain,
					Definition: c.Definition,
					Terms:      venue.TermInfos(c.Terms),
				})
			}
			continue
		}

		govOps, ordinaryTerms := diffConceptTerms(id, c, base)
		plan.governed = append(plan.governed, govOps...)
		// Setting or clearing do-not-translate is governed: it travels as a
		// concept.update op in the change-set, never on the ordinary update.
		if c.DoNotTranslate != base.DoNotTranslate {
			flag := c.DoNotTranslate
			plan.governed = append(plan.governed, newOp(opConceptUpdate, conceptUpdatePayload{ConceptID: id, DoNotTranslate: &flag}))
		}
		changes, err := ordinaryChanges(c, base, ordinaryTerms)
		if err != nil {
			return pushPlan{}, fmt.Errorf("compare concept %s with the last pull: %w", id, err)
		}
		if len(changes) > 0 {
			plan.updates = append(plan.updates, conceptUpdate{
				conceptID: id,
				params: apiclient.UpdateConceptParams{
					Domain:     c.Domain,
					Definition: c.Definition,
					Terms:      venue.TermInfos(ordinaryTerms),
				},
				changes: changes,
			})
		}
	}

	// Concepts present in the baseline but gone locally → governed delete.
	for _, id := range baseline.SortedConceptIDs() {
		if _, ok := localByID[id]; !ok {
			plan.governed = append(plan.governed, newOp(opConceptDelete, conceptDeletePayload{ConceptID: id}))
		}
	}

	adds, removes, relGov := diffRelations(localRels, baseline)
	plan.relAdds = adds
	plan.relRemoves = removes
	plan.governed = append(plan.governed, relGov...)

	return plan, nil
}

// diffConceptTerms classifies the term-level changes of an existing concept. It
// returns the governed ops and the terms list an ordinary update PUT carries.
// The list never entails a governed transition. A term with a pending governed
// transition keeps its baseline status, with ordinary metadata edits applied.
// A governed term add is left out, since it rides a term.add op. A governed
// term removal keeps the term, which the change-set's term.remove op removes. A
// term whose validity or competitor mark changed stays as it was pulled, and so
// does one under a rule whose case or forms changed.
func diffConceptTerms(conceptID string, local termtypes.Concept, base bproject.BaselineConcept) ([]apiclient.ChangeSetOpInput, []termtypes.Term) {
	baseByID := make(map[termtypes.TermKey]bproject.BaselineTerm, len(base.Terms))
	for _, bt := range base.Terms {
		baseByID[bt.TermIdentity()] = bt
	}
	localByID := make(map[termtypes.TermKey]termtypes.Term, len(local.Terms))
	for _, lt := range local.Terms {
		localByID[termIdentity(lt)] = lt
	}

	var govOps []apiclient.ChangeSetOpInput
	ordinary := make([]termtypes.Term, 0, len(local.Terms))
	kept := local.DoNotTranslate || base.DoNotTranslate

	for _, lt := range local.Terms {
		bt, inBase := baseByID[termIdentity(lt)]
		var pulled []termtypes.Term
		if inBase {
			pulled = append(pulled, baselineTermToTerm(bt))
		}
		switch {
		case !inBase && terms.IsGovernedTerm(lt):
			govOps = append(govOps, newOp(opTermAdd, termAddPayload{ConceptID: conceptID, Term: lt}))
			continue
		case inBase && terms.IsGovernedTransition(model.TermStatus(bt.Status), lt.Status):
			govOps = append(govOps, newOp(opTermStatus, termStatusPayload{
				ConceptID: conceptID,
				Locale:    string(lt.Locale),
				Text:      lt.Text,
				From:      bt.Status,
				To:        string(lt.Status),
			}))
			lt.Status = model.TermStatus(bt.Status)
		}
		// What is still governed is where or when the term applies, that it is
		// a rival's name, or the case and the forms of a term under a rule.
		// No direct edit changes that. The context ledger carries it, and the
		// server judges it there.
		// A change of the do-not-translate flag is an op of its own, so the flag
		// stands on both sides here.
		if terms.GovernedEdit(termtypes.Concept{DoNotTranslate: kept, Terms: pulled}, termtypes.Concept{DoNotTranslate: kept, Terms: []termtypes.Term{lt}}) != "" {
			ordinary = append(ordinary, pulled...)
			continue
		}
		ordinary = append(ordinary, lt)
	}

	// Keep the original term in the direct update until removal is approved.
	for _, bt := range base.Terms {
		if _, ok := localByID[bt.TermIdentity()]; ok {
			continue
		}
		if terms.IsGovernedTerm(baselineTermToTerm(bt)) {
			govOps = append(govOps, newOp(opTermRemove, termRemovePayload{
				ConceptID: conceptID,
				Locale:    bt.Locale,
				Text:      bt.Text,
				From:      bt.Status,
			}))
			ordinary = append(ordinary, baselineTermToTerm(bt))
		}
	}

	return govOps, ordinary
}

// diffRelations classifies relation changes. Adding a REPLACED_BY relation or
// removing one is governed, and a removal names the relation the last pull
// held. Every other add and removal is ordinary and goes up directly.
// Relations are matched by ID. A change
// to a relation the workspace holds is proposed when the relation is
// REPLACED_BY before or after it, and names the content it replaces. A change
// to any other relation is not sent.
func diffRelations(local []termtypes.ConceptRelation, baseline *bproject.ConceptBaseline) ([]relationAdd, []relationRemove, []apiclient.ChangeSetOpInput) {
	localByID := make(map[string]termtypes.ConceptRelation, len(local))
	localIDs := make([]string, 0, len(local))
	for _, r := range local {
		if r.ID == "" {
			continue
		}
		localByID[r.ID] = r
		localIDs = append(localIDs, r.ID)
	}
	sort.Strings(localIDs)

	var (
		adds    []relationAdd
		removes []relationRemove
		gov     []apiclient.ChangeSetOpInput
	)

	for _, id := range localIDs {
		r := localByID[id]
		if held, ok := baseline.Relations[id]; ok {
			if was := held.Pulled; was != nil && !sameRelation(*was, r) &&
				(was.RelationType == graph.LabelReplacedBy || r.RelationType == graph.LabelReplacedBy) {
				gov = append(gov, newOp(opRelationAdd, relationAddPayload{Relation: r, Replaces: was}))
			}
			continue
		}
		if r.RelationType == graph.LabelReplacedBy {
			gov = append(gov, newOp(opRelationAdd, relationAddPayload{Relation: r}))
			continue
		}
		adds = append(adds, relationAdd{
			sourceID: r.SourceID,
			params: apiclient.AddRelationParams{
				ID:           r.ID,
				TargetID:     r.TargetID,
				RelationType: r.RelationType,
				Note:         r.Note,
				Validity:     r.Validity,
			},
		})
	}

	baseIDs := make([]string, 0, len(baseline.Relations))
	for id := range baseline.Relations {
		baseIDs = append(baseIDs, id)
	}
	sort.Strings(baseIDs)
	for _, id := range baseIDs {
		if _, ok := localByID[id]; ok {
			continue
		}
		br := baseline.Relations[id]
		if br.RelationType == graph.LabelReplacedBy {
			gov = append(gov, newOp(opRelationRemove, relationRemovePayload{RelationID: id, Relation: br.Pulled}))
			continue
		}
		removes = append(removes, relationRemove{sourceID: br.SourceID, relationID: id})
	}

	return adds, removes, gov
}

// sameRelation reports whether two relations with one id say the same.
func sameRelation(a, b termtypes.ConceptRelation) bool {
	return a.SourceID == b.SourceID && a.TargetID == b.TargetID &&
		a.RelationType == b.RelationType && a.Note == b.Note && sameValidity(a.Validity, b.Validity)
}

// sameValidity reports whether two windows hold at the same times and tags. A
// window that limits nothing is the same as none.
func sameValidity(a, b *graph.Validity) bool {
	var x, y graph.Validity
	if a != nil {
		x = *a
	}
	if b != nil {
		y = *b
	}
	return sameInstant(x.ValidFrom, y.ValidFrom) && sameInstant(x.ValidTo, y.ValidTo) && maps.Equal(x.Tags, y.Tags)
}

// sameInstant compares two times as the workspace stores them, to the
// microsecond.
func sameInstant(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Truncate(time.Microsecond).Equal(b.Truncate(time.Microsecond))
}

// ---------------------------------------------------------------------------
// Project wrappers (skip-aware)
// ---------------------------------------------------------------------------

// conceptPull runs the project-level concept pull. It builds the workspace
// knowledge client, returning nil when the project is not claimed into a
// workspace or has no auth, and pulls into the bound terms. The caller hands
// the returned baseline to the sync connector via SetConceptBaseline, so the
// connector's single Close() persists it with the block-sync state. A fetch
// error is returned; a skip is not. The returned baseline is nil on a dry run (nothing was written, so a
// later push must not diff against it) and nil on a skip.
//
// conceptPull deliberately does NOT write the sync cache itself: the sync
// connector owns the in-memory cache and flushes it once on Close, so a separate
// load-mutate-save here would be clobbered by that deferred Close (the connector
// re-saves its own copy, which never carried the baseline). Returning the
// baseline keeps the connector the single writer of the cache.
func conceptPull(ctx context.Context, proj *bproject.Project, dryRun bool) (*PullConceptsResult, *bproject.ConceptBaseline, error) {
	client, err := knowledgeClient(proj)
	if err != nil {
		return nil, nil, err
	}
	if client == nil {
		return nil, nil, nil
	}
	tb, err := projectTerms(ctx, proj)
	if err != nil {
		return nil, nil, err
	}
	// Read before the server's answer, so a write the log receives while the
	// server answers counts as newer than the snapshot.
	position, err := logPosition(ctx)
	if err != nil {
		return nil, nil, err
	}
	before := bproject.LoadSyncCache(proj.Layout).ConceptBaseline
	var theirs *projector.Theirs
	others := func(ctx context.Context) (_ *projector.Theirs, err error) {
		theirs, err = theirTerms(ctx, proj)
		return theirs, err
	}
	res, baseline, err := PullConcepts(ctx, client, tb, others, dryRun)
	if err != nil {
		return nil, nil, err
	}
	if dryRun {
		return res, nil, nil
	}
	baseline.LogPosition = position
	if err := dropWithdrawnTerms(ctx, tb, before, baseline, theirs); err != nil {
		return nil, nil, err
	}
	// The project's log gains an operation for each term that changed here. A
	// fresh checkout that read the project's context already holds the
	// workspace's terms, so nothing arrived.
	after, err := logPosition(ctx)
	if err != nil {
		return nil, nil, err
	}
	if after == position {
		return res, baseline, nil
	}
	if err := recordConceptArrival(ctx, proj, res, before, baseline); err != nil {
		return nil, nil, err
	}
	return res, baseline, nil
}

// dropWithdrawnTerms removes the concepts and relations that the workspace
// withdrew since the last pull. Where the log already says that the others
// removed a concept, the store holds what the log lets stand.
func dropWithdrawnTerms(ctx context.Context, tb terms.Store, before, after *bproject.ConceptBaseline, theirs *projector.Theirs) error {
	if tb == nil || before == nil || after == nil {
		return nil
	}
	for _, id := range before.SortedConceptIDs() {
		if _, kept := after.Concepts[id]; kept || (theirs != nil && theirs.Concept(id) == nil) {
			continue
		}
		// The person may have deleted it already.
		if _, held, err := tb.GetConcept(ctx, id); err != nil {
			return fmt.Errorf("read withdrawn concept %s: %w", id, err)
		} else if !held {
			continue
		}
		if err := tb.DeleteConcept(ctx, id); err != nil {
			return fmt.Errorf("drop withdrawn concept %s: %w", id, err)
		}
	}
	for id := range before.Relations {
		if _, kept := after.Relations[id]; !kept {
			return dropWithdrawnRelations(ctx, tb, before, after)
		}
	}
	return nil
}

func dropWithdrawnRelations(ctx context.Context, tb terms.Store, before, after *bproject.ConceptBaseline) error {
	relations, err := tb.ListRelations(ctx, nil)
	if err != nil {
		return fmt.Errorf("list local relations: %w", err)
	}
	for _, relation := range relations {
		_, pulled := before.Relations[relation.ID]
		_, kept := after.Relations[relation.ID]
		if pulled && !kept {
			if err := tb.DeleteRelation(ctx, relation.ID); err != nil {
				return fmt.Errorf("drop withdrawn relation %s: %w", relation.ID, err)
			}
		}
	}
	return nil
}

// recordConceptArrival puts a line in the project's context history saying that
// the workspace's terminology arrived in the project's terms store.
//
// The actor is the workspace it came from, recorded as a tool: nobody at this
// keyboard decided any of it, and the decisions behind it were taken where the
// terminology is reviewed. A person reading `kapi context log` sees the arrival
// beside their own work and can tell the two apart.
//
// A pull that brought what the checkout already had records nothing. The
// nightly runs this every night, and a log growing a line a night for a
// workspace nobody edited would bury the entries a person wants to read.
func recordConceptArrival(ctx context.Context, proj *bproject.Project, res *PullConceptsResult, before, after *bproject.ConceptBaseline) error {
	if app == nil || res == nil || proj.Layout.RecipePath == "" {
		return nil
	}
	if (before == nil && res.Concepts == 0) || sameBaseline(before, after) {
		return nil
	}
	origin := proj.Recipe.Server.Workspace()
	op, err := app.RecordContextObservation(ctx, host.ContextObserveRequest{
		Actor:   optypes.Actor{Kind: optypes.ActorTool, Name: origin},
		Project: proj.Layout.RecipePath,
		Text:    contextop.ArrivalNote(origin, res.Concepts),
		// A record of what arrived, never a rule to keep.
		Import: &contextop.ImportSource{Source: contextop.ImportTerms, Count: res.Concepts},
	})
	if err != nil {
		return fmt.Errorf("record the terminology that arrived: %w", err)
	}
	res.Recorded = op.ID
	return nil
}

// sameBaseline reports whether two snapshots of a workspace's terminology say
// the same thing.
//
// Entry by entry rather than whole: the cached snapshot has been through JSON,
// where an empty map and an absent one are the same bytes, so a structural
// comparison would call two identical nights different.
func sameBaseline(a, b *bproject.ConceptBaseline) bool {
	if a == nil || b == nil {
		return false
	}
	if len(a.Concepts) != len(b.Concepts) || len(a.Relations) != len(b.Relations) {
		return false
	}
	for id, want := range a.Concepts {
		held, ok := b.Concepts[id]
		if !ok || !reflect.DeepEqual(want, held) {
			return false
		}
	}
	for id, want := range a.Relations {
		held, ok := b.Relations[id]
		if !ok || !reflect.DeepEqual(want, held) {
			return false
		}
	}
	return true
}

// conceptEdits plans the project-level terminology part of a push: it builds
// the workspace knowledge client (skipping silently, with nil, when the project
// is not workspace-claimed) and diffs the project's terms against the
// sync-cache baseline, reading the workspace's terminology for one when none
// was pulled yet. A change that reached the terms from another member
// (baselineWithArrivals) is not an edit of this checkout. Nil when nothing
// changed. A governed edit a reviewer declined is left out until it changes
// (leaveOutWithdrawn); the record it returns is what recordProposal saves once
// the server confirms the push.
func conceptEdits(ctx context.Context, proj *bproject.Project) (*apiclient.TermsEdits, *bproject.TermsProposal, error) {
	client, err := knowledgeClient(proj)
	if err != nil {
		return nil, nil, err
	}
	if client == nil {
		return nil, nil, nil
	}
	cache := bproject.LoadSyncCache(proj.Layout)
	tb, err := projectTermsIfAny(ctx, proj)
	if err != nil {
		return nil, nil, err
	}
	baseline, err := baselineWithArrivals(ctx, proj, cache.ConceptBaseline)
	if err != nil {
		return nil, nil, err
	}
	edits, err := PlanConcepts(ctx, client, tb, baseline, observedTermsRef(proj))
	if err != nil {
		return nil, nil, err
	}
	rec, err := withdrawnProposal(ctx, client, cache.TermsProposal)
	if err != nil {
		return nil, nil, err
	}
	leaveOutWithdrawn(edits, rec)
	if edits.Empty() {
		edits = nil
	}
	return edits, rec, nil
}

// recordProposal records on conn, which saves it when it closes, what a
// push the server confirmed proposed of the project's governed terms edits.
func recordProposal(conn *bconn.Connector, rec *bproject.TermsProposal, edits *apiclient.TermsEdits, pr *transfer.PushResult) {
	if pr.DryRun || pr.PartsPending {
		return
	}
	conn.SetTermsProposal(proposalAfterPush(rec, edits, pr.Terms))
}

// conceptResult is the report of a push's terminology part: what the server
// applied, or, when it has not confirmed the push yet or on a dry run, what
// the push carried. Nil when the push carried no terminology.
func conceptResult(proj *bproject.Project, outcome *venue.PushTermsOutcome, dryRun, pending bool) *PushConceptsResult {
	if outcome.Empty() {
		return nil
	}
	res := &PushConceptsResult{
		ConceptsApplied:    outcome.ConceptsApplied,
		RelationsApplied:   outcome.RelationsApplied,
		ConceptsProposed:   outcome.ConceptsProposed,
		ChangesetID:        outcome.ChangesetID,
		ChangesetUnchanged: outcome.ChangesetUnchanged,
		Suggested:          len(outcome.Suggested),
		Waiting:            outcome.Waiting,
		DryRun:             dryRun,
		Pending:            pending && !dryRun,
	}
	if res.ChangesetID != "" {
		res.ChangesetURL = changesetURL(proj, res.ChangesetID)
	}
	return res
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// knowledgeClient builds the workspace knowledge client for a terminology
// fold, returning (nil, nil) for the conditions under which there is genuinely
// nothing to sync with, and an error for every condition under which there is
// something and we could not reach it.
//
// The two legitimate skips:
//
//   - The project is not claimed into a workspace (ErrNotWorkspaceClaimed). There is no
//     workspace graph; the recipe is the whole of its terminology.
//   - The project syncs by claim token. The graph is workspace-scoped and a
//     claim token addresses one project, so a push with a claim token cannot
//     read it (see NewKnowledgeClient).
//
// Everything else (an absent credential, a token minted for another server)
// is a failure and must be returned as one. Swallowed with `return nil, nil`,
// it lets a push carry every block and none of the terminology while reporting
// success.
func knowledgeClient(proj *bproject.Project) (*apiclient.Client, error) {
	if bproject.LoadSyncCache(proj.Layout).ClaimToken != "" {
		return nil, nil
	}
	client, err := bconn.NewKnowledgeClient(proj)
	switch {
	case errors.Is(err, bconn.ErrNotWorkspaceClaimed):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("workspace terminology sync: %w", err)
	}
	return client, nil
}

// projectTerms returns the terms store a concept pull/push works against: the
// project's own, out of its one store.
//
// There is no path to resolve. Terminology lives in the project's store and
// every term-aware command reads it with no flag and no recipe entry, a
// profile's `terms:` is the one place a recipe names a file, and that binds a
// standalone vocabulary to a region of the context space, not the project's
// own.
//
// The handle belongs to the App: do not close it.
//
// Writes go through the projector, which records each in the workspace's log
// before applying it, so a pull is part of the project's record.
func projectTerms(ctx context.Context, proj *bproject.Project) (terms.Store, error) {
	if app == nil {
		return nil, errors.New("terminology sync has no host app, so the project store is unreachable")
	}
	w, err := app.Projector(ctx, proj.Root)
	if err != nil {
		return nil, fmt.Errorf("open project store: %w", err)
	}
	tb := w.With(projector.Origin{By: projector.OriginPull}).Terms()
	if tb == nil {
		return nil, nil
	}
	return tb, nil
}

// projectTermsIfAny returns the project's terms store only when it holds
// something. A push over an empty vocabulary has nothing to propose, and this is
// the row question that replaced the stat of `.kapi/terms.db`.
func projectTermsIfAny(ctx context.Context, proj *bproject.Project) (terms.Store, error) {
	if app == nil {
		return nil, errors.New("terminology sync has no host app, so the project store is unreachable")
	}
	db, err := app.ProjectDB(ctx, proj.Root)
	if err != nil {
		return nil, fmt.Errorf("open project store: %w", err)
	}
	has, err := db.HasTerms(ctx)
	if err != nil || !has {
		return nil, err
	}
	return projector.TermsView(db), nil
}

// observedTermsRef reads the terms component this project last observed, for
// the compare-and-swap on a governed push. Read from disk rather than from a
// connector because a terminology push can run with no content transport beside
// it; the value is only read here, so there is no writer to race.
func observedTermsRef(proj *bproject.Project) string {
	if proj.Recipe == nil || proj.Recipe.Server == nil {
		return ""
	}
	stream, err := bproject.ResolveStream(proj.Root, "", proj.Recipe.Server.Stream)
	if err != nil {
		// A checkout that names no stream has observed nothing on one, which is
		// what an empty value already means to every caller here. The command
		// the user actually ran reports the detached HEAD.
		return ""
	}
	return refcache.Load(proj.Layout,
		config.NormalizeServerURL(proj.Recipe.Server.ServerURL()),
		proj.Recipe.Server.ProjectID()).Ref(stream).Terms
}

// changesetURL builds a best-effort link to review a change-set in the web hub
// from the recipe's server + workspace.
//
// The path must be the web app's route, not the REST endpoint's shape: the
// only route the app serves is /<ws>/context/changes/<id>
// (contextChangeDetailRoute, "changes/$id" under the "context" parent), and the
// sub-nav calls the surface Changes. This is the one link the CLI hands a
// reviewer, so a spelling the app does not serve reads to them as a push that
// did nothing.
// An empty return is the contract every caller reads as "report the id alone".
// A partially-built URL would be worse than none: missing its host or its
// workspace segment it resolves to a page that does not exist, which reads to a
// reviewer as a proposal that went nowhere rather than as a hub the project is
// not connected to.
func changesetURL(proj *bproject.Project, changesetID string) string {
	if proj == nil || proj.Recipe == nil || changesetID == "" {
		return ""
	}
	server := proj.Recipe.Server.ServerURL()
	workspace := proj.Recipe.Server.Workspace()
	if server == "" || workspace == "" {
		return ""
	}
	return fmt.Sprintf("%s/%s/context/changes/%s", strings.TrimRight(server, "/"), workspace, changesetID)
}

// newOp marshals an op payload into the change-set op input. The payloads are
// plain structs with no unmarshalable fields, so the marshal cannot fail.
func newOp(op string, payload any) apiclient.ChangeSetOpInput {
	raw, _ := json.Marshal(payload)
	return apiclient.ChangeSetOpInput{Op: op, Payload: raw}
}

// termIdentity keys a term by locale + lowered text, matching the server's
// governed-transition identity for terms.
func termIdentity(t termtypes.Term) termtypes.TermKey {
	return termtypes.TermIdentity(t)
}

// ordinaryChanges are the changes of a concept's ordinary, directly pushable
// state (domain, definition, and the neutralized terms list) since the baseline.
// The rest of a concept, such as its properties, travels in the context ledger,
// and the do-not-translate flag as a governed op.
func ordinaryChanges(local termtypes.Concept, base bproject.BaselineConcept, ordinaryTerms []termtypes.Term) ([]venue.FieldChange, error) {
	was := termtypes.Concept{ID: local.ID, Domain: base.Domain, Definition: base.Definition}
	for _, t := range base.Terms {
		was.Terms = append(was.Terms, baselineTermToTerm(t))
	}
	return venue.ConceptChanges(was, termtypes.Concept{ID: local.ID, Domain: local.Domain, Definition: local.Definition, Terms: ordinaryTerms})
}

// baselineTermToTerm reconstructs a framework term from its baseline snapshot.
func baselineTermToTerm(t bproject.BaselineTerm) termtypes.Term {
	return venue.TermInfo(t).Term()
}
