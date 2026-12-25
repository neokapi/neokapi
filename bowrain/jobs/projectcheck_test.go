package jobs

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey/storekeytest"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	voicepg "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	fwterms "github.com/neokapi/neokapi/terms"
)

// checkFixture is a project with two documents under a voice and one term,
// over the PostgreSQL stores, and what a worker checks it with.
type checkFixture struct {
	cs   *bstore.PostgresStore
	js   JobStore
	tb   *sqlterms.PostgresStore
	bs   *voicepg.PostgresVoiceStore
	deps *WorkerDeps

	projectID, wsID, wsSlug string
	voice                   *coreprofile.VoiceProfile
	term                    termtypes.Concept
}

func newCheckFixture(t *testing.T) *checkFixture {
	t.Helper()
	db := pgtest.NewTestDB(t)
	ctx := t.Context()

	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	js, err := NewJobStore(db)
	require.NoError(t, err)

	const (
		projectID = "proj-check"
		wsSlug    = "acme-check"
		wsID      = "ws-check"
	)
	bs, err := voicepg.NewPostgresVoiceStore(db)
	require.NoError(t, err)
	profile := &coreprofile.VoiceProfile{
		Scope: wsID,
		Name:  "Acme Voice",
		Style: coreprofile.StyleRules{
			ProhibitedPatterns: []coreprofile.Pattern{{Regex: `\bLocalizely\b`, Description: "Name no competitor"}},
		},
	}
	require.NoError(t, bs.CreateProfile(ctx, profile))
	require.NoError(t, cs.CreateProject(ctx, &store.Project{
		ID: projectID, Name: "Check Test", DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"}, WorkspaceID: wsID,
		Properties: map[string]string{coreprofile.PropertyProfileID: profile.ID},
	}))

	storekeytest.Workspace(t, db, wsID, wsSlug)
	tb, err := sqlterms.NewPostgresStoreFromDB(db, storekeytest.Key(t, wsSlug))
	require.NoError(t, err)
	term := termtypes.Concept{
		ID: "c-affordable",
		Terms: []termtypes.Term{
			{Text: "affordable", Locale: "en", Status: model.TermPreferred},
			{Text: "cheap", Locale: "en", Status: model.TermForbidden},
		},
	}
	require.NoError(t, tb.AddConcept(ctx, term))

	require.NoError(t, cs.StoreItem(ctx, projectID, "main", &store.Item{Name: "docs/a.md", Format: "markdown", ItemType: "file"}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", "docs/a.md", []*model.Block{
		model.NewBlock("a-1", "The cheap plan is ready."),
		model.NewBlock("a-2", "Faster than Localizely."),
		model.NewBlock("a-3", "Nothing to say here."),
	}))
	require.NoError(t, cs.StoreItem(ctx, projectID, "main", &store.Item{Name: "docs/b.md", Format: "markdown", ItemType: "file"}))
	require.NoError(t, cs.StoreBlocksForItem(ctx, projectID, "main", "docs/b.md", []*model.Block{
		model.NewBlock("b-1", "An affordable plan."),
	}))

	deps := &WorkerDeps{
		JobStore:     js,
		ContentStore: cs,
		VoiceStore:   bs,
		TermsResolver: TermsResolverFunc(func(workspaceID string) (fwterms.Terminology, error) {
			return sqlterms.NewPostgresStoreFromDB(db, storekeytest.Of(t, db, workspaceID))
		}),
	}
	return &checkFixture{
		cs: cs, js: js, tb: tb, bs: bs, deps: deps,
		projectID: projectID, wsID: wsID, wsSlug: wsSlug, voice: profile, term: term,
	}
}

// check runs a check of the project's main stream through the worker, asked for
// by a person, or by the platform when by is empty.
func (f *checkFixture) check(t *testing.T, by string) *TranslationJob {
	t.Helper()
	job := NewProjectCheckJob(f.wsID, f.wsSlug, f.projectID, "main", by)
	require.NoError(t, f.js.CreateJob(t.Context(), job))
	require.NoError(t, processJobWithDeps(t.Context(), f.deps, job.ID))
	got, err := f.js.GetJob(t.Context(), job.ID)
	require.NoError(t, err)
	require.Equal(t, StatusCompleted, got.Status, got.Error)
	return got
}

// due reports whether something changed since the last check.
func (f *checkFixture) due(t *testing.T) bool {
	t.Helper()
	due, err := ProjectCheck{Binding: f.deps.CheckBinding(f.wsID), Tallies: f.cs, ProjectID: f.projectID}.Due(t.Context())
	require.NoError(t, err)
	return due
}

// textsDue reports whether a text changed since the last check.
func (f *checkFixture) textsDue(t *testing.T) bool {
	t.Helper()
	due, err := ProjectCheck{Binding: f.deps.CheckBinding(f.wsID), Tallies: f.cs, ProjectID: f.projectID}.TextsDue(t.Context())
	require.NoError(t, err)
	return due
}

// counted is the findings of each document, as the last check of it counted
// them, and the time of that check.
func (f *checkFixture) counted(t *testing.T) (map[string]int, map[string]time.Time) {
	t.Helper()
	items, err := f.cs.ListItems(t.Context(), f.projectID, "main")
	require.NoError(t, err)
	names := map[string]string{}
	for _, it := range items {
		names[it.ID] = it.Name
	}
	tallies, err := f.cs.ListItemCheckTallies(t.Context(), f.projectID, "main")
	require.NoError(t, err)
	findings, at := map[string]int{}, map[string]time.Time{}
	for _, tl := range tallies {
		findings[names[tl.ItemID]], at[names[tl.ItemID]] = tl.Findings, tl.CheckedAt
	}
	return findings, at
}

// TestProjectCheck_ChecksWhatChanged: a check the platform starts counts the
// documents whose texts or rules changed since they were counted, and a check a
// person asks for counts every one.
func TestProjectCheck_ChecksWhatChanged(t *testing.T) {
	f := newCheckFixture(t)
	ctx := t.Context()
	assert.True(t, f.due(t), "a project with texts and no check has one due")
	assert.True(t, f.textsDue(t))
	assert.Equal(t, 2, f.check(t, "").TotalBlocks)
	assert.False(t, f.due(t))

	// changed runs a check of what changed, and names the documents it counted.
	_, last := f.counted(t)
	changed := func(want ...string) map[string]int {
		t.Helper()
		assert.Equal(t, len(want) > 0, f.due(t))
		f.check(t, "")
		findings, at := f.counted(t)
		var got []string
		for _, doc := range slices.Sorted(maps.Keys(at)) {
			if at[doc].After(last[doc]) {
				got = append(got, doc)
			}
		}
		assert.Equal(t, want, got)
		assert.False(t, f.due(t))
		last = at
		return findings
	}
	changed()

	require.NoError(t, f.cs.StoreBlocksForItem(ctx, f.projectID, "main", "docs/b.md", []*model.Block{
		model.NewBlock("b-1", "A cheap plan."),
	}))
	assert.True(t, f.textsDue(t))
	assert.Equal(t, map[string]int{"docs/a.md": 2, "docs/b.md": 1}, changed("docs/b.md"))
	assert.False(t, f.textsDue(t))

	require.NoError(t, f.cs.StoreBlocksForItem(ctx, f.projectID, "main", "docs/b.md", []*model.Block{
		model.NewBlock("b-1", "A cheap plan."), model.NewBlock("b-2", "Cheap again."),
	}))
	assert.Equal(t, 2, changed("docs/b.md")["docs/b.md"], "a text that was added")
	require.NoError(t, f.cs.DeleteBlock(ctx, f.projectID, "main", blockOf(t, f, "docs/b.md", "Cheap again.")))
	assert.Equal(t, 1, changed("docs/b.md")["docs/b.md"], "and one that was removed")

	// A translation of the term says nothing about the source.
	f.term.Terms = append(f.term.Terms, termtypes.Term{Text: "abordable", Locale: "fr", Status: model.TermPreferred})
	f.saveTerm(t)
	changed()

	f.term.Terms = append(f.term.Terms, termtypes.Term{Text: "plan", Locale: "en", Status: model.TermForbidden})
	f.saveTerm(t)
	assert.False(t, f.textsDue(t), "a rule changed, and no text")
	assert.Equal(t, map[string]int{"docs/a.md": 3, "docs/b.md": 2}, changed("docs/a.md", "docs/b.md"))

	voices := f.bs.InWorkspace(f.wsID)
	revisions, err := voices.Revisions(ctx, []string{f.voice.ID})
	require.NoError(t, err)
	f.voice.Style.ProhibitedPatterns = nil
	require.NoError(t, voices.UpdateProfileAt(ctx, f.voice, revisions[f.voice.ID]))
	assert.Equal(t, map[string]int{"docs/a.md": 2, "docs/b.md": 2}, changed("docs/a.md", "docs/b.md"))

	require.NoError(t, f.cs.DeleteItem(ctx, f.projectID, "main", "docs/b.md"))
	assert.True(t, f.due(t), "the counts of a document that went are still held")
	f.check(t, "")
	findings, _ := f.counted(t)
	assert.Equal(t, map[string]int{"docs/a.md": 2}, findings)

	f.check(t, "member-a")
	_, at := f.counted(t)
	assert.True(t, at["docs/a.md"].After(last["docs/a.md"]), "a person who asks has every document checked")
}

// TestProjectCheck_HoldsTheTermsWithOrWithoutAVoice: a forbidden term is a
// finding whether or not a voice is bound, and beside the finding that a bound
// voice cannot be used.
func TestProjectCheck_HoldsTheTermsWithOrWithoutAVoice(t *testing.T) {
	f := newCheckFixture(t)
	proj, err := f.cs.GetProject(t.Context(), f.projectID)
	require.NoError(t, err)
	for _, tc := range []struct {
		name, voice string
		want        map[string]int
		rules       map[string]int
	}{
		{"a voice", f.voice.ID, map[string]int{"docs/a.md": 2, "docs/b.md": 0}, map[string]int{"terms": 1, "voice": 1}},
		{"no voice", "", map[string]int{"docs/a.md": 1, "docs/b.md": 0}, map[string]int{"terms": 1}},
		{"a voice that cannot be used", "gone", map[string]int{"docs/a.md": 4, "docs/b.md": 1}, map[string]int{"terms": 1, "voice": 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proj.Properties = map[string]string{coreprofile.PropertyProfileID: tc.voice}
			require.NoError(t, f.cs.UpdateProject(t.Context(), proj))
			f.check(t, "")
			findings, _ := f.counted(t)
			assert.Equal(t, tc.want, findings)

			tallies, err := f.cs.ListItemCheckTallies(t.Context(), f.projectID, "main")
			require.NoError(t, err)
			rules := map[string]int{}
			for _, tl := range tallies {
				if tl.Findings == tc.want["docs/a.md"] {
					for _, r := range tl.Rules {
						family, _, _ := strings.Cut(r.Rule, ".")
						assert.Equal(t, family == "terms" || tc.voice == "gone", r.Fails, r.Rule)
						rules[family] += r.Count
					}
				}
			}
			assert.Equal(t, tc.rules, rules)
		})
	}
}

// saveTerm replaces the term in the workspace's store.
func (f *checkFixture) saveTerm(t *testing.T) {
	t.Helper()
	_, base, _, err := f.tb.GetConceptAt(t.Context(), f.term.ID)
	require.NoError(t, err)
	_, err = f.tb.UpdateConcept(t.Context(), f.term, "", base)
	require.NoError(t, err)
}

func blockOf(t *testing.T, f *checkFixture, item, text string) string {
	t.Helper()
	blocks, err := f.cs.GetBlocks(t.Context(), store.BlockQuery{ProjectID: f.projectID, Stream: "main", ItemName: item})
	require.NoError(t, err)
	for _, b := range blocks {
		if b.Block.SourceText() == text {
			return b.Block.ID
		}
	}
	t.Fatalf("no block of %s says %q", item, text)
	return ""
}

// TestProjectCheck_OneAtATime: a stream has one check queued or running, and a
// caller who asks for another one follows that.
func TestProjectCheck_OneAtATime(t *testing.T) {
	f := newCheckFixture(t)
	ctx := t.Context()
	checks, ok := f.js.(ProjectChecks)
	require.True(t, ok)

	ids := make(chan string, 8)
	var wg sync.WaitGroup
	for range cap(ids) {
		wg.Go(func() {
			id, _, err := checks.CreateProjectCheck(ctx, NewProjectCheckJob(f.wsID, f.wsSlug, f.projectID, "main", ""))
			assert.NoError(t, err)
			ids <- id
		})
	}
	wg.Wait()
	close(ids)
	first := <-ids
	for id := range ids {
		assert.Equal(t, first, id)
	}

	since := time.Now().Add(-time.Minute)
	failed, err := checks.ProjectCheckFailedSince(ctx, f.wsID, f.projectID, "main", since)
	require.NoError(t, err)
	assert.False(t, failed)
	_, epoch, err := f.js.ClaimJob(ctx, first)
	require.NoError(t, err)
	_, err = f.js.FailJob(ctx, first, epoch, "the store is away")
	require.NoError(t, err)
	failed, err = checks.ProjectCheckFailedSince(ctx, f.wsID, f.projectID, "main", since)
	require.NoError(t, err)
	assert.True(t, failed)

	f.check(t, "")
	failed, err = checks.ProjectCheckFailedSince(ctx, f.wsID, f.projectID, "main", since)
	require.NoError(t, err)
	assert.False(t, failed, "the newest check completed")
}

// TestProjectCheck_EndToEnd runs a project-wide check through the durable
// worker path over the PostgreSQL stores. Every item of the stream is checked
// at the source language under the project's voice and the workspace's
// terms. Each item's tally is written, and the job reports its progress in
// items and completes.
func TestProjectCheck_EndToEnd(t *testing.T) {
	f := newCheckFixture(t)
	ctx, cs, js, deps := t.Context(), f.cs, f.js, f.deps
	projectID, wsID, wsSlug := f.projectID, f.wsID, f.wsSlug
	job := NewProjectCheckJob(wsID, wsSlug, projectID, "", "member-a")
	assert.Equal(t, "project-check", job.Kind())
	require.NoError(t, js.CreateJob(ctx, job))
	require.NoError(t, processJobWithDeps(ctx, deps, job.ID))

	got, err := js.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusCompleted, got.Status, got.Error)
	assert.Equal(t, 2, got.DoneBlocks, "progress counts items")
	assert.Equal(t, 2, got.TotalBlocks)
	assert.Equal(t, 100, got.Progress)

	items, err := cs.ListItems(ctx, projectID, "main")
	require.NoError(t, err)
	idOf := map[string]string{}
	for _, it := range items {
		idOf[it.Name] = it.ID
	}
	tallies, err := cs.ListItemCheckTallies(ctx, projectID, "main")
	require.NoError(t, err)
	require.Len(t, tallies, 2)
	byItem := map[string]store.ItemCheckTally{}
	for _, tl := range tallies {
		byItem[tl.ItemID] = tl
		assert.False(t, tl.CheckedAt.IsZero())
	}
	a := byItem[idOf["docs/a.md"]]
	assert.Equal(t, 2, a.Findings, "the forbidden term and the competitor's name")
	assert.Equal(t, 1, a.Fixable, "the term rule names a replacement; the pattern none")
	rules := map[string]store.RuleTally{}
	for _, r := range a.Rules {
		rules[r.Key] = r
	}
	require.Len(t, rules, 2, "%+v", a.Rules)
	cheap := rules["terms.vocabulary:cheap"]
	assert.Equal(t, "cheap", cheap.Subject)
	assert.Equal(t, "c-affordable", cheap.ConceptID)
	assert.Equal(t, 1, cheap.Count)
	assert.True(t, cheap.Fails)
	pattern := rules[`voice.style:\bLocalizely\b`]
	assert.Equal(t, 1, pattern.Count, "the pattern names the voice rule: %+v", a.Rules)
	assert.Contains(t, pattern.Message, "Name no competitor")
	require.NotNil(t, a.OverLimit, "the check counts the blocks over a limit")
	assert.Zero(t, *a.OverLimit, "no limit binds where no collection places the item")
	b := byItem[idOf["docs/b.md"]]
	assert.Zero(t, b.Findings)
	assert.Zero(t, b.Fixable)
	assert.Empty(t, b.Rules)

	// An item deleted since takes its tally with it at the next check.
	require.NoError(t, cs.DeleteItem(ctx, projectID, "main", "docs/b.md"))
	again := NewProjectCheckJob(wsID, wsSlug, projectID, "main", "member-a")
	require.NoError(t, js.CreateJob(ctx, again))
	require.NoError(t, processJobWithDeps(ctx, deps, again.ID))
	tallies, err = cs.ListItemCheckTallies(ctx, projectID, "main")
	require.NoError(t, err)
	require.Len(t, tallies, 1)
	assert.Equal(t, idOf["docs/a.md"], tallies[0].ItemID)
}

// TestProjectCheck_EmptyStreamIsDone: a check of a stream with no items
// completes with its progress at the end, not at the start.
func TestProjectCheck_EmptyStreamIsDone(t *testing.T) {
	db := pgtest.NewTestDB(t)
	ctx := t.Context()
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	js, err := NewJobStore(db)
	require.NoError(t, err)
	require.NoError(t, cs.CreateProject(ctx, &store.Project{ID: "proj-empty", Name: "Empty", DefaultSourceLanguage: "en", WorkspaceID: "ws-empty"}))

	job := NewProjectCheckJob("ws-empty", "empty", "proj-empty", "main", "member-a")
	require.NoError(t, js.CreateJob(ctx, job))
	require.NoError(t, processJobWithDeps(ctx, &WorkerDeps{JobStore: js, ContentStore: cs}, job.ID))
	got, err := js.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StatusCompleted, got.Status, got.Error)
	assert.Equal(t, 100, got.Progress)
}

func TestOverALimitCountsALengthFindingOnce(t *testing.T) {
	assert.False(t, overALimit(nil))
	assert.False(t, overALimit([]ItemFinding{{Finding: check.Finding{Category: "terms"}}}))
	assert.True(t, overALimit([]ItemFinding{
		{Finding: check.Finding{Category: check.CategoryMaxChars}},
		{Finding: check.Finding{Category: check.CategoryMaxLines}},
	}))
}
