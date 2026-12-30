package removal

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/memory"
	"github.com/neokapi/neokapi/bowrain/storage/staging"
	"github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey"
	"github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/core/model"
	fwmemory "github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// save writes what a workspace has through the stores of the server.
func (w *world) save(t *testing.T, of tenant) {
	t.Helper()
	ctx := t.Context()
	key, err := storekey.Of(ctx, storekey.In(w.db), of.id)
	require.NoError(t, err)

	tb, err := terms.NewPostgresStoreFromDB(w.db, key)
	require.NoError(t, err)
	require.NoError(t, tb.AddConcept(ctx, termtypes.Concept{ID: "harbour", Terms: []termtypes.Term{{Text: "Harbour", Locale: "en"}}}))
	tm, err := memory.NewPostgresStoreFromDB(w.db, key)
	require.NoError(t, err)
	require.NoError(t, tm.Add(ctx, fwmemory.Entry{
		ID: "entry-1", Variants: map[model.LocaleID][]model.Run{"en": {{Text: &model.TextRun{Text: "Harbour"}}}},
	}))

	quota, err := jobs.NewQuotaStore(w.db)
	require.NoError(t, err)
	require.NoError(t, quota.RecordUsage(ctx, jobs.AIUsageRecord{WorkspaceID: of.id, ProjectID: of.project, Operation: "translate", TotalTokens: 7}))
	_, _, err = quota.ReserveQuota(ctx, of.id, "job-1", 5)
	require.NoError(t, err)

	owner := "ada-" + of.id
	require.NoError(t, store.NewPreferenceStore(w.db.DB).Upsert(ctx, &store.NotificationPreference{
		UserID: owner, WorkspaceID: of.id, Category: store.CategoryTask, Email: true,
	}))
	require.NoError(t, store.NewDigestStore(w.db.DB).UpsertSettings(ctx, &store.DigestSettings{
		UserID: owner, WorkspaceID: of.id, Frequency: store.DigestDaily,
	}))
	require.NoError(t, store.NewActivityStore(w.db.DB).Create(ctx, &store.Activity{WorkspaceID: of.id, ProjectID: of.project, ActorID: owner}))
	_, err = store.NewProviderConfigStore(w.db.DB, nil).Upsert(ctx, &store.ProviderConfig{
		WorkspaceID: of.id, WorkspaceSlug: of.address, Name: "Our own key", Type: "openai", APIKey: "a key",
	})
	require.NoError(t, err)

	translations, err := jobs.NewJobStore(w.db)
	require.NoError(t, err)
	require.NoError(t, translations.CreateJob(ctx, &jobs.TranslationJob{
		ID: "saved-" + of.id, WorkspaceID: of.id, WorkspaceSlug: of.address, ProjectID: of.project, ItemName: "guide.md", TargetLocale: "nb",
	}))
	extractions, err := jobs.NewExtractionJobStore(w.db)
	require.NoError(t, err)
	require.NoError(t, extractions.CreateExtractionJob(ctx, &jobs.ExtractionJob{
		ID: "saved-" + of.id, WorkspaceID: of.id, WorkspaceSlug: of.address, ProjectID: of.project, ItemName: "guide.md", Locale: "nb",
	}))
	scans, err := jobs.NewContextScanJobStore(w.db)
	require.NoError(t, err)
	require.NoError(t, scans.CreateContextScanJob(ctx, &jobs.ContextScanJob{ID: "saved-" + of.id, WorkspaceID: of.id, WorkspaceSlug: of.address}))
}

// keep uploads the files that a workspace has: a picture, a file for a scan, and a
// push that is not finished. It returns those that no other workspace has.
func (w *world) keep(t *testing.T, of tenant) []string {
	t.Helper()
	shared, own := w.upload(t, "shared", ""), w.upload(t, "a picture of "+of.id, "")
	scanned := w.upload(t, "a scanned file of "+of.id, "")
	sum := sha256.Sum256([]byte("blocks"))
	digest := hex.EncodeToString(sum[:])
	part := w.upload(t, "blocks", staging.ChunkKey(of.id, of.project, digest))
	manifest := w.upload(t, fmt.Sprintf(`{"project_id": %q, "chunks": [{"hash": %q}]}`, of.project, digest), "")
	w.row(t, "assets", map[string]any{"id": "own-" + of.id, "project_id": of.project, "blob_key": own})
	w.row(t, "assets", map[string]any{"id": "shared-" + of.id, "project_id": of.project, "blob_key": shared})
	w.row(t, "context_scan_jobs", map[string]any{
		"workspace_id": of.id, "workspace_slug": of.address, "request": fmt.Sprintf(`{"upload_keys": [%q, %q]}`, scanned, shared),
	})
	w.row(t, "translation_jobs", map[string]any{
		"workspace_id": of.id, "workspace_slug": of.address, "project_id": of.project, "item_name": jobs.SyncPushItemName, "model": manifest,
	})
	return []string{own, scanned, part, manifest}
}

// everything writes to every table of the list, through the stores as well, and
// the files.
func (w *world) everything(t *testing.T, of tenant) (files []string) {
	t.Helper()
	w.fill(t, of)
	w.save(t, of)
	return w.keep(t, of)
}

// less are the rows of all that are not in without.
func less(all, without map[string][]string) map[string][]string {
	rest := map[string][]string{}
	for name, rows := range all {
		old := map[string]int{}
		for _, row := range without[name] {
			old[row]++
		}
		for _, row := range rows {
			if old[row]--; old[row] < 0 {
				rest[name] = append(rest[name], row)
			}
		}
	}
	return rest
}

// side is one of the two workspaces of a test, with the rows and files it made.
type side struct {
	w           *world
	id, project string
	rows        map[string][]string
	files       []string
}

// made records what do adds to the database.
func (s *side) made(t *testing.T, do func()) {
	t.Helper()
	before := s.w.contents(t)
	do()
	for name, rows := range less(s.w.contents(t), before) {
		s.rows[name] = append(s.rows[name], rows...)
	}
}

func (s *side) opens(t *testing.T, address string) {
	t.Helper()
	s.made(t, func() { s.w.open(t, s.id, address, s.project) })
}

// moves changes the address. The former one is free for another workspace at once.
func (s *side) moves(t *testing.T, address string) {
	t.Helper()
	s.made(t, func() {
		require.NoError(t, s.w.auth.ChangeAddress(t.Context(), s.id, address, time.Now().Add(-time.Minute)))
	})
}

func (s *side) works(t *testing.T) {
	t.Helper()
	s.made(t, func() { s.files = append(s.files, s.w.everything(t, s.w.tenant(t, s.id))...) })
}

// The deletion of a workspace reaches no row and no file of another one, also when
// the two have had the same address.
func TestAnotherWorkspaceKeepsEverything(t *testing.T) {
	for name, meet := range map[string]func(t *testing.T, gone, stays *side){
		"at another address": func(t *testing.T, gone, stays *side) {
			gone.opens(t, "fernwell")
			stays.opens(t, "acme")
			gone.works(t)
			stays.works(t)
			gone.w.close(t)
		},
		"created at the same address after the deletion": func(t *testing.T, gone, stays *side) {
			gone.opens(t, "fernwell")
			gone.works(t)
			gone.w.close(t)
			stays.opens(t, "fernwell")
			stays.works(t)
		},
		"created at an address that the deleted one had": func(t *testing.T, gone, stays *side) {
			gone.opens(t, "fernwell")
			gone.made(t, func() { gone.w.withAddress(t, gone.w.tenant(t, goneID)) })
			gone.moves(t, "harbour")
			stays.opens(t, "fernwell")
			stays.works(t)
			gone.works(t)
			gone.w.close(t)
		},
		"moved to an address that the deleted one had": func(t *testing.T, gone, stays *side) {
			gone.opens(t, "fernwell")
			stays.opens(t, "acme")
			gone.moves(t, "harbour")
			stays.moves(t, "fernwell")
			stays.works(t)
			gone.works(t)
			gone.w.close(t)
		},
		"moved away before the deleted one was created there": func(t *testing.T, gone, stays *side) {
			stays.opens(t, "fernwell")
			stays.works(t)
			stays.moves(t, "harbour")
			gone.opens(t, "fernwell")
			gone.works(t)
			gone.w.close(t)
		},
		"moved away before the deleted one moved there": func(t *testing.T, gone, stays *side) {
			gone.opens(t, "acme")
			stays.opens(t, "fernwell")
			stays.works(t)
			stays.moves(t, "harbour")
			gone.moves(t, "fernwell")
			gone.works(t)
			gone.w.close(t)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newServer(t)
			gone := &side{w: w, id: goneID, project: goneProject, rows: map[string][]string{}}
			stays := &side{w: w, id: staysID, project: staysProject, rows: map[string][]string{}}
			meet(t, gone, stays)
			// What a person has stays when their workspace is deleted.
			for name := range kept {
				delete(gone.rows, name)
			}
			want := less(w.contents(t), gone.rows)
			for _, table := range Tables() {
				assert.NotEmpty(t, gone.rows[table], "%s has no row of the deleted workspace, so this test shows nothing for it", table)
				assert.NotEmpty(t, want[table], "%s has no row of the other workspace, so this test shows nothing for it", table)
			}

			for range 2 {
				w.again(t)
				require.Equal(t, "empty 0", w.state(t), w.text(t, `SELECT last_error FROM workspace_deletions`))
			}

			got := w.contents(t)
			for _, table := range slices.Sorted(maps.Keys(w.schema(t))) {
				assert.Equal(t, want[table], got[table], table)
			}
			assert.Equal(t, []string{"cus-" + goneID}, slices.Compact(w.payments.ended))
			for _, key := range gone.files {
				assert.False(t, w.has(t, key), "a file of the deleted workspace")
			}
			for _, key := range append(stays.files, w.key(t, "shared")) {
				assert.True(t, w.has(t, key), "a file of the other workspace")
			}
			for chain, valid := range map[string]bool{stays.id: true, stays.project: true, gone.id: false, gone.project: false} {
				result, err := w.audits.VerifyChain(t.Context(), chain)
				require.NoError(t, err)
				assert.True(t, result.Valid, chain)
				assert.Equal(t, valid, result.Rows > 0, chain)
			}
		})
	}
}

// kapi.yaml keeps the id of a project, so a deleted project and a new one can have the
// same. The worker looks at a deleted workspace again while the new one is in use.
func TestAProjectWithTheIDOfADeletedOneKeepsEverything(t *testing.T) {
	for name, of := range map[string]tenant{
		"in another workspace": {id: staysID, key: staysKey, address: staysKey, project: goneProject},
		"in no workspace":      {key: "_anon", address: "_anon", project: goneProject},
	} {
		// The worker makes its second look after the project is created, or it is in the
		// middle of it.
		for when, look := range map[string]func(w *world, create func()){
			"before":     func(w *world, create func()) { create(); w.again(t) },
			"in between": func(w *world, create func()) { w.createDuring(t, create) },
		} {
			t.Run(name+", created "+when, func(t *testing.T) {
				w := newWorld(t)
				w.everything(t, w.tenant(t, goneID))
				w.close(t)
				w.remover.Sweep(t.Context())
				require.Equal(t, "empty 0", w.state(t))
				var files []string
				made := map[string][]string{}

				look(w, func() {
					before := w.contents(t)
					w.exec(t, `INSERT INTO projects (id, name, workspace_id) VALUES ($1, 'Docs', $2)`, of.project, of.id)
					if of.id == "" {
						require.NoError(t, w.auth.CreateUser(t.Context(), &platauth.User{ID: "ada-", Email: "ada@fernwell.test"}))
					}
					w.fill(t, of)
					files = w.keep(t, of)
					made = less(w.contents(t), before)
				})

				require.Equal(t, "empty 0", w.state(t), w.text(t, `SELECT last_error FROM workspace_deletions`))
				for _, tab := range tables {
					if strings.Contains(tab.where, "{projects}") {
						assert.NotEmpty(t, made[tab.name], "%s has no row of the new project, so this test shows nothing for it", tab.name)
					}
				}
				for name, rows := range less(made, w.contents(t)) {
					assert.Empty(t, rows, "%s lost rows of the new project", name)
				}
				for _, key := range files {
					assert.True(t, w.has(t, key), "a file of the new project")
				}
			})
		}
	}
}

// createDuring runs create while the worker is in the middle of its second look: it waits
// for a late row in one of the first tables, which another transaction has locked.
func (w *world) createDuring(t *testing.T, create func()) {
	t.Helper()
	w.row(t, "translation_jobs", map[string]any{"id": "late", "project_id": goneProject})
	tx, err := w.db.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(t.Context(), `SELECT FROM translation_jobs WHERE id = 'late' FOR UPDATE`)
	require.NoError(t, err)
	w.exec(t, `UPDATE workspace_deletions SET next_attempt_at = $1`, time.Now())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.remover.Sweep(t.Context())
	}()
	require.Eventually(t, func() bool {
		return w.count(t, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`) > 0
	}, 30*time.Second, 20*time.Millisecond)

	create()

	require.NoError(t, tx.Rollback())
	<-done
	assert.Zero(t, w.count(t, `SELECT count(*) FROM translation_jobs WHERE id = 'late'`), "the late row of the deleted project")
}

// A deletion without the id or the key of its workspace deletes nothing.
func TestAnIncompleteDeletionDeletesNothing(t *testing.T) {
	for name, change := range map[string]string{
		"key":     `UPDATE workspace_deletions SET store_key = ''`,
		"id":      `UPDATE workspace_deletions SET workspace_id = ''`,
		"project": `UPDATE workspace_deletions SET project_ids = '{p-gone,""}'`,
		"address": `UPDATE workspace_deletions SET addresses = '[{"slug": ""}]'`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.everything(t, w.tenant(t, staysID))
			w.everything(t, w.tenant(t, goneID))
			// What a project has that nobody has claimed.
			w.exec(t, `INSERT INTO projects (id, name, workspace_id) VALUES ('p-unclaimed', 'Docs', '')`)
			require.NoError(t, w.auth.CreateUser(t.Context(), &platauth.User{ID: "ada-", Email: "ada@fernwell.test"}))
			w.fill(t, tenant{key: "_anon", address: "_anon", project: "p-unclaimed"})
			w.close(t)
			before := w.contents(t)
			w.exec(t, change)

			w.again(t)

			assert.Equal(t, "open 1", w.state(t))
			assert.Equal(t, before, w.contents(t))
			assert.Empty(t, w.payments.ended)
		})
	}
}

// A workspace gets the id or the key of a deleted one only when its deletion is
// finished. Until then a deletion that meets one stops.
func TestADeletionStopsAtASharedKey(t *testing.T) {
	for name, change := range map[string]string{
		"key":     `UPDATE workspaces SET store_key = 'fernwell' WHERE id = 'ws-stays'`,
		"address": `UPDATE workspaces SET slug = 'fernwell', store_key = '' WHERE id = 'ws-stays'`,
		"id":      `UPDATE workspaces SET store_key = 'ws-gone' WHERE id = 'ws-stays'`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.fill(t, w.tenant(t, goneID))
			w.close(t)
			w.exec(t, change)
			before := w.contents(t)

			w.again(t)

			assert.Equal(t, "open 1", w.state(t))
			assert.Contains(t, w.text(t, `SELECT last_error FROM workspace_deletions`), "another workspace has the id or the key")
			assert.Equal(t, before, w.contents(t))
		})
	}
}

// A worker that stopped for longer than hold still has the deletion that another
// one has finished. The key can be of a new workspace by then.
func TestALateWorkerDeletesNothing(t *testing.T) {
	w := newWorld(t)
	w.close(t)
	late, err := w.auth.NextWorkspaceDeletion(t.Context(), 0)
	require.NoError(t, err)
	w.remover.now = func() time.Time { return time.Now().Add(25 * time.Hour) }
	w.again(t)
	require.Equal(t, "finished 0", w.state(t))
	stays := w.open(t, "ws-new", goneKey, "p-new")
	require.Equal(t, goneKey, stays.key, "the key is free again")
	w.everything(t, stays)
	before := w.contents(t)

	w.remover.attempt(t.Context(), w.remover.workspaceWork(late))
	assert.Equal(t, before, w.contents(t), "from the start")
	require.ErrorIs(t, w.remover.deleteRows(t.Context(), late), auth.ErrDeletionFinished)
	_, err = w.remover.deleteBatch(t.Context(), late, `DELETE FROM tb_concepts WHERE workspace_id = $1`, []any{goneKey}, false)
	require.ErrorIs(t, err, auth.ErrDeletionFinished)

	assert.Equal(t, before, w.contents(t), "in the middle")
	assert.Equal(t, "finished 0", w.state(t))
}
