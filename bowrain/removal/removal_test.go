package removal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/graph"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/migrations"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/storage/localblob"
	"github.com/neokapi/neokapi/bowrain/storage/staging"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	corestorage "github.com/neokapi/neokapi/core/storage"
)

func TestMain(m *testing.M) {
	pgtest.UseTemplate(func(db *storage.PgDB) error { return migrations.Apply(db, nil) })
	os.Exit(m.Run())
}

// payments records the customers whose payments were ended.
type payments struct {
	ended []string
	err   error
}

func (p *payments) EndCustomer(_ context.Context, id string) error {
	if p.err != nil {
		return p.err
	}
	p.ended = append(p.ended, id)
	return nil
}

// world is a server with two workspaces: "gone" is deleted, and "stays" is not.
type world struct {
	db       *storage.PgDB
	auth     *auth.PostgresAuthStore
	files    corestorage.BlobStore
	payments *payments
	remover  *Remover
}

const (
	goneID, goneKey, goneProject    = "ws-gone", "fernwell", "p-gone"
	staysID, staysKey, staysProject = "ws-stays", "acme", "p-stays"
)

func newWorld(t *testing.T) *world {
	t.Helper()
	db := pgtest.NewTestDB(t)
	store, err := auth.NewAuthStoreFromDB(db)
	require.NoError(t, err)
	require.NoError(t, graph.NewSQLGraphStore(db.Pool()).EnsureGraph(t.Context()))
	files, err := localblob.New(t.TempDir())
	require.NoError(t, err)
	w := &world{db: db, auth: store, files: files, payments: &payments{}}
	w.remover = &Remover{DB: db, Deletions: store, Files: files, Payments: w.payments}
	for _, one := range [][3]string{{goneID, goneKey, goneProject}, {staysID, staysKey, staysProject}} {
		require.NoError(t, store.CreateWorkspace(t.Context(), &platauth.Workspace{ID: one[0], Name: one[1], Slug: one[1]}))
		w.exec(t, `INSERT INTO projects (id, name, workspace_id) VALUES ($1, 'Docs', $2)`, one[2], one[0])
		require.NoError(t, store.CreateUser(t.Context(), &platauth.User{ID: "ada-" + one[0], Email: one[0] + "@fernwell.test"}))
	}
	return w
}

func (w *world) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	_, err := w.db.ExecContext(t.Context(), query, args...)
	require.NoError(t, err, query)
}

func (w *world) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, w.db.QueryRowContext(t.Context(), query, args...).Scan(&n), query)
	return n
}

func (w *world) text(t *testing.T, query string, args ...any) string {
	t.Helper()
	var s string
	require.NoError(t, w.db.QueryRowContext(t.Context(), query, args...).Scan(&s), query)
	return s
}

// close deletes the workspace "gone" as its owner does.
func (w *world) close(t *testing.T) {
	t.Helper()
	require.NoError(t, w.auth.DeleteWorkspace(t.Context(), goneID, "ada"))
}

// again makes the deletion due now.
func (w *world) again(t *testing.T) {
	t.Helper()
	w.exec(t, `UPDATE workspace_deletions SET next_attempt_at = $1`, time.Now())
	w.remover.Sweep(t.Context())
}

// state is where the deletion of "gone" is.
func (w *world) state(t *testing.T) string {
	t.Helper()
	return w.text(t, `SELECT CASE WHEN finished_at IS NOT NULL THEN 'finished' WHEN emptied_at IS NOT NULL THEN 'empty' ELSE 'open' END
		|| ' ' || attempts FROM workspace_deletions`)
}

// row writes a row with the given values. Every other column that needs a value
// gets one that no other row has.
func (w *world) row(t *testing.T, table string, values map[string]any) {
	t.Helper()
	rows, err := w.db.QueryContext(t.Context(),
		`SELECT column_name, data_type, is_nullable = 'NO' AND column_default IS NULL AND is_identity = 'NO'
		 FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = $1`, table)
	require.NoError(t, err)
	defer rows.Close()
	var columns, marks []string
	var args []any
	rowNumber++
	for rows.Next() {
		var name, kind string
		var needed bool
		require.NoError(t, rows.Scan(&name, &kind, &needed))
		value, given := values[name]
		if !given && !needed {
			continue
		}
		if !given {
			switch kind {
			case "text":
				value = fmt.Sprintf("%s-%d", name, rowNumber)
			case "integer", "bigint", "double precision", "real", "smallint", "numeric":
				value = rowNumber
			case "boolean":
				value = false
			case "jsonb", "json":
				value = "{}"
			case "timestamp with time zone":
				value = time.Now()
			case "date":
				value = "2026-12-01"
			default:
				t.Fatalf("no value for %s.%s of type %s", table, name, kind)
			}
		}
		args = append(args, value)
		columns, marks = append(columns, name), append(marks, fmt.Sprintf("$%d", len(args)))
	}
	require.NoError(t, rows.Err())
	w.exec(t, fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s)`, table, strings.Join(columns, ", "), strings.Join(marks, ", ")), args...)
}

var rowNumber int

var byColumn = regexp.MustCompile(`(\w+) = ANY\(\{(\w+)\}\)`)

// fill writes rows of a workspace to every table of the list: one for each way
// that a row can belong to it.
func (w *world) fill(t *testing.T, id, key, project string) {
	t.Helper()
	jobID, activityID, runID := "job-"+id, "activity-"+id, "run-"+id
	w.row(t, "automation_runs", map[string]any{"id": runID, "project_id": project})
	for _, tab := range slices.Backward(tables) {
		switch tab.name {
		case "push_applies":
			w.row(t, tab.name, map[string]any{"job_id": jobID})
			continue
		case "activity_rollup_events":
			w.row(t, tab.name, map[string]any{"activity_id": activityID})
			continue
		case "automation_logs":
			w.row(t, tab.name, map[string]any{"run_id": runID})
			continue
		case "graph_nodes":
			w.row(t, tab.name, map[string]any{"id": "collection:" + id, "properties": `{"workspace": "` + id + `"}`})
			w.row(t, tab.name, map[string]any{"id": "block-" + id, "properties": `{"project_id": "` + project + `"}`})
			continue
		case "graph_edges":
			w.row(t, tab.name, map[string]any{"source": "collection:" + id, "target": "block-" + id, "properties": `{"workspace": "` + id + `"}`})
			continue
		case "translation_jobs":
			w.row(t, tab.name, map[string]any{"id": jobID, "workspace_id": id})
		case "activities":
			w.row(t, tab.name, map[string]any{"id": activityID, "workspace_id": id})
		case "notifications":
			w.row(t, tab.name, map[string]any{"link_url": "/" + key + "/settings/billing", "project_id": ""})
		}
		for _, m := range byColumn.FindAllStringSubmatch(tab.where, -1) {
			for _, value := range map[string][]string{"names": {id, key}, "projects": {project}}[m[2]] {
				// A quota is one row for each workspace, found by its key.
				if tab.name == "ai_quotas" && (m[1] == "workspace_id") != (value == id) {
					continue
				}
				values := map[string]any{m[1]: value}
				switch tab.name {
				case "project_members":
					values["user_id"] = "ada-" + id
				case "subscriptions":
					values["stripe_customer_id"] = "cus-" + value
				}
				w.row(t, tab.name, values)
			}
		}
	}
}

// rows counts the rows of every table of the list, and of those below a project.
func (w *world) rows(t *testing.T) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for _, name := range append(Tables(), "projects", "automation_runs", "workspaces") {
		counts[name] = w.count(t, `SELECT count(*) FROM `+name)
	}
	return counts
}

func TestADeletedWorkspaceLeavesNoRow(t *testing.T) {
	w := newWorld(t)
	w.fill(t, staysID, staysKey, staysProject)
	want := w.rows(t)
	want["workspaces"], want["projects"] = 1, 1
	w.fill(t, goneID, goneKey, goneProject)
	for name, n := range w.rows(t) {
		assert.Greater(t, n, want[name], "%s has no row of the workspace, so this test shows nothing for it", name)
	}

	w.close(t)
	w.remover.Sweep(t.Context())

	assert.Equal(t, "empty 0", w.state(t), w.text(t, `SELECT last_error FROM workspace_deletions`))
	assert.Equal(t, want, w.rows(t), "the other workspace keeps every row")
	assert.Equal(t, []string{"cus-" + goneID}, w.payments.ended)
}

// A request or a job that was on its way when the workspace closed can still
// write a row. The attempts of the first day delete it.
func TestALateRowIsDeletedToo(t *testing.T) {
	w := newWorld(t)
	w.close(t)
	w.remover.Sweep(t.Context())
	require.Equal(t, "empty 0", w.state(t))
	w.row(t, "tb_concepts", map[string]any{"workspace_id": goneKey})
	w.row(t, "block_history", map[string]any{"project_id": goneProject})
	w.row(t, "subscriptions", map[string]any{"workspace_id": goneID, "stripe_customer_id": "cus_late"})
	w.row(t, "projects", map[string]any{"id": "p-late", "workspace_id": goneID})

	w.remover.Sweep(t.Context())
	require.Equal(t, 1, w.count(t, `SELECT count(*) FROM tb_concepts`), "it is not due yet")
	w.again(t)

	assert.Zero(t, w.count(t, `SELECT count(*) FROM tb_concepts`))
	assert.Zero(t, w.count(t, `SELECT count(*) FROM block_history`), "a project that is gone is still in the deletion")
	assert.Zero(t, w.count(t, `SELECT count(*) FROM projects WHERE workspace_id = $1`, goneID))
	assert.Contains(t, w.payments.ended, "cus_late")
	assert.Equal(t, "empty 0", w.state(t))
}

func TestADeletionIsFinishedAfterADay(t *testing.T) {
	w := newWorld(t)
	w.exec(t, `UPDATE workspaces SET stripe_customer_id = 'cus_1' WHERE id = $1`, goneID)
	w.close(t)
	w.remover.Sweep(t.Context())
	w.remover.now = func() time.Time { return time.Now().Add(23 * time.Hour) }
	w.again(t)
	require.Equal(t, "empty 0", w.state(t))

	w.remover.now = func() time.Time { return time.Now().Add(25 * time.Hour) }
	w.again(t)

	assert.Equal(t, "finished 0", w.state(t))
	assert.Equal(t, goneID+"|ada||{}|{}|{}", w.text(t,
		`SELECT concat_ws('|', workspace_id, requested_by, store_key, addresses, project_ids, customer_ids) FROM workspace_deletions`),
		"only the ids of the workspace and of the person stay")
	ended := len(w.payments.ended)
	w.again(t)
	assert.Len(t, w.payments.ended, ended, "a finished deletion is not looked at again")
	deleted, err := w.auth.WorkspaceDeleted(t.Context(), goneID)
	require.NoError(t, err)
	assert.True(t, deleted)
}

// A step that fails keeps the deletion open, and the others are done.
func TestAFailedStepIsTriedAgain(t *testing.T) {
	w := newWorld(t)
	w.exec(t, `UPDATE workspaces SET stripe_customer_id = 'cus_1' WHERE id = $1`, goneID)
	w.row(t, "tb_concepts", map[string]any{"workspace_id": goneKey})
	w.payments.err = errors.New("Stripe is not available")
	w.close(t)

	w.remover.Sweep(t.Context())

	assert.Equal(t, "open 1", w.state(t))
	assert.Contains(t, w.text(t, `SELECT last_error FROM workspace_deletions`), "Stripe is not available")
	assert.Zero(t, w.count(t, `SELECT count(*) FROM tb_concepts`), "the content is gone at once")
	w.payments.err = nil
	w.remover.Sweep(t.Context())
	require.Empty(t, w.payments.ended, "the next attempt waits")

	w.again(t)

	assert.Equal(t, []string{"cus_1"}, w.payments.ended, "the customer is in the deletion, also without its row")
	assert.Equal(t, "empty 0", w.state(t))
}

// A worker without a key for Stripe or without the file store cannot finish.
func TestAMissingServiceKeepsItOpen(t *testing.T) {
	w := newWorld(t)
	w.exec(t, `UPDATE workspaces SET stripe_customer_id = 'cus_1' WHERE id = $1`, goneID)
	picture := w.upload(t, "a picture", "")
	w.row(t, "assets", map[string]any{"project_id": goneProject, "blob_key": picture})
	w.close(t)
	w.remover.Payments = nil
	w.remover.Files = nil

	w.remover.Sweep(t.Context())

	assert.Equal(t, "open 1", w.state(t))
	failure := w.text(t, `SELECT last_error FROM workspace_deletions`)
	assert.Contains(t, failure, "no key for Stripe")
	assert.Contains(t, failure, "no file store")
	assert.Equal(t, 1, w.count(t, `SELECT count(*) FROM assets`), "the rows stay that the files are found with")

	w.remover.Payments, w.remover.Files = w.payments, w.files
	w.again(t)
	assert.Equal(t, "empty 0", w.state(t))
	assert.False(t, w.has(t, picture))
}

func (w *world) upload(t *testing.T, content, key string) string {
	t.Helper()
	ref, err := w.files.Upload(t.Context(), []byte(content), corestorage.UploadOptions{Key: key})
	require.NoError(t, err)
	return ref.Key
}

func (w *world) has(t *testing.T, key string) bool {
	t.Helper()
	there, err := w.files.Exists(t.Context(), key)
	require.NoError(t, err)
	return there
}

// A file is stored once for every workspace that has the same content.
func TestFilesOfAnotherWorkspaceStay(t *testing.T) {
	w := newWorld(t)
	own, shared, variant := w.upload(t, "own", ""), w.upload(t, "shared", ""), w.upload(t, "own variant", "")
	scanned, sharedScan := w.upload(t, "a scanned file", ""), w.upload(t, "a file two scans have", "")
	unclaimed := w.upload(t, "in a project nobody claimed", "")
	w.row(t, "assets", map[string]any{"id": "a1", "project_id": goneProject, "blob_key": own})
	w.row(t, "assets", map[string]any{"id": "a2", "project_id": goneProject, "blob_key": shared})
	w.row(t, "assets", map[string]any{"id": "a3", "project_id": goneProject, "blob_key": unclaimed})
	w.row(t, "asset_variants", map[string]any{"asset_id": "a1", "locale": "nb", "blob_key": variant})
	w.row(t, "assets", map[string]any{"id": "b1", "project_id": staysProject, "blob_key": shared})
	w.row(t, "projects", map[string]any{"id": "p-unclaimed", "workspace_id": ""})
	w.row(t, "assets", map[string]any{"id": "c1", "project_id": "p-unclaimed", "blob_key": unclaimed})
	w.row(t, "context_scan_jobs", map[string]any{"workspace_id": goneID,
		"request": fmt.Sprintf(`{"upload_keys": [%q, %q]}`, scanned, sharedScan)})
	w.row(t, "context_scan_jobs", map[string]any{"workspace_id": staysID, "request": fmt.Sprintf(`{"upload_keys": [%q]}`, sharedScan)})
	w.close(t)

	w.remover.Sweep(t.Context())

	require.Equal(t, "empty 0", w.state(t))
	for name, key := range map[string]string{"own": own, "variant": variant, "scanned": scanned} {
		assert.False(t, w.has(t, key), "%s is deleted", name)
	}
	for name, key := range map[string]string{"shared": shared, "shared scan": sharedScan, "unclaimed": unclaimed} {
		assert.True(t, w.has(t, key), "%s is kept", name)
	}
	assert.Equal(t, 2, w.count(t, `SELECT count(*) FROM assets`))
}

// The content of a push that was not finished is in parts that only its manifest
// lists.
func TestThePartsOfAnUnfinishedPushAreDeleted(t *testing.T) {
	w := newWorld(t)
	sum := sha256.Sum256([]byte("blocks"))
	digest := hex.EncodeToString(sum[:])
	part := w.upload(t, "blocks", staging.ChunkKey(goneID, goneProject, digest))
	other := w.upload(t, "blocks", staging.ChunkKey(staysID, staysProject, digest))
	manifest := w.upload(t, fmt.Sprintf(`{"chunks": [{"hash": %q}]}`, digest), "")
	w.row(t, "translation_jobs", map[string]any{
		"workspace_id": goneID, "project_id": goneProject, "item_name": jobs.SyncPushItemName, "model": manifest,
	})
	w.close(t)

	w.remover.Sweep(t.Context())

	require.Equal(t, "empty 0", w.state(t))
	assert.False(t, w.has(t, part))
	assert.False(t, w.has(t, manifest))
	assert.True(t, w.has(t, other), "the same blocks of another workspace stay")
}

// Publications are taken down with the rest, and a failure there is tried again.
func TestPublicationsAreTakenDown(t *testing.T) {
	w := newWorld(t)
	var calls []string
	failure := errors.New("the host does not answer")
	w.remover.TakeDown = func(_ context.Context, id string, first bool) error {
		calls = append(calls, fmt.Sprint(id, " ", first))
		return failure
	}
	w.close(t)

	w.remover.Sweep(t.Context())
	assert.Equal(t, "open 1", w.state(t))
	failure = nil
	w.again(t)
	w.again(t)

	assert.Equal(t, "empty 0", w.state(t))
	assert.Equal(t, []string{goneID + " true", goneID + " true", goneID + " false"}, calls)
}

// A worker that stops gives the deletion back, so the next one continues at once.
func TestAStoppedWorkerGivesItBack(t *testing.T) {
	w := newWorld(t)
	w.close(t)
	ctx, stop := context.WithCancel(t.Context())
	w.remover.TakeDown = func(context.Context, string, bool) error {
		stop()
		return ctx.Err()
	}

	w.remover.Sweep(ctx)
	require.Equal(t, "open 0", w.state(t))
	w.remover.TakeDown = nil
	w.remover.Sweep(t.Context())

	assert.Equal(t, "empty 0", w.state(t))
}
