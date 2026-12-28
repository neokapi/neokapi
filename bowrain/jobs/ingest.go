package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/id"
)

// ForgeIngestItemName is the sentinel ItemName that marks a job row as a
// durable forge-ingest job rather than a translation. Like "__sync_push__",
// ingest jobs ride the existing translation job table + queue so they inherit
// the claim/lease/retry/sweeper machinery without a second job system.
const ForgeIngestItemName = "__forge_ingest__"

// NewForgeIngestJob builds the durable job for one webhook- or bind-triggered
// source ingest. Field reuse on TranslationJob (mirroring the sync-push
// precedent, which carries its manifest key in Model and its stream in
// TargetLocale):
//
//   - ItemName     — the ForgeIngestItemName sentinel (routes the worker)
//   - Model        — the connector id (the job's payload key)
//   - TargetLocale — the delivery source label ("forge-webhook", "github-setup")
//   - WorkspaceID  — the connector's workspace (scopes config + fetch)
//   - ProjectID    — the project the connector feeds
//
// Everything else the ingest needs (repo, branch, credentials) is re-read from
// the persisted connector config at execution time, so a config edit between
// enqueue and execution is honored rather than replayed stale.
func NewForgeIngestJob(workspaceID, connectorID, projectID, source string) *TranslationJob {
	return &TranslationJob{
		ID:           id.New(),
		WorkspaceID:  workspaceID,
		ProjectID:    projectID,
		ItemName:     ForgeIngestItemName,
		Model:        connectorID,
		TargetLocale: source,
		Status:       StatusQueued,
	}
}

// IsForgeIngest reports whether the job is a durable forge-ingest job.
func (j *TranslationJob) IsForgeIngest() bool { return j.ItemName == ForgeIngestItemName }

// IngestConnectorID returns the connector a forge-ingest job fetches from.
func (j *TranslationJob) IngestConnectorID() string { return j.Model }

// IngestSource returns the delivery source label recorded at enqueue
// ("forge-webhook", "github-setup").
func (j *TranslationJob) IngestSource() string { return j.TargetLocale }

// SyncReadLimit is how many changed files of one sync are read for names and
// terms without a person who starts it. A sync that changes more leaves all of
// them out, and so does the first import of a connection, whatever its size.
//
// It is above what a usual merge changes, and below what a new path in a
// connection's settings or an edit of a whole folder brings: each file is a
// model call of its own, paid by the workspace. Of 1,500 merges measured in one
// repository, half changed at most 3 content files, 95 % at most 34, and 45
// merges more than 50.
const SyncReadLimit = 50

// DataFilesLeftOut is the key of the files a sync left out of the reading for
// names and terms, a JSON list. An event with it has no items and no push id.
const DataFilesLeftOut = "files_left_out"

// leaveOutTimeout bounds the record of the files a sync left out.
const leaveOutTimeout = 30 * time.Second

// ConnectorFetcher fetches all content of a connector and stores it in the
// project. It returns how many items it read and the names of the ones whose
// texts changed, also beside an error, for what it stored before the failure. The server's
// service.ConnectorService satisfies it directly; the worker wraps one with
// on-demand instantiation from the persisted config.
type ConnectorFetcher interface {
	Sync(ctx context.Context, workspaceID, connectorID, projectID string) (read int, changed []string, err error)
}

// ConnectorSyncRecorder records ingest outcomes on the persisted connector
// row, so the status path surfaces them. Satisfied by
// *bstore.ConnectorConfigStore. Both writes are best-effort: a recording
// failure never changes the ingest outcome.
type ConnectorSyncRecorder interface {
	SetImported(ctx context.Context, workspaceID, configID string, t time.Time) error
	TouchLastSync(ctx context.Context, workspaceID, configID string, t time.Time) error
	SetLastError(ctx context.Context, workspaceID, configID, msg string) error
}

// ConnectorConfigSource additionally reads the persisted (decrypted) connector
// config — the worker needs it to instantiate the connector and to derive the
// repo/branch for the push event. Satisfied by *bstore.ConnectorConfigStore.
type ConnectorConfigSource interface {
	ConnectorSyncRecorder
	Get(ctx context.Context, workspaceID, configID string, opts ...bstore.GetOption) (bstore.ConnectorConfig, error)
}

// ForgeIngestDeps is what one ingest execution needs. Every field but Fetcher
// is optional: without a recorder the outcome is only logged, without a bus no
// push event goes out, and without the two stores no file is recorded as left
// out of the reading for names and terms.
type ForgeIngestDeps struct {
	Fetcher            ConnectorFetcher
	Recorder           ConnectorSyncRecorder
	EventBus           platev.EventBus
	ContentStore       store.ContentStore
	ExtractionJobStore ExtractionJobStore
}

// ForgeIngestParams identifies one ingest: which connector to fetch, into
// which project, and the repo/branch/source labels the push event carries.
type ForgeIngestParams struct {
	WorkspaceID string
	ConnectorID string
	ProjectID   string
	Repo        string
	Branch      string
	Source      string
	// SyncID is the id of the sync in the event it publishes, as a push id is
	// for a push. A job that runs again keeps it.
	SyncID string
	// FirstImport reports that no import through the connector has completed.
	FirstImport bool
}

// ForgeIngest is the shared fetch+ingest core, extracted from the server's
// former fire-and-forget forgeIngest goroutine so the durable worker path and
// the in-process fallback run the exact same logic. On success the connector's
// last-sync time is stamped (clearing any recorded error) and
// EventPushCompleted goes out. It starts a convergence run under the project's
// on-push policy, and the reading of the changed files for names and terms
// (syncData). The event of a first import starts neither: its files wait for a
// person (HoldFirstImport). On failure the error is recorded on the connector
// row so the status path surfaces it, and returned for the caller's
// retry/failure bookkeeping. The files stored before the failure are announced
// too, because the next attempt finds them unchanged. The connector stays bound
// either way.
//
// The files left out of the reading (LeavesOut) are recorded before the outcome
// is, so a status that shows a completed sync shows them too.
//
// Idempotency: re-running the same ingest is naturally idempotent — the fetch
// re-reads the same source tree and StoreBlocks resolves each block to an
// existing row by the caller's id scoped to the item (source_id + item_name),
// so a duplicate delivery converges to the same stored state. Stored ids are
// minted by the store and are NOT content-derived: AD-036's content key is a
// separate concept, and reading this comment as "ids are the content hash"
// sent a debugging pass down the wrong path once (#1527). A duplicate
// EventPushCompleted at worst starts an extra
// convergence pass over already-converged state, the same outcome as a forge
// redelivering a webhook. This is what makes at-least-once delivery (broker
// redelivery, the stale-job sweeper) safe for ingest jobs.
func ForgeIngest(ctx context.Context, deps ForgeIngestDeps, p ForgeIngestParams) error {
	if deps.Fetcher == nil {
		return errors.New("forge ingest: no connector fetcher configured")
	}
	var (
		read    int
		changed []string
	)
	err := containWork(ctx, "forge-ingest", func(ctx context.Context) (err error) {
		read, changed, err = deps.Fetcher.Sync(ctx, p.WorkspaceID, p.ConnectorID, p.ProjectID)
		return err
	})
	if p.leavesOut(changed) {
		// A sync that was stopped has stored these files too.
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), leaveOutTimeout)
		_ = LeaveFilesOut(lctx, deps.ContentStore, deps.ExtractionJobStore, p.ProjectID, p.ConnectorID, changed) // logged
		cancel()
	}
	if err != nil {
		slog.WarnContext(ctx, "forge ingest: fetch failed",
			"source", p.Source, "connector", p.ConnectorID, "project", p.ProjectID, "error", err)
		if deps.Recorder != nil {
			if rerr := deps.Recorder.SetLastError(ctx, p.WorkspaceID, p.ConnectorID, SyncErrorText(err)); rerr != nil {
				slog.WarnContext(ctx, "forge ingest: record last-error failed", "connector", p.ConnectorID, "error", rerr)
			}
		}
		if len(changed) > 0 {
			publishSynced(deps.EventBus, p, changed)
		}
		return err
	}
	if deps.Recorder != nil {
		// A sync that finds no file imports nothing, so the next one is still
		// the first import.
		record := deps.Recorder.SetImported
		if read == 0 {
			record = deps.Recorder.TouchLastSync
		}
		if err := record(ctx, p.WorkspaceID, p.ConnectorID, time.Now().UTC()); err != nil {
			slog.WarnContext(ctx, "forge ingest: record last-sync failed", "connector", p.ConnectorID, "error", err)
		}
	}
	publishSynced(deps.EventBus, p, changed)
	return nil
}

// publishSynced announces that a sync stored content, as a push does.
func publishSynced(bus platev.EventBus, p ForgeIngestParams, changed []string) {
	if bus == nil {
		return
	}
	bus.Publish(platev.Event{
		ID:        id.New(),
		Type:      platev.EventPushCompleted,
		Source:    p.Source,
		ProjectID: p.ProjectID,
		Timestamp: time.Now().UTC(),
		Data:      syncData(p, changed),
	})
}

// syncData is the data of a sync's event. With an id and the files that
// changed, the reading for names and terms works on each of them, as after a
// push. An automation rule that drafts after a push does nothing for an event
// with a connector.
//
// Files the server must not start on by itself (LeavesOut) are listed under
// DataFilesLeftOut instead, with no id. So those consumers do nothing, and a
// person starts the reading of the files.
func syncData(p ForgeIngestParams, changed []string) map[string]string {
	data := map[string]string{
		"connector_id": p.ConnectorID,
		"repo":         p.Repo,
		"branch":       p.Branch,
	}
	if len(changed) == 0 {
		return data
	}
	data["files_count"] = strconv.Itoa(len(changed))
	data["items_sample"] = strings.Join(sampleItemNames(changed, 3), ",")
	if p.FirstImport {
		data[DataFirstImport] = "true"
	}
	if p.leavesOut(changed) {
		names, _ := json.Marshal(changed) // a list of strings always encodes
		data[DataFilesLeftOut] = string(names)
		return data
	}
	data["push_id"] = p.SyncID
	data["items"] = strings.Join(changed, ",")
	return data
}

// LeavesOut reports whether a sync that changed so many files leaves them out
// of the reading for names and terms until a person starts it.
func LeavesOut(firstImport bool, files int) bool {
	return firstImport || files > SyncReadLimit
}

// leavesOut is LeavesOut for the files the sync changed. The items of an event
// are a list with commas, so a file with a comma in its name has no place in it
// and leaves out the sync's files too.
func (p ForgeIngestParams) leavesOut(changed []string) bool {
	if len(changed) == 0 {
		return false
	}
	return LeavesOut(p.FirstImport, len(changed)) ||
		slices.ContainsFunc(changed, func(name string) bool { return strings.Contains(name, ",") })
}

// ReadsNewContent reports whether the project has its new content read for
// names and terms.
func ReadsNewContent(proj *store.Project) bool {
	return proj.Properties["auto_extract"] != "false"
}

// LeaveFilesOut records files a sync of the connector stored as left out of the
// reading for names and terms. Whoever starts the reading sets the model and
// the push id (LeftOutExtractionStore.QueueLeftOut). A project that does not
// read new content records none, and neither does a process without the stores.
func LeaveFilesOut(ctx context.Context, content store.ContentStore, js ExtractionJobStore, projectID, connectorID string, files []string) error {
	left, ok := js.(LeftOutExtractionStore)
	if !ok || content == nil {
		return nil
	}
	proj, err := content.GetProject(ctx, projectID)
	if err == nil && !ReadsNewContent(proj) {
		return nil
	}
	n := 0
	if err == nil {
		n, err = left.LeaveOut(ctx, &ExtractionJob{
			WorkspaceID: proj.WorkspaceID,
			ProjectID:   proj.ID,
			Locale:      string(proj.DefaultSourceLanguage),
			ConnectorID: connectorID,
		}, files)
	}
	if err != nil {
		slog.ErrorContext(ctx, "extraction jobs: files a sync left out cannot be recorded",
			"project", projectID, "connector", connectorID, "files", len(files), "error", err)
		return err
	}
	slog.InfoContext(ctx, "extraction jobs: a sync left its files out until a person starts them",
		"project", projectID, "connector", connectorID, "files", n)
	return nil
}

// SyncErrorText is what a connector's status shows for a sync that failed: the
// text of a refusal alone (refusal.Error), and otherwise the whole error.
func SyncErrorText(err error) string {
	if why, ok := refusal.Of(err); ok {
		return why.Error()
	}
	return err.Error()
}
