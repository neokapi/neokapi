package jobs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/terms"
)

// ProjectCheckItemName is the sentinel ItemName that marks a job row as a
// project-wide check: the checks at the source locale run over the items of a
// stream, and each item's counts are written as its tally
// (store.ItemCheckTally). Like the model sweep, the job rides the
// translation job table and queue.
const ProjectCheckItemName = "__project_check__"

// sourceCheckRevision names the revision of the checks at the source locale.
// Bump it when they can find something else in the same text under the same
// rules, so that every item is counted again.
const sourceCheckRevision = "2"

// NewProjectCheckJob builds the durable job that checks one stream of a
// project. A person asks for every item (createdBy). With no createdBy the
// platform asks, and the job checks the items whose texts or rules changed
// since they were counted (ProjectCheck.Changed).
func NewProjectCheckJob(workspaceID, workspaceSlug, projectID, stream, createdBy string) *TranslationJob {
	if stream == "" {
		stream = "main"
	}
	return &TranslationJob{
		ID:            id.New(),
		WorkspaceID:   workspaceID,
		WorkspaceSlug: workspaceSlug,
		ProjectID:     projectID,
		ItemName:      ProjectCheckItemName,
		Stream:        stream,
		CreatedBy:     createdBy,
		Status:        StatusQueued,
	}
}

// IsProjectCheck reports whether the job is a project-wide check.
func (j *TranslationJob) IsProjectCheck() bool { return j.ItemName == ProjectCheckItemName }

// ItemFinding is one finding of the checks at the source locale on a block,
// with the family `kapi check` names it by and the fix it carries.
type ItemFinding struct {
	Finding check.Finding
	// Family is "terms" or "voice" for a source-side finding, and the
	// check's own name for a standard one.
	Family string
	// Fix is the change operation that applies the finding's replacement to
	// the block, nil when it has none.
	Fix *change.Op
}

// ItemCheck names one item to check: the project, the stream, the item and
// the path its content is known by, which a fix is addressed to.
type ItemCheck struct {
	ProjectID   string
	Stream      string
	WorkspaceID string
	Item        string
	Doc         string
}

// CheckItemSource runs the checks at the source locale over one item's
// translatable blocks, in the order the item holds them, and hands each block
// and its findings to visit. One item's blocks are the unit of work: the read
// names the item, and nothing reads the rest of the project. The checks are
// resolved once, at the item's point, and returned.
func CheckItemSource(ctx context.Context, b PointCheckBinding, it ItemCheck, visit func(*venue.StoredBlock, []ItemFinding) error) (PointChecks, error) {
	proj, err := b.Store.GetProject(ctx, it.ProjectID)
	if err != nil {
		return PointChecks{}, fmt.Errorf("check project: %w", err)
	}
	if proj == nil {
		return PointChecks{}, errors.New("check project is unavailable")
	}
	source := proj.DefaultSourceLanguage
	checks, err := ResolvePointChecks(ctx, b, it.ProjectID, it.Stream, it.Item, it.WorkspaceID, source)
	if err != nil {
		return checks, err
	}
	doc := it.Doc
	if doc == "" {
		doc = it.Item
	}
	if it.Item == "" {
		return checks, errors.New("check an item: no item named")
	}
	translatable := true
	blocks, err := b.Store.GetBlocks(ctx, store.BlockQuery{
		ProjectID: it.ProjectID, Stream: it.Stream, ItemName: it.Item, Translatable: &translatable, Order: store.BlockOrderDocument,
	})
	if err != nil {
		return checks, fmt.Errorf("read the blocks of %s: %w", it.Item, err)
	}
	for _, sb := range blocks {
		if sb == nil || sb.Block == nil {
			continue
		}
		found, err := blockSourceFindings(ctx, sb.Block, checks, doc, checks.SourceLocale)
		if err != nil {
			return checks, err
		}
		if err := visit(sb, found); err != nil {
			return checks, err
		}
	}
	return checks, nil
}

// blockSourceFindings runs the checks on one block, the standard set first
// and then the terms and the voice, each finding with its family and fix.
func blockSourceFindings(ctx context.Context, b *model.Block, checks PointChecks, doc string, source model.LocaleID) ([]ItemFinding, error) {
	standard, err := StandardFindings(ctx, b, checks)
	if err != nil {
		return nil, err
	}
	wording, err := SourceFindings(ctx, b, checks)
	if err != nil {
		return nil, err
	}
	out := make([]ItemFinding, 0, len(standard)+len(wording))
	for _, f := range standard {
		family := f.Check
		if family == "" {
			family = f.Category
		}
		out = append(out, ItemFinding{Finding: f, Family: family})
	}
	rev := check.SourceRevision(b, source)
	for _, f := range wording {
		out = append(out, ItemFinding{
			Finding: f,
			Family:  VoiceFamily(f),
			Fix:     check.Fix(f, b.SourceRuns(), change.Ref{Doc: doc, Block: change.BlockKey(b)}, rev, source),
		})
	}
	return out, nil
}

// FindingRuleTally is the rule tally of one finding: its rule id as `kapi
// check` reports it (family and category), the term or pattern it names, the
// concept a word rule comes from, and whether it fails.
func FindingRuleTally(family string, f check.Finding) store.RuleTally {
	t := store.RuleTally{
		Rule:    check.RuleID(family, f.Category),
		Message: f.Message,
		Fails:   f.Fails && !f.Suggested,
		Count:   1,
	}
	if f.Metadata != nil {
		t.Subject = f.Metadata["term"]
		if t.Subject == "" {
			t.Subject = f.Metadata["pattern"]
		}
		t.ConceptID = f.Metadata["concept_id"]
	}
	t.Key = store.RuleTallyKey(t.Rule, t.Subject)
	return t
}

// ProjectCheck is one project-wide check of a stream.
type ProjectCheck struct {
	Binding   PointCheckBinding
	Tallies   store.ItemCheckTallyStore
	ProjectID string
	Stream    string
	// Changed checks the items with no tally, and on the main stream those whose
	// texts or rules are others than the ones their tally was counted under
	// (store.ItemSourceDigester). Every item is checked otherwise.
	Changed bool
	// Progress is told how many items are checked of how many, after each
	// item. Nil reports nothing.
	Progress func(ctx context.Context, done, total int) error
	// Now stamps the tallies. Nil is time.Now.
	Now func() time.Time
}

// ProjectCheckResult is what a project-wide check counted.
type ProjectCheckResult struct {
	Items int
	// Dropped is how many tallies went because the stream no longer lists their
	// items.
	Dropped   int
	Findings  int
	Fixable   int
	CheckedAt time.Time
}

// sourceItem is an item to check, with the checks its texts are held to and
// the basis its tally will name.
type sourceItem struct {
	*store.Item
	checks PointChecks
	basis  string
	// newText is set for an item with no tally, and for one whose texts are
	// others than the ones its tally was counted under.
	newText bool
}

// sourceItems are the items to check of a stream, and the tallies to delete:
// those of items the stream no longer lists.
func (pc ProjectCheck) sourceItems(ctx context.Context) (check []sourceItem, gone []string, err error) {
	if pc.Binding.Store == nil || pc.Tallies == nil {
		return nil, nil, errors.New("project check: no content store or no tally store")
	}
	proj, err := pc.Binding.Store.GetProject(ctx, pc.ProjectID)
	if err != nil {
		return nil, nil, fmt.Errorf("project check: %w", err)
	}
	if proj == nil {
		return nil, nil, errors.New("project check: the project is unavailable")
	}
	items, err := pc.Binding.Store.ListItems(ctx, pc.ProjectID, pc.Stream)
	if err != nil {
		return nil, nil, fmt.Errorf("project check: list items: %w", err)
	}
	// Read before the texts, so that a text written meanwhile is one that
	// changed since.
	var texts map[string]string
	if digester, ok := store.Capability[store.ItemSourceDigester](pc.Binding.Store); ok && pc.Stream == "main" {
		if texts, err = digester.ItemSourceDigests(ctx, pc.ProjectID); err != nil {
			return nil, nil, err
		}
	}
	rules, err := NewStreamChecks(ctx, pc.Binding, proj, pc.Stream)
	if err != nil {
		return nil, nil, fmt.Errorf("project check: %w", err)
	}
	held, err := pc.Tallies.ListItemCheckTallies(ctx, pc.ProjectID, pc.Stream)
	if err != nil {
		return nil, nil, err
	}
	counted := make(map[string]string, len(held))
	for _, t := range held {
		counted[t.ItemID] = t.Basis
	}
	for _, it := range items {
		if it == nil {
			continue
		}
		at := sourceItem{Item: it}
		var inForce string
		if at.checks, inForce, err = rules.ofSource(ctx, it, proj.DefaultSourceLanguage); err != nil {
			return nil, nil, fmt.Errorf("project check: %s: %w", it.Name, err)
		}
		last, known := counted[it.ID]
		delete(counted, it.ID)
		at.newText = !known
		if texts != nil {
			at.basis = inForce + "/" + texts[it.Name]
			at.newText = !known || last[strings.LastIndexByte(last, '/')+1:] != texts[it.Name]
		}
		if !pc.Changed || !known || at.basis != last {
			check = append(check, at)
		}
	}
	return check, slices.Sorted(maps.Keys(counted)), nil
}

// Due reports whether a check of what changed has anything to do.
func (pc ProjectCheck) Due(ctx context.Context) (bool, error) {
	pc.Changed, pc.Stream = true, cmp.Or(pc.Stream, "main")
	items, gone, err := pc.sourceItems(ctx)
	return len(items)+len(gone) > 0, err
}

// TextsDue reports whether a text changed since it was checked. It leaves out
// what only a changed rule makes due.
func (pc ProjectCheck) TextsDue(ctx context.Context) (bool, error) {
	pc.Changed, pc.Stream = true, cmp.Or(pc.Stream, "main")
	items, gone, err := pc.sourceItems(ctx)
	return len(gone) > 0 || slices.ContainsFunc(items, func(it sourceItem) bool { return it.newText }), err
}

// projectCheckItems is how many items one query of a project-wide check reads.
const projectCheckItems = 100

// Run checks the stream at the source locale and records each item's tally. One
// query reads the originals of projectCheckItems items, one block at a time, and
// the check holds the findings about them until they are counted.
func (pc ProjectCheck) Run(ctx context.Context) (ProjectCheckResult, error) {
	var res ProjectCheckResult
	now := pc.Now
	if now == nil {
		now = time.Now
	}
	pc.Stream = cmp.Or(pc.Stream, "main")
	items, gone, err := pc.sourceItems(ctx)
	if err != nil {
		return res, err
	}
	res.CheckedAt = now().UTC()
	for part := range slices.Chunk(items, projectCheckItems) {
		found, err := pc.findings(ctx, part)
		if err != nil {
			return res, err
		}
		for i, it := range part {
			tally := pc.tally(it, found[i], res.CheckedAt)
			if err := pc.Tallies.PutItemCheckTally(ctx, tally); err != nil {
				return res, err
			}
			res.Items++
			res.Findings += tally.Findings
			res.Fixable += tally.Fixable
			if pc.Progress != nil {
				if err := pc.Progress(ctx, res.Items, len(items)); err != nil {
					return res, err
				}
			}
		}
	}

	// A tally of an item the stream no longer lists goes, so the Overview counts
	// the items it shows.
	for _, id := range gone {
		if err := pc.Tallies.DeleteItemCheckTally(ctx, pc.ProjectID, pc.Stream, id); err != nil {
			return res, err
		}
		res.Dropped++
	}

	// A check with no items is one step, done, so its job does not read as not
	// started.
	if len(items) == 0 && pc.Progress != nil {
		if err := pc.Progress(ctx, 1, 1); err != nil {
			return res, err
		}
	}
	return res, nil
}

// blockFindings are the findings about one block, with its place in the item.
type blockFindings struct {
	position int
	id       string
	found    []ItemFinding
}

// findings checks the originals of some items and returns what it found in each,
// in the order of the item. A block without a finding is left out.
func (pc ProjectCheck) findings(ctx context.Context, items []sourceItem) ([][]blockFindings, error) {
	out := make([][]blockFindings, len(items))
	names := make([]string, len(items))
	at := make(map[string]int, len(items))
	for i, it := range items {
		names[i], at[it.Name] = it.Name, i
	}
	err := pc.Binding.Store.EachOriginal(ctx, store.OriginalsQuery{ProjectID: pc.ProjectID, Stream: pc.Stream, Items: names},
		func(sb *venue.StoredBlock, state store.OriginalState) error {
			i, ok := at[sb.ItemName]
			if !ok {
				return nil
			}
			it := items[i]
			doc := cmp.Or(it.Properties[store.ItemPropSourcePath], it.Name)
			found, err := blockSourceFindings(ctx, sb.Block, it.checks, doc, it.checks.SourceLocale)
			if err != nil {
				return fmt.Errorf("%s: %w", it.Name, err)
			}
			if len(found) > 0 {
				out[i] = append(out[i], blockFindings{state.Position, sb.Block.ID, found})
			}
			return nil
		})
	if err != nil {
		return nil, fmt.Errorf("project check: %w", err)
	}
	for _, blocks := range out {
		slices.SortFunc(blocks, func(a, b blockFindings) int {
			return cmp.Or(cmp.Compare(a.position, b.position), cmp.Compare(a.id, b.id))
		})
	}
	return out, nil
}

// tally counts the findings of one item.
func (pc ProjectCheck) tally(it sourceItem, blocks []blockFindings, checkedAt time.Time) store.ItemCheckTally {
	tally := store.ItemCheckTally{ProjectID: pc.ProjectID, Stream: pc.Stream, ItemID: it.ID, Basis: it.basis, CheckedAt: checkedAt}
	var rules store.RuleTallies
	overLimit := 0
	for _, b := range blocks {
		tally.Findings += len(b.found)
		if overALimit(b.found) {
			overLimit++
		}
		for _, f := range b.found {
			if f.Fix != nil {
				tally.Fixable++
			}
			rules.Add(FindingRuleTally(f.Family, f.Finding))
		}
	}
	tally.Rules, tally.OverLimit = rules.Top(store.RuleTallyLimit), &overLimit
	return tally
}

// workerCheckBinding is where a worker reads the checks at a point from.
func workerCheckBinding(deps *WorkerDeps, job *TranslationJob) PointCheckBinding {
	if job.workspaceUnknown() {
		return deps.CheckBinding("")
	}
	return deps.CheckBinding(job.WorkspaceID)
}

// CheckBinding is where the worker reads the checks of a workspace's projects
// from. An empty workspace has no terms.
func (d *WorkerDeps) CheckBinding(workspaceID string) PointCheckBinding {
	b := PointCheckBinding{Store: d.ContentStore, Voice: d.VoiceStore, WorkspaceDefault: d.WorkspaceDefault}
	if d.TermsResolver != nil && workspaceID != "" {
		b.Terms = func(context.Context) (terms.Terminology, error) { return d.TermsResolver.GetTB(workspaceID) }
	}
	return b
}

// processProjectCheckJob runs a project-wide check. Each item's progress is
// the job's (done and total count items), and each item's tally is written
// as it is counted, so a check that fails part way leaves the items it
// counted with their new tallies. A failure is retried through the shared
// attempt budget: the check writes nothing but tallies, which a second run
// replaces.
func processProjectCheckJob(ctx context.Context, deps *WorkerDeps, job *TranslationJob, epoch int64) error {
	stopHeartbeat := startLeaseHeartbeat(ctx, deps.JobStore, job.ID, epoch)
	defer stopHeartbeat()

	tallies, ok := store.ItemCheckTallies(deps.ContentStore)
	if !ok || job.ProjectID == "" {
		err := fmt.Errorf("project check: job %s has no project or the worker no tally store", job.ID)
		_, _ = deps.JobStore.FailJob(ctx, job.ID, epoch, err.Error())
		return err
	}
	emitLog(deps, job.StepID, "info", "Checking the project's items at the source language",
		map[string]string{"project": job.ProjectID, "stream": job.Stream})
	pc := ProjectCheck{
		Binding:   workerCheckBinding(deps, job),
		Tallies:   tallies,
		ProjectID: job.ProjectID,
		Stream:    job.Stream,
		Changed:   job.CreatedBy == "",
		Progress: func(ctx context.Context, done, total int) error {
			return deps.JobStore.UpdateJobProgress(ctx, job.ID, epoch, done, total)
		},
	}
	res, err := pc.Run(ctx)
	if err == nil {
		// A text or a rule that changed during the check found it running and
		// started none of its own, so it is checked here.
		var due bool
		if due, err = pc.Due(ctx); due && err == nil {
			pc.Changed = true
			var again ProjectCheckResult
			if again, err = pc.Run(ctx); err == nil {
				res.Items += again.Items
				res.Dropped += again.Dropped
			}
		}
	}
	if err != nil {
		if errors.Is(err, errLeaseLost) {
			slog.InfoContext(ctx, "project check: lease lost mid-run; abandoning to fresh owner", "job_id", job.ID)
			return nil
		}
		retry, rerr := deps.JobStore.RetryOrFail(ctx, job.ID, epoch, deps.maxJobAttempts(), err.Error())
		if rerr != nil {
			slog.WarnContext(ctx, "project check: retry bookkeeping failed", "job_id", job.ID, "error", rerr)
		}
		if retry {
			return &transientError{err: err}
		}
		return err
	}
	emitLog(deps, job.StepID, "info", fmt.Sprintf("Checked %d items: %d findings, %d with a fix", res.Items, res.Findings, res.Fixable),
		map[string]string{"project": job.ProjectID, "stream": job.Stream})
	if _, err := deps.JobStore.CompleteJob(ctx, job.ID, epoch); err != nil {
		return fmt.Errorf("set completed: %w", err)
	}
	// The review plan counts the findings. A check that wrote nothing leaves it
	// alone, because counting the plan looks whether a check is due.
	if plans, ok := store.ReviewPlanSnapshots(deps.ContentStore); ok && res.Items+res.Dropped > 0 {
		if err := plans.MarkReviewPlanSnapshotsChanged(ctx, []string{job.ProjectID}, nil); err != nil {
			slog.WarnContext(ctx, "project check: could not mark the review plan changed", "project", job.ProjectID, "error", err)
		}
	}
	return nil
}

// overALimit reports whether a block's findings include a length finding: its
// source runs past a hard limit or the surface's guidance (check.LengthCategory).
func overALimit(found []ItemFinding) bool {
	for _, f := range found {
		if check.LengthCategory(f.Finding.Category) {
			return true
		}
	}
	return false
}
