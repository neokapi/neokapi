package termslog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms"
)

// Seeding. Rows written before every write was recorded hold what no log
// gives an account of: concepts and relations written on the server alone,
// concepts put for the whole workspace before a widening was recorded, and a
// concept a checkout created under its own id that the server stored again
// under a new one. Before the rows are replaced from the fold, the server
// records each of these in its own segment, as the rows hold it now, so the
// fold gives back what the rows held:
//
//   - a concept no log mentions is put in every project it applies in;
//   - a concept the rows hold for the whole workspace that no log widens or
//     narrows is widened;
//   - a project-scoped concept is put in each project of its scope whose log
//     does not mention it, as the row holds it;
//   - a relation no log mentions is put in each project where both of its
//     concepts stand;
//   - a concept only a log holds whose terms match one concept no log
//     mentions, and no other, is deleted, and the server's id stands.
//
// Every seeded operation is in the server's own segment with no pusher, which
// the review gate admits, and records the rows as they are, so seeding again
// records nothing. A seeded operation carries only what a row holds, never a
// version a log holds: a log's version may be another project's, or a write
// the gate refused, and the server's own segment would make it stand where
// its author could not. So a concept whose row and folded version differ,
// when seeding would spread it (widen it, or put it in another project), is
// a conflict. A row the logs cannot account for this way is a conflict too:
// the rows are kept as written and the workspace's writes keep going to them.

// ErrUnaccounted refuses a fold that would lose or duplicate what the rows
// hold.
var ErrUnaccounted = errors.New("the projects' logs cannot account for the terms rows")

// OriginSeed is the origin of an operation the server records for what the
// rows held before the logs did.
const OriginSeed = "seed"

// projectSeed is what one project's log is seeded with.
type projectSeed struct {
	puts    map[string]map[string]terms.Concept // stream, id
	rels    map[string]map[string]terms.ConceptRelation
	deletes []string
	widen   []string
}

func (s *projectSeed) empty() bool {
	return len(s.puts) == 0 && len(s.rels) == 0 && len(s.deletes) == 0 && len(s.widen) == 0
}

// seedPlan is what seeding records, by project, and what it cannot.
type seedPlan struct {
	projects  map[string]*projectSeed
	conflicts []string
	concepts  int
	relations int
	merged    int
	widened   int
}

func (p *seedPlan) at(project string) *projectSeed {
	s := p.projects[project]
	if s == nil {
		s = &projectSeed{puts: map[string]map[string]terms.Concept{}, rels: map[string]map[string]terms.ConceptRelation{}}
		p.projects[project] = s
	}
	return s
}

func (p *seedPlan) put(project, stream string, c terms.Concept) {
	s := p.at(project)
	if s.puts[stream] == nil {
		s.puts[stream] = map[string]terms.Concept{}
	}
	s.puts[stream][c.ID] = c
}

func (p *seedPlan) empty() bool {
	for _, s := range p.projects {
		if !s.empty() {
			return false
		}
	}
	return true
}

// termSet names a concept by its terms, for matching a checkout's copy of a
// concept with the server's. Empty for a concept with no terms.
func termSet(c terms.Concept) string {
	if len(c.Terms) == 0 {
		return ""
	}
	keys := make([]string, 0, len(c.Terms))
	for _, t := range c.Terms {
		keys = append(keys, partjoin.NUL(strings.ToLower(string(t.Locale)), terms.NormalizeTerm(t.Text)))
	}
	slices.Sort(keys)
	return partjoin.NUL(slices.Compact(keys)...)
}

// planSeed works out what the logs must record so that folding them gives
// back every concept and relation held: the rows, against f, the fold of the
// logs as they are.
func planSeed(held sqlterms.Projection, f *Folded) *seedPlan {
	plan := &seedPlan{projects: map[string]*projectSeed{}}
	rows := map[string]sqlterms.ProjectedConcept{}
	for _, pc := range held.Concepts {
		rows[pc.Concept.ID] = pc
	}
	folded := map[string]sqlterms.ProjectedConcept{}
	for _, pc := range f.Concepts {
		folded[pc.Concept.ID] = pc
	}
	untouched := func(id string) bool { return len(f.touched[id]) == 0 }

	// A checkout's copy of a concept the server stored again under its own
	// id: only the logs hold the one, and only the rows the other.
	unmentioned := map[string][]string{}
	for _, pc := range held.Concepts {
		if k := termSet(pc.Concept); k != "" && untouched(pc.Concept.ID) && !terms.IsShadowID(pc.Concept.ID) {
			unmentioned[k] = append(unmentioned[k], pc.Concept.ID)
		}
	}
	logOnly := map[string][]string{}
	for _, pc := range f.Concepts {
		if _, ok := rows[pc.Concept.ID]; ok || terms.IsShadowID(pc.Concept.ID) {
			continue
		}
		if k := termSet(pc.Concept); k != "" {
			logOnly[k] = append(logOnly[k], pc.Concept.ID)
		}
	}
	merge := map[string]string{} // the log's id to the server's
	for _, k := range sortedKeys(unmentioned) {
		server, local := unmentioned[k], logOnly[k]
		if len(local) == 0 {
			continue
		}
		if len(server) != 1 || len(local) != 1 {
			plan.conflicts = append(plan.conflicts, fmt.Sprintf(
				"concepts %s (rows) and %s (logs) have the same terms; which is which cannot be told",
				strings.Join(server, ","), strings.Join(local, ",")))
			continue
		}
		related := false
		for _, r := range f.Relations {
			if r.Relation.SourceID == local[0] || r.Relation.TargetID == local[0] {
				related = true
				break
			}
		}
		if related {
			plan.conflicts = append(plan.conflicts, fmt.Sprintf(
				"concept %s (logs) is the server's %s, and a relation in the logs names it", local[0], server[0]))
			continue
		}
		merge[local[0]] = server[0]
	}

	// holds says, by project, which concepts its fold holds after seeding.
	holds := map[string]map[string]bool{}
	hold := func(project, id string) {
		if holds[project] == nil {
			holds[project] = map[string]bool{}
		}
		holds[project][id] = true
	}
	for id, ps := range f.holds {
		for p := range ps {
			hold(p, id)
		}
	}
	widen := func(id string) {
		plan.widened++
		for _, p := range f.bound {
			plan.at(p).widen = append(plan.at(p).widen, id)
		}
	}
	for _, pc := range held.Concepts {
		c := pc.Concept
		touchedIn := f.touched[c.ID]
		switch {
		case len(touchedIn) == 0:
			var targets []string
			for _, p := range f.bound {
				if termscope.AppliesIn(c, p) {
					targets = append(targets, p)
				}
			}
			if len(targets) == 0 {
				plan.conflicts = append(plan.conflicts, fmt.Sprintf(
					"concept %s applies only in projects with no log (%s)", c.ID, strings.Join(termscope.Projects(c), ",")))
				continue
			}
			plan.concepts++
			for _, p := range targets {
				plan.put(p, pc.Stream, c)
				hold(p, c.ID)
			}
			if termscope.Workspace(c) && !f.scopeTouched[c.ID] {
				widen(c.ID)
			}
		case termscope.Workspace(c):
			if f.scopeTouched[c.ID] {
				continue
			}
			if version, ok := folded[c.ID]; ok && !rowIsVersion(pc, version, f) {
				plan.conflicts = append(plan.conflicts, differs(c.ID, "widening it"))
				continue
			}
			widen(c.ID)
		default:
			version, ok := folded[c.ID]
			if !ok {
				// Every log that mentions it deleted it.
				continue
			}
			var targets []string
			for _, p := range termscope.Projects(c) {
				if slices.Contains(f.bound, p) && !touchedIn[p] {
					targets = append(targets, p)
				}
			}
			if len(targets) == 0 {
				continue
			}
			if !rowIsVersion(pc, version, f) {
				plan.conflicts = append(plan.conflicts, differs(c.ID, "putting it in "+strings.Join(targets, ",")))
				continue
			}
			for _, p := range targets {
				plan.put(p, pc.Stream, c)
				hold(p, c.ID)
			}
		}
	}
	for _, local := range sortedKeys(merge) {
		plan.merged++
		for p := range f.touched[local] {
			plan.at(p).deletes = append(plan.at(p).deletes, local)
		}
	}

	for _, pr := range held.Relations {
		rel := pr.Relation
		if f.touchedRels[rel.ID] {
			continue
		}
		src, okS := rows[rel.SourceID]
		tgt, okT := rows[rel.TargetID]
		if !okS || !okT {
			continue
		}
		var targets []string
		for _, p := range f.bound {
			if !termscope.AppliesIn(src.Concept, p) || !termscope.AppliesIn(tgt.Concept, p) {
				continue
			}
			ok := true
			for _, end := range []sqlterms.ProjectedConcept{src, tgt} {
				if holds[p][end.Concept.ID] {
					continue
				}
				if !termscope.Workspace(end.Concept) {
					ok = false
					break
				}
				// A concept in force across the workspace stands in every
				// project; its log holds it, as the row holds it, so the
				// relation can.
				if v, held := folded[end.Concept.ID]; held && !rowIsVersion(end, v, f) {
					plan.conflicts = append(plan.conflicts, differs(end.Concept.ID, "putting it in "+p+" for relation "+rel.ID))
					ok = false
					break
				}
				plan.put(p, end.Stream, end.Concept)
				hold(p, end.Concept.ID)
			}
			if ok {
				targets = append(targets, p)
			}
		}
		if len(targets) == 0 {
			plan.conflicts = append(plan.conflicts, fmt.Sprintf(
				"relation %s joins concepts %s and %s, which stand together in no project with a log", rel.ID, rel.SourceID, rel.TargetID))
			continue
		}
		plan.relations++
		for _, p := range targets {
			s := plan.at(p)
			if s.rels[pr.Stream] == nil {
				s.rels[pr.Stream] = map[string]terms.ConceptRelation{}
			}
			s.rels[pr.Stream][rel.ID] = rel
		}
	}
	return plan
}

// rowIsVersion reports whether a concept's row holds the version the logs
// fold it to: the row was written from that version (its revision names the
// version's operation at the row's scope), or it says the same thing.
func rowIsVersion(row, version sqlterms.ProjectedConcept, f *Folded) bool {
	scope := "workspace"
	if !termscope.Workspace(row.Concept) {
		scope = strings.Join(termscope.Projects(row.Concept), ",")
	}
	if op := f.winners[row.Concept.ID]; op != "" && row.Revision == revision(op, scope) {
		return true
	}
	return terms.SameConcept(unscoped(row.Concept), unscoped(version.Concept))
}

// unscoped is a concept less where it applies.
func unscoped(c terms.Concept) terms.Concept {
	termscope.Limit(&c)
	if len(c.Properties) == 0 {
		c.Properties = nil
	}
	return c
}

// differs is the conflict of a concept whose row and folded version differ,
// which seeding would spread by doing what.
func differs(id, doing string) string {
	return fmt.Sprintf("concept %s holds another version in the rows than in the logs; %s would spread a version no row holds", id, doing)
}

// Conflicts lists what the rows hold that folding the logs would lose or
// duplicate and seeding cannot account for. Empty when a fold is safe.
func (l *Log) Conflicts(ctx context.Context, store *sqlterms.PostgresStore) ([]string, error) {
	f, err := l.Fold(ctx, store.Runner())
	if err != nil {
		return nil, err
	}
	held, err := store.Held(ctx)
	if err != nil {
		return nil, err
	}
	return planSeed(held, f).conflicts, nil
}

// seed records in the server's own segment of each project's log what the
// rows hold that f, the fold of the logs, gives no account of. It reports
// whether it recorded anything, and refuses with ErrUnaccounted when the rows
// cannot be accounted for.
func (l *Log) seed(ctx context.Context, tx storage.Runner, store *sqlterms.PostgresStore, f *Folded) (bool, error) {
	held, err := store.Held(ctx)
	if err != nil {
		return false, err
	}
	plan := planSeed(held, f)
	if len(plan.conflicts) > 0 {
		return false, fmt.Errorf("termslog: workspace %s: %w: %s", l.WorkspaceID, ErrUnaccounted, strings.Join(plan.conflicts, "; "))
	}
	if plan.empty() {
		return false, nil
	}
	q := l.runner(tx)
	at := time.Now().UTC()
	origin := projector.Origin{By: OriginSeed}
	id := ""
	for _, p := range sortedKeys(plan.projects) {
		s := plan.projects[p]
		if s.empty() {
			continue
		}
		key := f.keys[p]
		var ops []workspace.Op
		add := func(op workspace.Op, err error) error {
			if err != nil {
				return err
			}
			id = workspace.NewOpID(at, id)
			op.ID = id
			ops = append(ops, op)
			return nil
		}
		streams := map[string]bool{}
		for st := range s.puts {
			streams[st] = true
		}
		for st := range s.rels {
			streams[st] = true
		}
		for _, st := range sortedKeys(streams) {
			change := projector.TermsChange{Stream: st}
			for _, cid := range sortedKeys(s.puts[st]) {
				change.PutConcepts = append(change.PutConcepts, s.puts[st][cid])
			}
			for _, rid := range sortedKeys(s.rels[st]) {
				change.PutRelations = append(change.PutRelations, s.rels[st][rid])
			}
			if err := add(projector.TermsWrite(key, at, origin, change)); err != nil {
				return false, err
			}
		}
		if len(s.deletes) > 0 {
			slices.Sort(s.deletes)
			if err := add(projector.TermsWrite(key, at, origin, projector.TermsChange{DeleteConcepts: s.deletes})); err != nil {
				return false, err
			}
		}
		for _, cid := range s.widen {
			if err := add(projector.WidenConcept(key, at, origin, cid)); err != nil {
				return false, err
			}
		}
		if err := AppendServerSegment(ctx, q, p, ops); err != nil {
			return false, fmt.Errorf("seed the log of project %s: %w", p, err)
		}
	}
	slog.InfoContext(ctx, "termslog: recorded what the terms rows held that the projects' logs did not",
		"workspace", l.WorkspaceID, "concepts", plan.concepts, "relations", plan.relations,
		"widened", plan.widened, "merged", plan.merged)
	return true, nil
}

// AppendServerSegment stores ops, each already named, as one segment of a
// project's log on q, written by the server itself: under Writer and with no
// pusher, which the review gate admits as the server's own write.
func AppendServerSegment(ctx context.Context, q storage.Runner, projectID string, ops []workspace.Op) error {
	if len(ops) == 0 {
		return nil
	}
	data, err := workspace.EncodeSegment(ops)
	if err != nil {
		return err
	}
	obj := platstore.ContextObject{Name: workspace.SegmentName(Writer, ops[0].ID), Data: data}
	_, err = bstore.PutContextObjectsOn(ctx, q, projectID, platstore.ServerPusher(), []platstore.ContextObject{obj})
	return err
}
