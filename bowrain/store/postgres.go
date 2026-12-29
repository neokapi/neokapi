package store

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/bowrain/auditoutbox"
	"github.com/neokapi/neokapi/bowrain/core/refusal"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/crypto"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/editor"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

// PostgresStore implements ContentStore using PostgreSQL.
type PostgresStore struct {
	db     *storage.PgDB
	cipher *crypto.Cipher // seals connector_config at rest; nil = plaintext
	// onLapsed hears the proposed source approvals a committed block write
	// lapsed, when the caller collected none itself (OnSourceApprovalsLapsed).
	onLapsed func(ctx context.Context, actor string, lapsed []platstore.LapsedSourceApproval)
	// decisionsComponents keeps each stream's decisions component between
	// reads (DecisionsComponent).
	decisionsComponents decisionsComponents
	// settledDecks remembers the review decks with nothing to classify
	// (UnclassifiedReview).
	settledDecks settledDecks
}

// SetSecretsCipher enables encryption-at-rest for secret columns (connector
// credentials). A nil cipher (no key configured) leaves values as plaintext;
// existing plaintext rows are read transparently and re-sealed on next write.
func (s *PostgresStore) SetSecretsCipher(c *crypto.Cipher) { s.cipher = c }

// DB is the database this store was built on. Two stores built on one
// database can be bound into one of its transitions.
func (s *PostgresStore) DB() *storage.PgDB { return s.db }

// NewPostgresStore opens a PostgreSQL-backed ContentStore.
func NewPostgresStore(connStr string) (*PostgresStore, error) {
	db, err := storage.OpenPostgres(connStr)
	if err != nil {
		return nil, fmt.Errorf("open store database: %w", err)
	}
	if err := storage.MigratePostgresNS(db, "store_schema_migrations", Migrations); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate store schema: %w", err)
	}
	return &PostgresStore{db: db}, nil
}

// NewPostgresStoreFromDB wraps an existing PgDB for content store use.
func NewPostgresStoreFromDB(db *storage.PgDB) (*PostgresStore, error) {
	if err := storage.MigratePostgresNS(db, "store_schema_migrations", Migrations); err != nil {
		return nil, fmt.Errorf("migrate store schema: %w", err)
	}
	return &PostgresStore{db: db}, nil
}

// SQLDB returns the underlying *sql.DB for sharing with subsystem stores.
func (s *PostgresStore) SQLDB() *sql.DB {
	return s.db.DB
}

// Close closes the underlying database.
func (s *PostgresStore) Close() error {
	return s.db.Close()
}

// ---------------------------------------------------------------------------
// Project CRUD
// ---------------------------------------------------------------------------

func (s *PostgresStore) CreateProject(ctx context.Context, p *platstore.Project) error {
	if p.ID == "" {
		p.ID = id.New()
	}
	now := time.Now().UTC()
	p.CreatedAt = now
	p.UpdatedAt = now

	locales := storeutil.JoinLocales(p.TargetLanguages)
	propsJSON, err := json.Marshal(p.Properties)
	if err != nil {
		return fmt.Errorf("marshal properties: %w", err)
	}

	if p.TargetLanguageMode == "" {
		p.TargetLanguageMode = "defined"
	}
	if p.DashboardVisibility == "" {
		p.DashboardVisibility = "private"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("insert project: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx,
		`INSERT INTO projects (id, name, default_source_language, target_languages, target_language_mode, default_stream, dashboard_visibility, properties, workspace_id, converge_policy, context_key, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		p.ID, p.Name, string(p.DefaultSourceLanguage), locales, p.TargetLanguageMode, p.DefaultStream, p.DashboardVisibility, string(propsJSON),
		p.WorkspaceID, platstore.NormalizeConvergePolicy(p.ConvergePolicy), p.ContextKey, now, now)
	if err != nil {
		return fmt.Errorf("insert project: %w", err)
	}
	if err := ensureMainStream(ctx, tx, p.ID, now); err != nil {
		return err
	}
	if err := openProjectLogTx(ctx, tx, p.ID, p.ContextKey, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("insert project: %w", err)
	}
	return nil
}

func (s *PostgresStore) GetProject(ctx context.Context, id string) (*platstore.Project, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+storeutil.ProjectColumns+`
		 FROM projects WHERE id = $1`, id)
	return scanProject(row)
}

func (s *PostgresStore) ListProjects(ctx context.Context) ([]*platstore.Project, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+storeutil.ProjectColumns+`
		 FROM projects WHERE archived=FALSE ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	defer rows.Close()

	result := make([]*platstore.Project, 0)
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

func (s *PostgresStore) UpdateProject(ctx context.Context, p *platstore.Project) error {
	return updateProject(ctx, s.db, p)
}

func updateProject(ctx context.Context, db storage.Runner, p *platstore.Project) error {
	p.UpdatedAt = time.Now().UTC()
	locales := storeutil.JoinLocales(p.TargetLanguages)
	propsJSON, err := json.Marshal(p.Properties)
	if err != nil {
		return fmt.Errorf("marshal properties: %w", err)
	}

	if p.TargetLanguageMode == "" {
		p.TargetLanguageMode = "defined"
	}
	if p.DashboardVisibility == "" {
		p.DashboardVisibility = "private"
	}
	// The source language stays while the project holds content: every
	// source revision stamped on its blocks is taken under it
	// (platstore.ErrSourceLanguageFixed).
	res, err := db.ExecContext(ctx,
		`UPDATE projects SET name=$1, default_source_language=$2, target_languages=$3, target_language_mode=$4, default_stream=$5, dashboard_visibility=$6, properties=$7, workspace_id=$8, converge_policy=$9, updated_at=$10
		 WHERE id=$11 AND (default_source_language=$2 OR NOT EXISTS (SELECT 1 FROM blocks WHERE project_id=$11))`,
		p.Name, string(p.DefaultSourceLanguage), locales, p.TargetLanguageMode, p.DefaultStream, p.DashboardVisibility, string(propsJSON),
		p.WorkspaceID, platstore.NormalizeConvergePolicy(p.ConvergePolicy), p.UpdatedAt, p.ID)
	if err != nil {
		return fmt.Errorf("update project: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		var exists bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM projects WHERE id=$1)`, p.ID).Scan(&exists); err != nil {
			return fmt.Errorf("update project: %w", err)
		}
		if exists {
			return fmt.Errorf("update project %s: %w", p.ID, platstore.ErrSourceLanguageFixed)
		}
		return fmt.Errorf("project %s not found", p.ID)
	}
	return nil
}

func (s *PostgresStore) EditProject(ctx context.Context, id string, edit platstore.ProjectEdit) (*platstore.Project, bool, error) {
	const lockQuery = "SELECT " + storeutil.ProjectColumns + " FROM projects WHERE id = $1 FOR UPDATE"
	return storeutil.EditProject(ctx, s.db.DB, id, lockQuery, scanProject, updateProject, edit)
}

func (s *PostgresStore) DeleteProject(ctx context.Context, id string) error {
	deleted, err := s.deleteProject(ctx, id, `DELETE FROM projects WHERE id=$1`)
	if err == nil && !deleted {
		return fmt.Errorf("project %s not found: %w", id, sql.ErrNoRows)
	}
	return err
}

// DeleteUnclaimedProject implements store.ProjectStore.
func (s *PostgresStore) DeleteUnclaimedProject(ctx context.Context, id string) (bool, error) {
	return s.deleteProject(ctx, id, `DELETE FROM projects WHERE id=$1 AND workspace_id=''`)
}

// deleteProject deletes project id with the statement del, and with it what the
// project's foreign key does not reach. It reports false when del deletes
// nothing.
func (s *PostgresStore) deleteProject(ctx context.Context, id, del string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx, del, id)
	if err != nil {
		return false, fmt.Errorf("delete project: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}

	// Most of the project's content goes with it on the projects foreign key.
	// These tables carry a bare project_id, so no cascade reaches them and the
	// verb clears them itself. Otherwise a deleted project's history, notes,
	// decisions and proposals would outlive every block they describe.
	tables := append(storeutil.ProjectScopedTablesWithoutCascade(), "change_log_archive")
	for _, table := range tables {
		//nolint:gosec // table is a fixed literal from storeutil, never user input
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE project_id=$1`, id); err != nil {
			return false, fmt.Errorf("delete %s for project %s: %w", table, id, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("delete project: %w", err)
	}
	return true, nil
}

func (s *PostgresStore) ArchiveProject(ctx context.Context, id string) error {
	now := time.Now().UTC()
	res, err := s.db.ExecContext(ctx,
		`UPDATE projects SET archived=TRUE, archived_at=$1, updated_at=$1 WHERE id=$2`, now, id)
	if err != nil {
		return fmt.Errorf("archive project: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("project %s not found: %w", id, sql.ErrNoRows)
	}
	return nil
}

func (s *PostgresStore) RestoreProject(ctx context.Context, id string) error {
	now := time.Now().UTC()
	res, err := s.db.ExecContext(ctx,
		`UPDATE projects SET archived=FALSE, archived_at=NULL, updated_at=$1 WHERE id=$2`, now, id)
	if err != nil {
		return fmt.Errorf("restore project: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("project %s not found: %w", id, sql.ErrNoRows)
	}
	return nil
}

// ListWorkspaceProjects lists the active projects of one workspace, by name.
func (s *PostgresStore) ListWorkspaceProjects(ctx context.Context, workspaceID string) ([]*platstore.Project, error) {
	return listWorkspaceProjects(ctx, s.db, workspaceID)
}

func listWorkspaceProjects(ctx context.Context, q Runner, workspaceID string) ([]*platstore.Project, error) {
	rows, err := q.QueryContext(ctx,
		`SELECT `+storeutil.ProjectColumns+`
		 FROM projects WHERE workspace_id=$1 AND archived=FALSE ORDER BY name`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list workspace projects: %w", err)
	}
	defer rows.Close()
	result := make([]*platstore.Project, 0)
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

func (s *PostgresStore) ListArchivedProjects(ctx context.Context, workspaceID string) ([]*platstore.Project, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+storeutil.ProjectColumns+`
		 FROM projects WHERE workspace_id=$1 AND archived=TRUE ORDER BY archived_at DESC`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list archived projects: %w", err)
	}
	defer rows.Close()
	result := make([]*platstore.Project, 0)
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	return result, rows.Err()
}

// ---------------------------------------------------------------------------
// Collection management
// ---------------------------------------------------------------------------

func (s *PostgresStore) CreateCollection(ctx context.Context, c *platstore.Collection) error {
	return s.createCollectionTx(ctx, s.db, c)
}

// createCollectionTx is CreateCollection against an arbitrary runner, so the
// same body serves the standalone call and the push transition.
func (s *PostgresStore) createCollectionTx(ctx context.Context, r storage.Runner, c *platstore.Collection) error {
	now := time.Now().UTC()
	c.CreatedAt = now
	c.UpdatedAt = now
	if c.ID == "" {
		c.ID = id.New()
	}
	if c.Kind == "" {
		c.Kind = platstore.CollectionUploaded
	}
	if c.ItemLabel == "" {
		c.ItemLabel = "item"
	}

	configJSON, err := json.Marshal(c.ConnectorConfig)
	if err != nil {
		return fmt.Errorf("marshal connector config: %w", err)
	}
	sealedConfig, err := s.cipher.Seal(string(configJSON))
	if err != nil {
		return fmt.Errorf("seal connector config: %w", err)
	}
	// The coordinates are slugs a recipe declares in plain sight, so they are
	// stored unsealed, unlike the connector config, which carries credentials.
	contextJSON, err := json.Marshal(c.Context)
	if err != nil {
		return fmt.Errorf("marshal collection context: %w", err)
	}
	c.Owner = venue.NormalizeContextOwner(c.Owner)

	_, err = r.ExecContext(ctx,
		`INSERT INTO collections (id, project_id, name, kind, item_label, is_default, stream, connector_config, context, owner, context_hash, preview_kind, preview_url, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		c.ID, c.ProjectID, c.Name, string(c.Kind), c.ItemLabel, c.IsDefault, c.Stream,
		sealedConfig, string(contextJSON), c.Owner, c.ContextHash, c.PreviewKind, c.PreviewURL, now, now)
	if err != nil {
		return fmt.Errorf("create collection: %w", err)
	}
	if c.Stream == "" || c.Stream == mainStream {
		return nil // it hides none
	}
	streams, err := madeFrom(ctx, r, c.ProjectID, c.Stream)
	if err != nil {
		return err
	}
	return fileUnderSeen(ctx, r, c.ProjectID, streams...)
}

func (s *PostgresStore) GetCollection(ctx context.Context, projectID, collectionID string) (*platstore.Collection, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, project_id, name, kind, item_label, is_default, stream, connector_config, context, owner, context_hash, preview_kind, preview_url, created_at, updated_at
		 FROM collections WHERE project_id=$1 AND id=$2`, projectID, collectionID)
	return s.scanCollectionPg(row)
}

func (s *PostgresStore) GetCollectionByName(ctx context.Context, projectID, name, stream string) (*platstore.Collection, error) {
	return s.collectionByNameTx(ctx, s.db, projectID, name, stream)
}

func (s *PostgresStore) GetDefaultCollection(ctx context.Context, projectID string) (*platstore.Collection, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, project_id, name, kind, item_label, is_default, stream, connector_config, context, owner, context_hash, preview_kind, preview_url, created_at, updated_at
		 FROM collections WHERE project_id=$1 AND is_default=TRUE`, projectID)
	return s.scanCollectionPg(row)
}

func (s *PostgresStore) ListCollections(ctx context.Context, projectID, stream string) ([]*platstore.Collection, error) {
	return s.listCollectionsTx(ctx, s.db, projectID, stream)
}

// listCollectionsTx is ListCollections against an arbitrary runner. A push
// reconciles against the collections its own transition may have just created,
// so this read has to see them.
func (s *PostgresStore) listCollectionsTx(ctx context.Context, r storage.Runner, projectID, stream string) ([]*platstore.Collection, error) {
	streams, err := collectionStreams(ctx, r, projectID, stream)
	if err != nil {
		return nil, err
	}
	rows, err := r.QueryContext(ctx,
		`SELECT id, project_id, name, kind, item_label, is_default, stream, connector_config, context, owner, context_hash, preview_kind, preview_url, created_at, updated_at
		 FROM collections c WHERE `+onStreams("c")+`
		 ORDER BY is_default DESC, name`, projectID, streams)
	if err != nil {
		return nil, fmt.Errorf("list collections: %w", err)
	}
	defer rows.Close()

	var result []*platstore.Collection
	for rows.Next() {
		c, err := s.scanCollectionPg(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, c)
	}
	return result, rows.Err()
}

func (s *PostgresStore) UpdateCollection(ctx context.Context, c *platstore.Collection) error {
	return s.updateCollectionTx(ctx, s.db, c)
}

// updateCollectionTx is UpdateCollection against an arbitrary runner.
func (s *PostgresStore) updateCollectionTx(ctx context.Context, r storage.Runner, c *platstore.Collection) error {
	c.UpdatedAt = time.Now().UTC()

	configJSON, err := json.Marshal(c.ConnectorConfig)
	if err != nil {
		return fmt.Errorf("marshal connector config: %w", err)
	}
	sealedConfig, err := s.cipher.Seal(string(configJSON))
	if err != nil {
		return fmt.Errorf("seal connector config: %w", err)
	}
	contextJSON, err := json.Marshal(c.Context)
	if err != nil {
		return fmt.Errorf("marshal collection context: %w", err)
	}
	c.Owner = venue.NormalizeContextOwner(c.Owner)

	_, err = r.ExecContext(ctx,
		`UPDATE collections SET name=$1, kind=$2, item_label=$3, stream=$4, connector_config=$5, context=$6, owner=$7, context_hash=$8, preview_kind=$9, preview_url=$10, updated_at=$11
		 WHERE project_id=$12 AND id=$13`,
		c.Name, string(c.Kind), c.ItemLabel, c.Stream, sealedConfig,
		string(contextJSON), c.Owner, c.ContextHash, c.PreviewKind, c.PreviewURL, c.UpdatedAt, c.ProjectID, c.ID)
	if err != nil {
		return fmt.Errorf("update collection: %w", err)
	}
	return nil
}

func (s *PostgresStore) DeleteCollection(ctx context.Context, projectID, collectionID string) error {
	var isDefault bool
	err := s.db.QueryRowContext(ctx,
		`SELECT is_default FROM collections WHERE project_id=$1 AND id=$2`,
		projectID, collectionID).Scan(&isDefault)
	if err != nil {
		return fmt.Errorf("get collection: %w", err)
	}
	if isDefault {
		return refusal.New("cannot delete the default collection")
	}

	var defaultID string
	err = s.db.QueryRowContext(ctx,
		`SELECT id FROM collections WHERE project_id=$1 AND is_default=TRUE`, projectID).Scan(&defaultID)
	if err != nil {
		return fmt.Errorf("get default collection: %w", err)
	}

	_, err = s.db.ExecContext(ctx,
		`UPDATE items SET collection_id=$1 WHERE project_id=$2 AND collection_id=$3`,
		defaultID, projectID, collectionID)
	if err != nil {
		return fmt.Errorf("reassign items: %w", err)
	}

	_, err = s.db.ExecContext(ctx,
		`DELETE FROM collections WHERE project_id=$1 AND id=$2`, projectID, collectionID)
	if err != nil {
		return fmt.Errorf("delete collection: %w", err)
	}
	return nil
}

func (s *PostgresStore) scanCollectionPg(row scanner) (*platstore.Collection, error) {
	var c platstore.Collection
	var kindStr, configJSON, contextJSON string
	err := row.Scan(&c.ID, &c.ProjectID, &c.Name, &kindStr, &c.ItemLabel,
		&c.IsDefault, &c.Stream, &configJSON, &contextJSON, &c.Owner, &c.ContextHash,
		&c.PreviewKind, &c.PreviewURL, &c.CreatedAt, &c.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("scan collection: %w", err)
	}
	c.Kind = platstore.CollectionKind(kindStr)
	plainConfig, err := s.cipher.Open(configJSON)
	if err != nil {
		return nil, fmt.Errorf("open connector config: %w", err)
	}
	if err := json.Unmarshal([]byte(plainConfig), &c.ConnectorConfig); err != nil {
		c.ConnectorConfig = map[string]string{}
	}
	if err := json.Unmarshal([]byte(contextJSON), &c.Context); err != nil {
		c.Context = map[string]string{}
	}
	c.Owner = venue.NormalizeContextOwner(c.Owner)
	return &c, nil
}

// ---------------------------------------------------------------------------
// Item management
// ---------------------------------------------------------------------------

func (s *PostgresStore) StoreItem(ctx context.Context, projectID, stream string, item *platstore.Item) error {
	return storeItemTx(ctx, s.db, projectID, stream, item)
}

// storeItemTx is the work, on whatever executor the caller brings.
func storeItemTx(ctx context.Context, tx Runner, projectID, stream string, item *platstore.Item) error {
	stream = storeutil.DefaultStream(stream)
	now := time.Now().UTC()
	item.CreatedAt = now
	item.UpdatedAt = now

	propsJSON, err := json.Marshal(item.Properties)
	if err != nil {
		return fmt.Errorf("marshal properties: %w", err)
	}
	if item.BlockIndex == "" {
		item.BlockIndex = "{}"
	}
	if item.ItemType == "" {
		item.ItemType = "file"
	}
	if item.ID == "" {
		item.ID = id.New()
	}

	// An empty incoming collection id means "unspecified", not "no collection".
	// An item with no binding yet falls to the project's default collection; an
	// item already filed under one keeps that binding, so a transient lookup
	// failure on a re-push cannot move its content. Both cases are decided in
	// the statement below, on the raw incoming id ($10). Resolving the default
	// here would hand the upsert a non-empty id and overwrite the binding
	// (#1840).
	fallbackCollectionID := ""
	if item.CollectionID == "" {
		// On the caller's executor, not the pool: a push that reconciled its
		// collections in the same transaction must see them here, and a read
		// outside it would not.
		_ = tx.QueryRowContext(ctx,
			`SELECT id FROM collections WHERE project_id=$1 AND is_default=TRUE`,
			projectID).Scan(&fallbackCollectionID)
	}

	_, err = tx.ExecContext(ctx,
		`INSERT INTO items (id, project_id, stream, name, format, item_type, block_index, preview_html, properties, collection_id, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, COALESCE(NULLIF($10::text, ''), $13::text), $11, $12)
		 ON CONFLICT(project_id, stream, name) DO UPDATE SET
			format=EXCLUDED.format, item_type=EXCLUDED.item_type,
			block_index=EXCLUDED.block_index, preview_html=EXCLUDED.preview_html,
			properties=EXCLUDED.properties,
			collection_id=COALESCE(NULLIF($10::text, ''), NULLIF(items.collection_id, ''), EXCLUDED.collection_id),
			retired_at=NULL,
			updated_at=EXCLUDED.updated_at`,
		item.ID, projectID, stream, item.Name, item.Format, item.ItemType,
		item.BlockIndex, item.PreviewHTML, string(propsJSON), item.CollectionID, now, now,
		fallbackCollectionID)
	if err != nil {
		return fmt.Errorf("store item %q: %w", item.Name, err)
	}
	return nil
}

func (s *PostgresStore) GetItem(ctx context.Context, projectID, stream, itemName string) (*platstore.Item, error) {
	stream = storeutil.DefaultStream(stream)
	row := s.db.QueryRowContext(ctx,
		`SELECT id, project_id, name, format, item_type, properties, collection_id, created_at, updated_at
		 FROM items WHERE project_id=$1 AND stream=$2 AND name=$3 AND `+itemIsLive, projectID, stream, itemName)
	return scanItemPg(row)
}

// ItemPreview implements platstore.ItemStore.
func (s *PostgresStore) ItemPreview(ctx context.Context, projectID, stream, itemName string) (platstore.ItemPreview, error) {
	var p platstore.ItemPreview
	err := s.db.QueryRowContext(ctx, `SELECT preview_html, block_index FROM items
		 WHERE project_id=$1 AND stream=$2 AND name=$3 AND `+itemIsLive,
		projectID, storeutil.DefaultStream(stream), itemName).Scan(&p.HTML, &p.BlockIndex)
	if err != nil {
		return p, fmt.Errorf("read the preview of item %q: %w", itemName, err)
	}
	return p, nil
}

// FormatPreview implements platstore.ItemStore. A listing says so in its first
// few thousand characters, so most of the preview of a large one is not read.
func (s *PostgresStore) FormatPreview(ctx context.Context, projectID, stream, itemName string) (string, error) {
	var html string
	err := s.db.QueryRowContext(ctx, `SELECT CASE
			WHEN strpos(left(preview_html, 16384), $4) > 0 THEN ''
			WHEN strpos(preview_html, $4) > 0 THEN ''
			ELSE preview_html END
		 FROM items WHERE project_id=$1 AND stream=$2 AND name=$3 AND `+itemIsLive,
		projectID, storeutil.DefaultStream(stream), itemName, editor.GenericPreviewMark).Scan(&html)
	if err != nil {
		return "", fmt.Errorf("read the preview of item %q: %w", itemName, err)
	}
	return html, nil
}

func (s *PostgresStore) ListItems(ctx context.Context, projectID, stream string) ([]*platstore.Item, error) {
	return listItems(ctx, s.db, projectID, storeutil.DefaultStream(stream))
}

func listItems(ctx context.Context, q Runner, projectID, stream string) ([]*platstore.Item, error) {
	defer observe.StartSpan(ctx, "db.query", "store.ListItems")()
	rows, err := q.QueryContext(ctx,
		`SELECT id, project_id, name, format, item_type, properties, collection_id, created_at, updated_at
		 FROM items WHERE project_id=$1 AND stream=$2 AND `+itemIsLive+` ORDER BY name`, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("list items: %w", err)
	}
	defer rows.Close()

	var result []*platstore.Item
	for rows.Next() {
		item, err := scanItemPg(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func (s *PostgresStore) DeleteItem(ctx context.Context, projectID, stream, itemName string) error {
	// Held exclusively, as a push holds it, so block writes on the stream
	// finish before the removal or wait for it (see lockStream).
	tx, err := beginStreamWrite(ctx, s.db, projectID, stream, true)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := deleteItemTx(ctx, tx, projectID, stream, itemName); err != nil {
		return err
	}
	return tx.Commit()
}

// deleteItemTx is the work, on whatever executor the caller brings: its own
// transaction, or the one a whole push is landing in.
//
// The content goes and the ledger stays. A decision is the producer's committed
// record speaking, and a file leaving a checkout says nothing about that record:
// the file is gone from the tree, the approval is still in the record, and a
// producer sends the record again only when its fold moves. Deleting the rows
// here would lose them, because the push that removes the file is the one push
// carrying them.
//
// So an item holding decisions keeps its row as the anchor those rows are keyed
// on, and content arriving at that path again finds them. An item holding none
// is removed outright.
func deleteItemTx(ctx context.Context, tx Runner, projectID, stream, itemName string) error {
	stream = storeutil.DefaultStream(stream)

	// The id first, because the rows describing an item are keyed on what it IS
	// and the name is only how this call addressed it. Its absence is the
	// not-found signal, and the row is held so it cannot move while this decides
	// whether to remove it.
	var itemID string
	err := tx.QueryRowContext(ctx,
		`SELECT id FROM items WHERE project_id=$1 AND stream=$2 AND name=$3 FOR UPDATE`,
		projectID, stream, itemName).Scan(&itemID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("item %q not found in project %s: %w", itemName, projectID, err)
	}
	if err != nil {
		return fmt.Errorf("look up item %q: %w", itemName, err)
	}

	// Everything describing this item's blocks on this stream goes with them.
	// Each table is stream-scoped, and so now is blocks, so a sibling branch
	// holding the same item at the same ids is untouched by any of it.
	for _, table := range storeutil.BlockScopedTables() {
		q := `DELETE FROM ` + table + ` WHERE project_id=$1 AND stream=$2
			 AND block_id IN (SELECT id FROM blocks WHERE project_id=$1 AND stream=$2 AND item_name=$3)`
		if _, err := tx.ExecContext(ctx, q, projectID, stream, itemName); err != nil {
			return fmt.Errorf("delete %s for item %q: %w", table, itemName, err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM blocks WHERE project_id=$1 AND stream=$2 AND item_name=$3`,
		projectID, stream, itemName); err != nil {
		return fmt.Errorf("delete item blocks: %w", err)
	}
	// An item deleted on purpose leaves nothing behind that was retired with
	// it.
	if stream == mainStream {
		retired, err := stringColumn(ctx, tx,
			`SELECT id FROM blocks WHERE project_id=$1 AND stream=$2 AND item_name=$3`,
			projectID, platstore.StreamRetired, itemName)
		if err != nil {
			return fmt.Errorf("read the retired blocks of %q: %w", itemName, err)
		}
		if err := deleteBlocksTx(ctx, tx, projectID, platstore.StreamRetired, retired); err != nil {
			return err
		}
	}

	var holdsDecisions bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM unit_decisions WHERE project_id=$1 AND stream=$2 AND item_id=$3)`,
		projectID, stream, itemID).Scan(&holdsDecisions); err != nil {
		return fmt.Errorf("read the decisions item %q holds: %w", itemName, err)
	}
	if holdsDecisions {
		// Ledger-only from here: no content, and the decisions it anchors. The
		// content tree leaves such an item out (bowrain/sync.LoadTree), so no
		// producer is told about a file it does not have.
		return nil
	}

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM items WHERE project_id=$1 AND stream=$2 AND id=$3`,
		projectID, stream, itemID); err != nil {
		return fmt.Errorf("delete item: %w", err)
	}
	return nil
}

// renameItemTx moves an item to a new path, keeping its identity.
//
// The rows describing an item hang off its id, so the rename is one UPDATE
// there. Blocks are the exception: they carry item_name as their address, so
// they move with it. Nothing about a block's identity changes. A rename that
// minted new blocks, by deleting the old and creating the new, would orphan
// every approval on the file.
func renameItemTx(ctx context.Context, tx Runner, projectID, stream, itemID, newName string) error {
	stream = storeutil.DefaultStream(stream)

	var oldName string
	err := tx.QueryRowContext(ctx,
		`SELECT name FROM items WHERE project_id=$1 AND stream=$2 AND id=$3`,
		projectID, stream, itemID).Scan(&oldName)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("rename item %s: not found in project %s", itemID, projectID)
	}
	if err != nil {
		return fmt.Errorf("read item %s for rename: %w", itemID, err)
	}
	if oldName == newName {
		return nil
	}
	if err := foldEmptyOccupantTx(ctx, tx, projectID, stream, itemID, newName); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE items SET name=$4, updated_at=NOW() WHERE project_id=$1 AND stream=$2 AND id=$3`,
		projectID, stream, itemID, newName); err != nil {
		return fmt.Errorf("rename item %s to %q: %w", itemID, newName, err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE blocks SET item_name=$4 WHERE project_id=$1 AND stream=$2 AND item_name=$3`,
		projectID, stream, oldName, newName); err != nil {
		return fmt.Errorf("move blocks of %q to %q: %w", oldName, newName, err)
	}
	// The decision ledger keys on the item id and carries the name only as a
	// label; a label left behind would report approvals against a path that no
	// longer exists.
	if _, err := tx.ExecContext(ctx,
		`UPDATE unit_decisions SET item_name=$4 WHERE project_id=$1 AND stream=$2 AND item_id=$3`,
		projectID, stream, itemID, newName); err != nil {
		return fmt.Errorf("relabel decisions of %q: %w", newName, err)
	}
	// A proposed source approval is addressed by the item's path, as the
	// checkout that pushed it names the unit.
	if _, err := tx.ExecContext(ctx,
		`UPDATE proposed_source_changes SET item_name=$5
		 WHERE project_id=$1 AND stream=$2 AND (item_id=$3 OR (item_id='' AND item_name=$4))`,
		projectID, stream, itemID, oldName, newName); err != nil {
		return fmt.Errorf("relabel the source proposals of %q: %w", newName, err)
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE assets SET item_name=$4 WHERE project_id=$1 AND stream=$2 AND item_name=$3`,
		projectID, stream, oldName, newName); err != nil {
		return fmt.Errorf("move the assets of %q to %q: %w", oldName, newName, err)
	}
	return moveRecordsByPathTx(ctx, tx, projectID, stream, oldName, newName)
}

// moveRecordsByPathTx moves the records that name an item by its path alone:
// who wrote each translation by hand, the decisions waiting for main to hold
// their content, and which blocks an extraction has read. Where the new path
// has a record of the same thing, the moving file's stands, except that of two
// waiting decisions the later one does (movePendingCarriesTx).
//
// The last two name a path on main and have no stream, so they move when main
// does. A job keeps the path it was queued for, and a tag the paths it was
// taken at.
func moveRecordsByPathTx(ctx context.Context, tx Runner, projectID, stream, oldName, newName string) error {
	const onStream = ` AND r.stream=$4`
	records := []struct{ what, table, scope, same string }{
		{"writers", "edition_writers", onStream, "m.stream=r.stream AND m.unit=r.unit AND m.variant=r.variant"},
		{"scanned blocks", "extraction_scanned_blocks", "", "m.settings=r.settings AND m.block_key=r.block_key"},
	}
	for _, rec := range records {
		args := []any{projectID, oldName, newName}
		if rec.scope == onStream {
			args = append(args, stream)
		} else if stream != storeutil.DefaultStream("") {
			continue
		}
		drop := `DELETE FROM ` + rec.table + ` r USING ` + rec.table + ` m
			 WHERE r.project_id=$1 AND r.item_name=$3` + rec.scope + `
			   AND m.project_id=r.project_id AND m.item_name=$2 AND ` + rec.same
		if _, err := tx.ExecContext(ctx, drop, args...); err != nil {
			return fmt.Errorf("clear the %s at %q: %w", rec.what, newName, err)
		}
		move := `UPDATE ` + rec.table + ` r SET item_name=$3
			 WHERE r.project_id=$1 AND r.item_name=$2` + rec.scope
		if _, err := tx.ExecContext(ctx, move, args...); err != nil {
			return fmt.Errorf("move the %s of %q to %q: %w", rec.what, oldName, newName, err)
		}
	}
	if stream == storeutil.DefaultStream("") {
		return movePendingCarriesTx(ctx, tx, projectID, oldName, newName)
	}
	return nil
}

// movePendingCarriesTx moves the decisions waiting on a file of main to its new
// path. Each is a reviewer's verdict with the time they gave it, so where both
// paths have one on the same translation the later one stands, and of two
// given at the same time the one that does not approve. The other is logged
// and goes. A moved record is a new row, stamped with the time it moved and
// unclaimed, as one held again is: records held together have one held_at, and
// a pass that claimed the record dropped here must not take this one for it
// (StandingPendingCarries, SettlePendingCarries).
func movePendingCarriesTx(ctx context.Context, tx Runner, projectID, oldName, newName string) error {
	const rank = `(%[1]s.reviewed_at, (%[1]s.review_state <> '` + venue.ReviewStateApproved + `')::int, (%[1]s.item_name = $2)::int)`
	rows, err := tx.QueryContext(ctx,
		`DELETE FROM overlay_pending_carries d USING overlay_pending_carries k
		 WHERE d.project_id=$1 AND k.project_id=$1 AND k.unit=d.unit AND k.variant=d.variant
		   AND ((d.item_name=$2 AND k.item_name=$3) OR (d.item_name=$3 AND k.item_name=$2))
		   AND `+fmt.Sprintf(rank, "k")+` > `+fmt.Sprintf(rank, "d")+`
		 RETURNING `+qualified("d", pendingCarryColumns),
		projectID, oldName, newName)
	if err != nil {
		return fmt.Errorf("settle the pending decisions at %q: %w", newName, err)
	}
	dropped, err := scanPendingCarries(rows)
	if err != nil {
		return fmt.Errorf("settle the pending decisions at %q: %w", newName, err)
	}
	for _, c := range dropped {
		slog.InfoContext(ctx, "overlay: a decision was not carried onto main",
			"project", projectID, "stream", c.Overlay, "item", c.ItemName, "unit", c.Unit, "variant", c.Variant,
			"reason", "the file moved to "+newName+", where a later decision on the same translation stands")
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE overlay_pending_carries SET item_name=$3, held_at=now(), claimed_until=NULL WHERE project_id=$1 AND item_name=$2`,
		projectID, oldName, newName); err != nil {
		return fmt.Errorf("move the pending decisions of %q to %q: %w", oldName, newName, err)
	}
	return nil
}

// foldEmptyOccupantTx clears the way for a rename onto a path another item
// still holds. That is legitimate only when the occupant holds no blocks: a
// file removed from the source leaves its item row standing to anchor the
// decisions recorded on it, and a later move can bring a file back to that
// path. The moving item keeps its identity, because it holds the current
// content and approvals. The occupant's decisions move onto it for every unit
// the mover has none for; where both hold one, the mover's stands, unless the
// occupant's is a later verdict on the same wording (keepLaterVerdictsTx). The
// occupant's source proposals and assets move with them, its check tallies are
// dropped (they are recomputed), and the occupant's row goes.
//
// An occupant that still holds blocks is a live document, and renaming onto
// it would merge two files' content, so that is refused.
func foldEmptyOccupantTx(ctx context.Context, tx Runner, projectID, stream, itemID, newName string) error {
	var occupant string
	err := tx.QueryRowContext(ctx,
		`SELECT id FROM items WHERE project_id=$1 AND stream=$2 AND name=$3 AND id<>$4`,
		projectID, stream, newName, itemID).Scan(&occupant)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the item at %q: %w", newName, err)
	}
	var live bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM blocks WHERE project_id=$1 AND stream=$2 AND (item_id=$3 OR item_name=$4))`,
		projectID, stream, occupant, newName).Scan(&live); err != nil {
		return fmt.Errorf("read the blocks at %q: %w", newName, err)
	}
	if live {
		return fmt.Errorf("rename item %s to %q: item %s still has content there", itemID, newName, occupant)
	}

	later, err := keepLaterVerdictsTx(ctx, tx, projectID, stream, itemID, occupant, newName)
	if err != nil {
		return err
	}
	steps := []struct {
		what string
		sql  string
		args []any
	}{
		{"move its decisions", `UPDATE unit_decisions d SET item_id=$3, item_name=$5
			WHERE d.project_id=$1 AND d.stream=$2 AND d.item_id=$4
			  AND NOT EXISTS (SELECT 1 FROM unit_decisions m
				WHERE m.project_id=d.project_id AND m.stream=d.stream AND m.item_id=$3
				  AND m.unit=d.unit AND m.variant=d.variant)`,
			[]any{projectID, stream, itemID, occupant, newName}},
		// The ones left are decisions the mover overrides. Each goes into the
		// block history first, against the mover's block for that unit, with
		// who decided it and what they decided, so the review record survives
		// the row. 'decision_superseded' rather than 'decision', because the
		// author did not decide again.
		{"record the decisions the mover overrides", `INSERT INTO block_history
				(project_id, block_id, locale, change_type, text, origin, author, edit_reason, stream, created_at)
			SELECT d.project_id, b.id, d.variant, 'decision_superseded', '', d.review_state, d.decided_by,
				'superseded: ' || $4 || ' was folded into the file moved there, which has its own decision',
				d.stream, NOW()
			FROM unit_decisions d
			JOIN blocks b ON b.project_id=d.project_id AND b.stream=d.stream AND b.item_id=$5 AND b.source_id=d.unit
			WHERE d.project_id=$1 AND d.stream=$2 AND d.item_id=$3`,
			[]any{projectID, stream, occupant, newName, itemID}},
		{"drop the decisions the mover overrides", `DELETE FROM unit_decisions
			WHERE project_id=$1 AND stream=$2 AND item_id=$3`,
			[]any{projectID, stream, occupant}},
		{"move its source proposals", `UPDATE proposed_source_changes SET item_id=$3, item_name=$4
			WHERE project_id=$1 AND stream=$2 AND item_id=$5`,
			[]any{projectID, stream, itemID, newName, occupant}},
		{"move its assets", `UPDATE assets SET item_id=$3, item_name=$4
			WHERE project_id=$1 AND stream=$2 AND item_id=$5`,
			[]any{projectID, stream, itemID, newName, occupant}},
		{"drop its check tallies", `DELETE FROM item_check_tallies
			WHERE project_id=$1 AND stream=$2 AND item_id=$3`,
			[]any{projectID, stream, occupant}},
		{"remove it", `DELETE FROM items WHERE project_id=$1 AND stream=$2 AND id=$3`,
			[]any{projectID, stream, occupant}},
	}
	for _, st := range steps {
		if _, err := tx.ExecContext(ctx, st.sql, st.args...); err != nil {
			return fmt.Errorf("fold the empty item %s at %q into %s: %s: %w", occupant, newName, itemID, st.what, err)
		}
	}
	// The verdicts that replaced the mover's now say what status its
	// translations have.
	now := time.Now().UTC()
	for _, d := range later {
		var blockID, revision string
		err := tx.QueryRowContext(ctx,
			`SELECT id, source_revision FROM blocks WHERE project_id=$1 AND stream=$2 AND item_id=$3 AND source_id=$4`,
			projectID, stream, itemID, d.Unit).Scan(&blockID, &revision)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read the block of decision %s/%s: %w", d.Unit, d.Variant, err)
		}
		if err := projectDecisionTx(ctx, tx, projectID, stream, blockID, revision, d, now); err != nil {
			return err
		}
	}
	return nil
}

// keepLaterVerdictsTx takes out the mover's record of every unit on which the
// occupant holds a verdict on the same wording that replaces it, and returns
// those verdicts, which then move onto the mover. The wording is the same when
// both records are about one translation of one source; a rejection that names
// no source is about the translation alone. The order is
// platstore.Verdict.Replaces: by verdict_at, the server's time of each verdict,
// the later stands, and of two given at the same time the one that does not
// approve. Where either time is unknown, the occupant's rejection replaces the
// mover's approval and nothing else does. The mover's record goes into the
// block history as superseded.
func keepLaterVerdictsTx(ctx context.Context, tx Runner, projectID, stream, mover, occupant, newName string) ([]venue.UnitDecision, error) {
	const beats = `o.project_id=$1 AND o.stream=$2 AND o.item_id=$4
		  AND m.project_id=$1 AND m.stream=$2 AND m.item_id=$3 AND m.unit=o.unit AND m.variant=o.variant
		  AND o.revision <> '' AND o.revision = m.revision
		  AND (o.basis = m.basis OR (o.basis = '' AND o.review_state = '` + venue.ReviewStateRejected + `'))
		  AND o.review_state IN ('` + venue.ReviewStateApproved + `', '` + venue.ReviewStateRejected + `')
		  AND CASE WHEN o.verdict_at IS NOT NULL AND m.verdict_at IS NOT NULL
		      THEN o.verdict_at > m.verdict_at
		           OR (o.verdict_at = m.verdict_at AND o.review_state <> '` + venue.ReviewStateApproved + `'
		               AND m.review_state = '` + venue.ReviewStateApproved + `')
		      ELSE o.review_state = '` + venue.ReviewStateRejected + `' AND m.review_state = '` + venue.ReviewStateApproved + `'
		      END`
	later, err := queryUnitDecisions(ctx, tx, projectID, stream,
		`SELECT `+qualified("o", unitDecisionColumns)+` FROM unit_decisions o, unit_decisions m WHERE `+beats,
		projectID, stream, mover, occupant)
	if err != nil || len(later) == 0 {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO block_history
			(project_id, block_id, locale, change_type, text, origin, author, edit_reason, stream, created_at)
		SELECT m.project_id, b.id, m.variant, 'decision_superseded', '', m.review_state, m.decided_by,
			'superseded: a later decision on this translation was recorded at ' || $5 || ', where the file moved',
			m.stream, NOW()
		FROM unit_decisions o, unit_decisions m
		JOIN blocks b ON b.project_id=m.project_id AND b.stream=m.stream AND b.item_id=m.item_id AND b.source_id=m.unit
		WHERE `+beats, projectID, stream, mover, occupant, newName); err != nil {
		return nil, fmt.Errorf("record the decisions a later one at %q replaces: %w", newName, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM unit_decisions m USING unit_decisions o WHERE `+beats,
		projectID, stream, mover, occupant); err != nil {
		return nil, fmt.Errorf("drop the decisions a later one at %q replaces: %w", newName, err)
	}
	return later, nil
}

func (s *PostgresStore) GetItemByID(ctx context.Context, projectID, stream, itemID string) (*platstore.Item, error) {
	stream = storeutil.DefaultStream(stream)
	row := s.db.QueryRowContext(ctx,
		`SELECT id, project_id, name, format, item_type, properties, collection_id, created_at, updated_at
		 FROM items WHERE project_id=$1 AND stream=$2 AND id=$3 AND `+itemIsLive, projectID, stream, itemID)
	return scanItemPg(row)
}

// ---------------------------------------------------------------------------
// Block storage
// ---------------------------------------------------------------------------

// StoreBlocks stores the blocks it is handed. A source status named as a
// property comes off them first (platstore.DropSourceStatusProperty).
func (s *PostgresStore) StoreBlocks(ctx context.Context, projectID, stream string, blocks []*model.Block) error {
	platstore.DropSourceStatusProperty(blocks)
	return s.storeBlocks(ctx, projectID, stream, "", blocks, nil)
}

// StoreBlocksForItem is StoreBlocks for the blocks of one item.
func (s *PostgresStore) StoreBlocksForItem(ctx context.Context, projectID, stream, itemName string, blocks []*model.Block) error {
	platstore.DropSourceStatusProperty(blocks)
	return s.storeBlocks(ctx, projectID, stream, itemName, blocks, nil)
}

// WriteBackBlocks writes blocks back to the rows they were read from. See
// store.BlockStore for the contract.
func (s *PostgresStore) WriteBackBlocks(ctx context.Context, projectID, stream string, reads []*venue.StoredBlock) (platstore.WriteBackResult, error) {
	wb, blocks := storeutil.NewWriteBack(reads)
	if len(blocks) == 0 {
		return platstore.WriteBackResult{}, nil
	}
	if err := s.storeBlocks(ctx, projectID, stream, "", blocks, wb); err != nil {
		return platstore.WriteBackResult{}, err
	}
	return platstore.WriteBackResult{Written: len(blocks) - len(wb.Skipped()), Skipped: wb.Skipped()}, nil
}

// PruneItemBlocks removes the blocks of one item the producer no longer
// declares. See store.BlockStore for what it is for.
//
// The item's rows are loaded and diffed in Go rather than handed to SQL as a
// NOT IN list: `keep` is one file's worth of keys, but a NOT IN over it binds a
// parameter per key and Postgres stops at 65535. The batched hash prefetch in
// storeBlocks stays under the same ceiling.
//
// Scoped to one stream, so pruning a branch leaves its parent alone.
func (s *PostgresStore) PruneItemBlocks(ctx context.Context, projectID, stream, itemName string, keep []string) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	n, err := pruneItemBlocksTx(ctx, tx, projectID, stream, itemName, keep)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit prune for item %q: %w", itemName, err)
	}
	return n, nil
}

// pruneItemBlocksTx is the work, on whatever executor the caller brings: its
// own transaction, or the one a whole push is landing in.
func pruneItemBlocksTx(ctx context.Context, tx Runner, projectID, stream, itemName string, keep []string) (int, error) {
	if itemName == "" {
		return 0, nil
	}

	rows, err := tx.QueryContext(ctx,
		`SELECT id, source_id FROM blocks WHERE project_id=$1 AND stream=$2 AND item_name=$3`,
		projectID, stream, itemName)
	if err != nil {
		return 0, fmt.Errorf("load item blocks for prune: %w", err)
	}
	declared := make(map[string]struct{}, len(keep))
	for _, k := range keep {
		declared[k] = struct{}{}
	}
	var stale []string
	for rows.Next() {
		var id, srcID string
		if err := rows.Scan(&id, &srcID); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan item block for prune: %w", err)
		}
		// The producer's key for this row: what it last sent, falling back to
		// the row id for a legacy row stored before source ids were recorded.
		key := srcID
		if key == "" {
			key = id
		}
		if _, still := declared[key]; !still {
			stale = append(stale, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("item block rows for prune: %w", err)
	}
	if len(stale) == 0 {
		return 0, nil
	}

	for _, table := range storeutil.BlockScopedTables() {
		q := `DELETE FROM ` + table + ` WHERE project_id=$1 AND stream=$2 AND block_id = ANY($3::text[])`
		if _, err := tx.ExecContext(ctx, q, projectID, stream, stale); err != nil {
			return 0, fmt.Errorf("prune %s for item %q: %w", table, itemName, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM blocks WHERE project_id=$1 AND stream=$2 AND id = ANY($3::text[])`,
		projectID, stream, stale); err != nil {
		return 0, fmt.Errorf("prune blocks for item %q: %w", itemName, err)
	}
	return len(stale), nil
}

// SetBlockOrder records an item's document order. See store.BlockStore.
func (s *PostgresStore) SetBlockOrder(ctx context.Context, projectID, stream, itemName string, keys []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := setBlockOrderTx(ctx, tx, projectID, stream, itemName, keys); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit block order for item %q: %w", itemName, err)
	}
	return nil
}

// setBlockOrderTx is the work, on whatever executor the caller brings: its own
// transaction, or the one a whole push is landing in.
//
// Rows are diffed in Go and only the ones whose position moved are written, so
// a push that changed one paragraph writes one row rather than the file. The
// per-row update matches how storeBlocksTx writes the blocks themselves.
func setBlockOrderTx(ctx context.Context, tx Runner, projectID, stream, itemName string, keys []string) error {
	if itemName == "" || len(keys) == 0 {
		return nil
	}
	stream = storeutil.DefaultStream(stream)

	// Position counted from 1, because 0 is what an unplaced row carries.
	position := make(map[string]int, len(keys))
	for i, key := range keys {
		if key == "" {
			continue
		}
		if _, seen := position[key]; !seen {
			position[key] = i + 1
		}
	}

	rows, err := tx.QueryContext(ctx,
		`SELECT id, source_id, position FROM blocks WHERE project_id=$1 AND stream=$2 AND item_name=$3`,
		projectID, stream, itemName)
	if err != nil {
		return fmt.Errorf("load item blocks for ordering: %w", err)
	}
	type move struct {
		id  string
		pos int
	}
	var moves []move
	for rows.Next() {
		var id, srcID string
		var have int
		if err := rows.Scan(&id, &srcID, &have); err != nil {
			rows.Close()
			return fmt.Errorf("scan item block for ordering: %w", err)
		}
		// The producer's key for this row: what it last sent, falling back to
		// the row id for a legacy row stored before source ids were recorded.
		key := srcID
		if key == "" {
			key = id
		}
		want, declared := position[key]
		if declared && want != have {
			moves = append(moves, move{id: id, pos: want})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("item block rows for ordering: %w", err)
	}
	if len(moves) == 0 {
		return nil
	}

	stmt, err := tx.PrepareContext(ctx,
		`UPDATE blocks SET position=$1 WHERE project_id=$2 AND stream=$3 AND id=$4`)
	if err != nil {
		return fmt.Errorf("prepare block ordering: %w", err)
	}
	defer stmt.Close()
	for _, m := range moves {
		if _, err := stmt.ExecContext(ctx, m.pos, projectID, stream, m.id); err != nil {
			return fmt.Errorf("set position of block %s: %w", m.id, err)
		}
	}
	return nil
}

func (s *PostgresStore) storeBlocks(ctx context.Context, projectID, stream, itemName string, blocks []*model.Block, wb *storeutil.WriteBack) error {
	ctx, lapses := s.collectLapses(ctx)
	// Shared with other block writes, and taken before any row, so a push
	// applying to the stream commits first or waits for this write to.
	tx, err := beginStreamWrite(ctx, s.db, projectID, stream, false)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := storeBlocksTx(ctx, tx, projectID, stream, itemName, blocks, wb); err != nil {
		return err
	}
	if err := auditoutbox.Commit(ctx, tx); err != nil {
		return err
	}
	s.reportLapses(ctx, lapses)
	return nil
}

// storeBlocksTx is the work, on whatever executor the caller brings.
//
// A non-nil wb makes it a write-back of item-less blocks read from this store.
// A block is written only to an existing row that still holds the source
// revision the caller read. The UPDATE checks that revision itself, so a push
// that commits between this call's read and its write is caught too. Every
// other block is recorded on wb as skipped, and nothing else is written for it.
// A write-back keeps the row's stored context hash: the properties a server step
// records are its own bookkeeping, and the producer's next push compares against
// the context hash its own push stored.
func storeBlocksTx(ctx context.Context, tx Runner, projectID, stream, itemName string, blocks []*model.Block, wb *storeutil.WriteBack) error {
	stream = storeutil.DefaultStream(stream)

	// The language the project's source is written in, which every source
	// revision the store stamps is taken under (venue.SourceRevision).
	source, err := projectSourceLanguagePg(ctx, tx, projectID)
	if err != nil {
		return err
	}

	// For the blocks of one item, map the reader's IDs (source_id) to the
	// project's own.
	//
	// Both directions are loaded, because a block can arrive carrying either
	// kind of ID. A push or a format read supplies the caller's own ID. A caller
	// that read blocks out of this store, such as the extraction worker, hands
	// back the internal ID. Treated as a new caller ID, it would mint a second
	// row for stored content.
	//
	// Content that arrives at a path whose file was retired takes the retired
	// rows back first, so the maps below find them (returnItemTx).
	if stream == mainStream && itemName != "" {
		if _, err := returnItemTx(ctx, tx, projectID, itemName, blocks); err != nil {
			return err
		}
	}
	existingSourceIDs := map[string]string{} // caller/source id → internal id
	internalSourceIDs := map[string]string{} // internal id → its source id
	// The item's durable identity, recorded on every block so a rename moves the
	// address and nothing else. Resolve-or-create, and through the same helper
	// the decision ledger uses: storing blocks for an item IS the assertion that
	// the item exists, and if the two paths minted ids independently a block and
	// the decision about it would disagree on which file they belong to. Empty
	// only for an item-less write.
	var itemID string
	if itemName != "" {
		if itemID, err = resolveItemIDPg(ctx, tx, projectID, stream, itemName); err != nil {
			return err
		}
	}
	if itemName != "" {
		rows, err := tx.QueryContext(ctx,
			`SELECT source_id, id FROM blocks WHERE project_id=$1 AND stream=$2 AND item_name=$3`,
			projectID, stream, itemName)
		if err != nil {
			return fmt.Errorf("load source_id mapping: %w", err)
		}
		for rows.Next() {
			var srcID, intID string
			if err := rows.Scan(&srcID, &intID); err != nil {
				rows.Close()
				return fmt.Errorf("scan source_id mapping: %w", err)
			}
			if srcID != "" {
				existingSourceIDs[srcID] = intID
			}
			internalSourceIDs[intID] = srcID
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("source_id mapping rows: %w", err)
		}

		// Adopt legacy item-less rows: the historical connector-ingest path
		// stored fetched blocks with item_name='' under their raw format-reader
		// IDs. When this item stores a reader ID it does not already map, claim
		// the orphaned row for the item (stamping item_name + source_id) instead
		// of minting a duplicate internal ID. The row, its targets and its
		// history heal in place, and the hash query below picks up the adopted
		// row like any other item-scoped block.
		adopt, err := tx.PrepareContext(ctx,
			`UPDATE blocks SET item_name=$1, source_id=$2 WHERE project_id=$3 AND stream=$4 AND id=$5 AND item_name=''`)
		if err != nil {
			return fmt.Errorf("prepare legacy adoption: %w", err)
		}
		for _, b := range blocks {
			srcKey := convergence.BlockKey(b)
			if _, mapped := existingSourceIDs[srcKey]; mapped {
				continue
			}
			if _, isInternal := internalSourceIDs[b.ID]; isInternal {
				continue // already a row of this item; nothing to adopt
			}
			// The row is found by its internal id; the source_id it adopts is
			// the caller's durable key, not that id.
			res, err := adopt.ExecContext(ctx, itemName, srcKey, projectID, stream, b.ID)
			if err != nil {
				adopt.Close()
				return fmt.Errorf("adopt legacy block %s: %w", b.ID, err)
			}
			if n, _ := res.RowsAffected(); n > 0 {
				existingSourceIDs[srcKey] = b.ID
			}
		}
		adopt.Close()
	}

	stmt, err := tx.PrepareContext(ctx,
		`INSERT INTO blocks (id, project_id, stream, item_name, item_id, source_id, name, type, mime_type, translatable,
			content_hash, context_hash, source_revision, source_json, properties, overlays, word_count, stored_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)
		 ON CONFLICT(project_id, stream, id) DO UPDATE SET
			-- An item-less write (StoreBlocks, the editor saving one target)
			-- carries no item, and must not be read as the block having lost the
			-- one it has. Blank means unsaid, exactly as it does one level up in
			-- keepUndeclaredProperties.
			item_name=CASE WHEN EXCLUDED.item_name <> '' THEN EXCLUDED.item_name ELSE blocks.item_name END,
			item_id=CASE WHEN EXCLUDED.item_id <> '' THEN EXCLUDED.item_id ELSE blocks.item_id END,
			name=EXCLUDED.name, type=EXCLUDED.type, mime_type=EXCLUDED.mime_type,
			translatable=EXCLUDED.translatable, content_hash=EXCLUDED.content_hash,
			context_hash=EXCLUDED.context_hash, source_revision=EXCLUDED.source_revision,
			source_json=EXCLUDED.source_json, word_count=EXCLUDED.word_count,
			properties=EXCLUDED.properties, overlays=EXCLUDED.overlays, updated_at=EXCLUDED.updated_at`)
	if err != nil {
		return fmt.Errorf("prepare stmt: %w", err)
	}
	defer stmt.Close()

	var guarded *sql.Stmt
	if wb != nil {
		guarded, err = tx.PrepareContext(ctx,
			`UPDATE blocks SET name=$1, type=$2, mime_type=$3, translatable=$4, content_hash=$5,
				source_revision=$6, source_json=$7, properties=$8, overlays=$9, word_count=$10, updated_at=$11
			 WHERE project_id=$12 AND stream=$13 AND id=$14 AND source_revision=$15`)
		if err != nil {
			return fmt.Errorf("prepare write-back stmt: %w", err)
		}
		defer guarded.Close()
	}

	// Batch-load existing block source revisions + prior target locales
	// for change-log diffing. Targets live in the translations table
	// (#403/#405); we pull their locales here so logChange can
	// distinguish target_added vs target_modified on upsert.
	type existingBlock struct {
		sourceRevision string
		// replaced is the source_json of a block whose source the write changes.
		replaced string
		locales  map[string]struct{}
	}
	var replaced []replacedSource
	existingBlocks := map[string]existingBlock{}
	oldTargetText := map[string]map[string]string{} // blockID → variant → prior text, for block_history
	textFixes := map[string][]openTextFix{}         // blockID → the open proposals of a new wording
	owed := map[platstore.TargetRef]string{}        // the translations owed a draft, by revision
	var changed []platstore.TargetRef               // the translations this write changes
	{
		// Bound the prefetch to incoming blocks' resolved row IDs. Loading the
		// whole item or project could exceed PostgreSQL's bind-parameter limit.
		var ids, incoming []string
		seen := map[string]struct{}{}
		for _, b := range blocks {
			rid := b.ID
			if itemName != "" {
				if _, isInternal := internalSourceIDs[b.ID]; !isInternal {
					if mapped, found := existingSourceIDs[convergence.BlockKey(b)]; found {
						rid = mapped
					}
				}
			}
			if _, dup := seen[rid]; !dup {
				seen[rid] = struct{}{}
				ids, incoming = append(ids, rid), append(incoming, venue.SourceRevision(b, source))
			}
		}

		const prefetchChunk = 5000
		for start := 0; start < len(ids); start += prefetchChunk {
			end := min(start+prefetchChunk, len(ids))
			hashRows, err := tx.QueryContext(ctx,
				`SELECT b.id, b.source_revision, CASE WHEN b.source_revision <> k.revision THEN b.source_json ELSE '' END
				 FROM unnest($3::text[], $4::text[]) AS k(id, revision)
				 JOIN blocks b ON b.project_id=$1 AND b.stream=$2 AND b.id = k.id`,
				projectID, stream, ids[start:end], incoming[start:end])
			if err != nil {
				return fmt.Errorf("batch hash lookup: %w", err)
			}
			var present []string
			for hashRows.Next() {
				had := existingBlock{locales: map[string]struct{}{}}
				var bid string
				if err := hashRows.Scan(&bid, &had.sourceRevision, &had.replaced); err != nil {
					hashRows.Close()
					return fmt.Errorf("scan source revision: %w", err)
				}
				existingBlocks[bid] = had
				present = append(present, bid)
			}
			// A truncated read here silently drops existing blocks from the
			// prefetch, so they get relabeled source_added and lose approvals and
			// target history on a source change.
			if err := hashRows.Err(); err != nil {
				hashRows.Close()
				return fmt.Errorf("batch hash lookup rows: %w", err)
			}
			hashRows.Close()
			if len(present) == 0 {
				continue
			}

			// Load existing locales per block for target diff.
			localeMap, err := LoadBlockTargetLocales(ctx, tx, "pg", projectID, stream, present)
			if err != nil {
				return fmt.Errorf("batch locale lookup: %w", err)
			}
			for bid, locs := range localeMap {
				if eb, ok := existingBlocks[bid]; ok {
					for _, l := range locs {
						eb.locales[l] = struct{}{}
					}
					existingBlocks[bid] = eb
				}
			}

			// Capture prior target text for change-history before the upsert
			// overwrites it.
			ot, otErr := loadOldTargetText(ctx, tx, projectID, stream, present)
			if otErr != nil {
				return fmt.Errorf("batch old-target load: %w", otErr)
			}
			maps.Copy(oldTargetText, ot)

			fixes, err := openTextFixesPg(ctx, tx, projectID, stream, present)
			if err != nil {
				return err
			}
			maps.Copy(textFixes, fixes)

			revisions, err := owedRevisions(ctx, tx, projectID, stream, present)
			if err != nil {
				return err
			}
			maps.Copy(owed, revisions)
		}
	}

	now := time.Now().UTC()
	for _, b := range blocks {
		sourceID := ""
		internalID := b.ID

		if itemName != "" {
			// An ID this item's rows already carry is that row: the block was
			// read out of this store and is being written back. It is checked
			// before the caller-ID map because naming a row directly is the
			// stronger claim. The two collide only on duplicate rows from #1527,
			// where resolving to the original row is also the repair.
			if existingSource, isInternal := internalSourceIDs[b.ID]; isInternal {
				internalID = b.ID
				sourceID = existingSource
			} else {
				// The caller's DURABLE identity, not its reader id. A reader
				// numbers blocks as it goes for formats with no natural key. Keyed
				// on that id, deleting one paragraph would renumber every block
				// below it, and each stored row would rebind to its neighbour's
				// text, carrying that row's history, decisions and translation
				// onto content that was never reviewed.
				//
				// convergence.BlockKey resolves to the structural name a reader
				// assigns (core/model/structural.go), which moves only when the
				// document's structure does. The block's own ID still rides the
				// wire untouched, so the round trip is unaffected.
				sourceID = convergence.BlockKey(b)
				if existingID, found := existingSourceIDs[sourceID]; found {
					internalID = existingID
				} else {
					internalID = storeutil.NewBlockID()
					existingSourceIDs[sourceID] = internalID
					internalSourceIDs[internalID] = sourceID
				}
			}
			b.ID = internalID
		}

		identity := model.ComputeIdentity(b)
		sourceRevision := venue.SourceRevision(b, source)

		existing, isExisting := existingBlocks[internalID]
		isNew := !isExisting
		if wb != nil && !wb.Admits(internalID, isExisting, existing.sourceRevision) {
			continue
		}

		src, _ := b.Edition(model.EditionKey{})
		sourceJSON, err := json.Marshal(src.Runs)
		if err != nil {
			return fmt.Errorf("marshal source for block %s: %w", internalID, err)
		}
		// Fold the source-authoring status into properties: the store has no
		// SourceStatus column, so the source-first gate's stamp must ride here to
		// survive the round-trip (bowrain/core/store.PropsForStore).
		propsJSON, err := json.Marshal(platstore.PropsForStore(b))
		if err != nil {
			return fmt.Errorf("marshal properties for block %s: %w", internalID, err)
		}
		// Stand-off overlays (segmentation, term, entity, term-candidate, qa,
		// alignment) ride alongside source_json so they survive the round-trip.
		// Without this they would be dropped, and the entity→concept promote path
		// would break on the next GetBlocks. Nil/empty overlays encode to "[]".
		overlaysJSON, err := MarshalOverlays(b.Overlays)
		if err != nil {
			return fmt.Errorf("marshal overlays for block %s: %w", internalID, err)
		}

		if wb != nil {
			res, err := guarded.ExecContext(ctx,
				b.Name, b.Type, b.MimeType, b.Translatable,
				identity.ContentHash, sourceRevision,
				string(sourceJSON), string(propsJSON), string(overlaysJSON),
				model.CountWordsInRunsJSON(string(sourceJSON)), now,
				projectID, stream, internalID, wb.Base(internalID))
			if err != nil {
				return fmt.Errorf("write back block %s: %w", internalID, err)
			}
			if n, _ := res.RowsAffected(); n == 0 {
				// The row was removed or its source changed after the
				// prefetch above read it.
				wb.Skip(internalID)
				continue
			}
		} else {
			_, err = stmt.ExecContext(ctx,
				internalID, projectID, stream, itemName, itemID, sourceID, b.Name, b.Type, b.MimeType, b.Translatable,
				identity.ContentHash, identity.ContextHash, sourceRevision,
				string(sourceJSON), string(propsJSON), string(overlaysJSON),
				model.CountWordsInRunsJSON(string(sourceJSON)), now, now)
			if err != nil {
				return fmt.Errorf("store block %s: %w", internalID, err)
			}
		}

		// Write targets + annotations into the kind-specific tables.
		if err := SyncBlockOverlays(ctx, tx, "pg", projectID, stream, internalID, b, now); err != nil {
			return err
		}

		// Record content history for changed targets so prior content can be
		// restored (per-edit rollback). Uses the pre-upsert text captured above.
		if err := recordTargetHistoryPg(ctx, tx, projectID, stream, internalID, oldTargetText[internalID], b, now); err != nil {
			return err
		}
		changed = append(changed, changedTranslations(internalID, b, oldTargetText[internalID], owed)...)

		if isNew {
			if err := logChange(ctx, tx, projectID, stream, internalID, "source_added", "", identity.ContentHash); err != nil {
				return fmt.Errorf("log change for block %s: %w", internalID, err)
			}
			srcKey := b.EditionKeyOf(model.EditionKey{})
			for key := range b.EachEdition {
				if key == srcKey {
					continue
				}
				variant := VariantKeyText(key)
				if err := logChange(ctx, tx, projectID, stream, internalID, "target_added", variant, ""); err != nil {
					return fmt.Errorf("log target change for block %s variant %s: %w", internalID, variant, err)
				}
			}
		} else {
			if existing.sourceRevision != sourceRevision {
				if err := logChange(ctx, tx, projectID, stream, internalID, "source_modified", "", identity.ContentHash); err != nil {
					return fmt.Errorf("log change for block %s: %w", internalID, err)
				}
				if existing.replaced != "" {
					replaced = append(replaced, replacedSource{internalID, existing.replaced})
				}
				// The source half of every pairing this unit's decisions blessed
				// has moved, its wording or an inline code, so the projections
				// are re-derived against the stream's ledger. An approval made
				// for the old source drops to the presence baseline; a decision
				// that blessed exactly the source the block now carries applies
				// again. The decisions themselves stay: they are facts about a
				// source, and that history is what lets a restored source find
				// its approval without a re-review.
				if err := settleDecisionProjectionsPg(ctx, tx, projectID, stream, internalID, sourceRevision); err != nil {
					return err
				}
				// A proposed approval blesses one revision of the source, so
				// the open ones for any other revision lapse with the write.
				if err := lapseSourceApprovalsPg(ctx, tx, projectID, stream, internalID, sourceRevision); err != nil {
					return err
				}
				// A proposal of the wording the write brings has what it asked for.
				if err := settleTextFixesPg(ctx, tx, textFixes[internalID], b.SourceRuns(), sourceRevision); err != nil {
					return err
				}
			}
			// A target is logged when its text moved, not merely because the
			// caller carried it. Every write-back caller hands over the whole
			// block with every locale hydrated. Logging on presence alone would
			// stamp one locale's draft, or a settlement stamp, as a change in
			// every other locale, and a locale-scoped pull would re-serve blocks
			// nobody touched. recordTargetHistoryPg already asks this question
			// of the same snapshot, a few lines above.
			prevText := oldTargetText[internalID]
			srcKey := b.EditionKeyOf(model.EditionKey{})
			for key, nt := range b.EachEdition {
				if key == srcKey {
					continue
				}
				variant := VariantKeyText(key)
				_, had := existing.locales[variant]
				if had && model.RunsText(nt.Runs) == prevText[variant] {
					continue
				}
				changeType := "target_added"
				if had {
					changeType = "target_modified"
				}
				if err := logChange(ctx, tx, projectID, stream, internalID, changeType, variant, ""); err != nil {
					return fmt.Errorf("log target change for block %s variant %s: %w", internalID, variant, err)
				}
			}
		}
	}

	if err := recordReplacedSources(ctx, tx, projectID, stream, replaced, now); err != nil {
		return err
	}
	return markWritten(ctx, tx, projectID, stream, changed, owed)
}

// projectSourceLanguagePg is the language a project's source is written in,
// the key every source revision the store stamps is taken under. A project
// with no row, or none named, takes revisions under no language.
func projectSourceLanguagePg(ctx context.Context, q Runner, projectID string) (model.LocaleID, error) {
	var source string
	err := q.QueryRowContext(ctx, `SELECT default_source_language FROM projects WHERE id=$1`, projectID).Scan(&source)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("read the source language of project %s: %w", projectID, err)
	}
	return model.LocaleID(source), nil
}

func (s *PostgresStore) GetBlock(ctx context.Context, projectID, stream, blockID string) (*venue.StoredBlock, error) {
	stream = storeutil.DefaultStream(stream)
	row := s.db.QueryRowContext(ctx,
		`SELECT id, project_id, item_name, source_id, name, type, mime_type, translatable, content_hash, context_hash,
			source_revision, source_json, properties, overlays, stored_at, updated_at
		 FROM blocks WHERE project_id=$1 AND stream=$2 AND id=$3`, projectID, stream, blockID)
	sb, err := scanStoredBlockPg(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("block %s not found in project %s stream %s: %w", blockID, projectID, stream, err)
	}
	if err != nil {
		return nil, fmt.Errorf("read block %s: %w", blockID, err)
	}
	if err := HydrateOverlays(ctx, s.db.DB, "pg", projectID, stream, []*venue.StoredBlock{sb}); err != nil {
		return nil, err
	}
	return sb, nil
}

// blockFilterPg is the FROM/WHERE half of a BlockQuery: the block predicates,
// plus the per-locale translations join the status and target-text filters
// read. GetBlocks and CountBlocks share it so a filtered page and its counts
// can never disagree about what matches.
type blockFilterPg struct {
	join  string // "" when the query needs no per-locale row
	where string
	args  []any
}

// pgStatusBucket is the SQL twin of the editor's getBlockStatus: the bucket a
// block's target for the joined locale falls into. Both must agree, or the
// server's counts contradict the chip the editor renders beside them.
const pgStatusBucket = `CASE
	WHEN COALESCE(t.target_json->>'status', '') = 'established' THEN 'established'
	WHEN COALESCE(t.text, '') = '' THEN 'not-started'
	WHEN t.target_json->>'status' = 'translated' THEN 'translated'
	WHEN t.target_json->>'status' = 'draft' THEN 'draft'
	WHEN b.properties::jsonb->>'translation-status' = 'reviewed' THEN 'established'
	WHEN b.properties::jsonb->>'translation-status' = 'draft' THEN 'draft'
	WHEN b.properties::jsonb->>'translation-origin' IN ('machine', 'pseudo') THEN 'draft'
	ELSE 'translated'
END`

// pgSourceRuns is block b's source runs as a JSON array. It is empty where the
// column holds JSON null, as a nil run slice marshals, and where a run holds a
// NUL character, which PostgreSQL cannot read. A search reads a whole project,
// so only a row with the escape of a NUL is parsed to find out.
const pgSourceRuns = `CASE WHEN strpos(b.source_json, '\u0000') > 0 AND NOT pg_input_is_valid(b.source_json, 'jsonb') THEN '[]'::jsonb
	WHEN jsonb_typeof(b.source_json::jsonb) = 'array' THEN b.source_json::jsonb ELSE '[]'::jsonb END`

// pgSourceTextMatch tests the substring against each source run's text
// separately. Text runs serialize flat ({"text":"literal"}), so the run's
// text is at ->>'text'; every other run kind nests under its own
// discriminator and yields NULL there.
const pgSourceTextMatch = `EXISTS (
	SELECT 1 FROM jsonb_array_elements(` + pgSourceRuns + `) r WHERE strpos(lower(COALESCE(r->>'text', '')), lower(%s)) > 0
)`

// pgDocumentPoint renders the (position, id) coordinate of one block as a
// subquery, so a caller asking for a unit's neighbours states the unit and the
// database resolves where in its item that unit sits. A block the query names
// but the item does not hold yields no row, and the comparison against it keeps
// nothing: an unknown anchor has no neighbourhood rather than the item's first
// blocks.
func pgDocumentPoint(bind func(any) string, q platstore.BlockQuery, id string) string {
	return "(SELECT a.position, a.id FROM blocks a WHERE a.project_id = " + bind(q.ProjectID) +
		" AND a.stream = " + bind(storeutil.DefaultStream(q.Stream)) +
		" AND a.id = " + bind(id) + ")"
}

// pgRunTexts is a block's source runs' texts, lowered and joined with a
// separator no matched word holds (U+0001).
const pgRunTexts = `COALESCE((SELECT string_agg(lower(COALESCE(r->>'text', '')), chr(1)) FROM jsonb_array_elements(` + pgSourceRuns + `) r), '')`

// pgBlockFilter renders a BlockQuery into bound SQL. withStatus is false for
// the counts query, whose histogram would otherwise be filtered to one bucket.
func pgBlockFilter(query platstore.BlockQuery, withStatus bool) blockFilterPg {
	where := []string{"b.project_id = $1"}
	args := []any{query.ProjectID}
	paramN := 2
	bind := func(v any) string {
		args = append(args, v)
		p := fmt.Sprintf("$%d", paramN)
		paramN++
		return p
	}

	// A block belongs to one stream. Unfiltered, every query would read its
	// branches' rows alongside its own, because the same block id exists on
	// each. The scope is applied here rather than left to each caller.
	where = append(where, "b.stream = "+bind(storeutil.DefaultStream(query.Stream)))

	if query.ItemName != "" {
		where = append(where, "b.item_name = "+bind(query.ItemName))
	}
	if len(query.IDs) > 0 {
		var pb strings.Builder
		pb.WriteString("b.id IN (")
		for i, id := range query.IDs {
			if i > 0 {
				pb.WriteByte(',')
			}
			pb.WriteString(bind(id))
		}
		pb.WriteByte(')')
		where = append(where, pb.String())
	}
	if query.ContentHash != "" {
		where = append(where, "b.content_hash = "+bind(query.ContentHash))
	}
	// The keyset cursor. Rows come back in id order, so "after this id" is the
	// next page. See BlockQuery.AfterID.
	if query.AfterID != "" {
		where = append(where, "b.id > "+bind(query.AfterID))
	}
	// The cursor pointing the other way; see BlockQuery.BeforeID. The rows are
	// selected in descending id order so a Limit takes the NEAREST predecessors;
	// GetBlocks puts them back in ascending order.
	if query.BeforeID != "" {
		where = append(where, "b.id < "+bind(query.BeforeID))
	}
	// The positional cursors, see BlockQuery.DocumentBefore. They compare the
	// same (position, id) pair a document listing sorts by, so a window either
	// side of a unit reads the file rather than the order its ids were minted.
	ord := platstore.OrderingOf(query)
	if ord.Before != "" {
		where = append(where, "(b.position, b.id) < "+pgDocumentPoint(bind, query, ord.Before))
	}
	if ord.After != "" {
		where = append(where, "(b.position, b.id) > "+pgDocumentPoint(bind, query, ord.After))
	}
	if query.Translatable != nil {
		where = append(where, "b.translatable = "+bind(*query.Translatable))
	}

	join := ""
	if query.TargetLocale != "" {
		stream := bind(storeutil.DefaultStream(query.Stream))
		locale := bind(query.TargetLocale)
		join = fmt.Sprintf(`LEFT JOIN translations t
			ON t.project_id = b.project_id AND t.block_id = b.id AND t.stream = %s AND t.locale = %s`, stream, locale)
	}
	if query.Text != "" {
		// One placeholder, referenced from both sides of the OR.
		p := bind(query.Text)
		match := fmt.Sprintf(pgSourceTextMatch, p)
		if join != "" {
			match = fmt.Sprintf("(%s OR strpos(lower(COALESCE(t.text, '')), lower(%s)) > 0)", match, p)
		}
		where = append(where, match)
	}
	if len(query.TextAny) > 0 {
		alts := make([]string, 0, len(query.TextAny))
		for _, text := range query.TextAny {
			p := bind(text)
			match := fmt.Sprintf(pgSourceTextMatch, p)
			// A substring test on the raw column first, so the run JSON is
			// parsed only for rows that hold the text at all. Without it a
			// word list reads every row's JSON once per word.
			if storeutil.VerbatimInJSON(text) {
				match = fmt.Sprintf("(strpos(lower(b.source_json), lower(%s)) > 0 AND %s)", p, match)
			}
			alts = append(alts, match)
		}
		where = append(where, "("+strings.Join(alts, " OR ")+")")
	}
	if withStatus && query.Status != "" && join != "" {
		where = append(where, pgStatusBucket+" = "+bind(query.Status))
		if query.Status == platstore.BlockStatusNotStarted {
			where = append(where, storeutil.PgAsksForTranslation)
		}
	}

	return blockFilterPg{join: join, where: strings.Join(where, " AND "), args: args}
}

// Instrumented because this is the operation class that has twice been the
// answer: the 22-second dashboard (#2105) and the read that OOM-killed the
// server. A transaction that says a request took 22 seconds restates the
// request log; a span saying this ran forty times is the finding.

// blockScope describes what a block query was scoped BY, never what it was
// scoped to. A span description is a label Sentry groups on, so putting a
// project id in it would mint a separate row per project and group nothing,
// for the same reason a transaction is named by its route and not its URL. What is
// worth seeing is the shape: whether a read was bounded to one item, to a page,
// or to everything.
func blockScope(q platstore.BlockQuery) string {
	switch {
	case len(q.IDs) > 0:
		return "by-id"
	case q.ItemName != "":
		return "item"
	case q.AfterID != "":
		return "page"
	case q.Limit > 0:
		return "limited"
	default:
		return "whole-stream"
	}
}

// BlockListOrder is how a listing reads a file: the order its blocks are read
// in, which is what `position` records. Position 0 is a row nothing has placed,
// and the id tiebreak leaves those exactly where they were.
//
// BlockIDOrder is the keyset order a walk rides on, and each has a descending
// twin for a cursor that reads backwards. Both stores render the same four
// through BlockOrderSQL, because a page the two ordered differently would put
// one file in two orders depending on which database answered.
const (
	BlockListOrder     = "b.item_name, b.position, b.id"
	blockListOrderDesc = "b.item_name DESC, b.position DESC, b.id DESC"
	BlockIDOrder       = "b.id"
	blockIDOrderDesc   = "b.id DESC"
)

// BlockOrderSQL is the ORDER BY a resolved ordering asks for, over a blocks
// table aliased `b`.
func BlockOrderSQL(ord platstore.BlockOrdering) string {
	switch {
	case ord.Document && ord.Backward:
		return blockListOrderDesc
	case ord.Document:
		return BlockListOrder
	case ord.Backward:
		return blockIDOrderDesc
	}
	return BlockIDOrder
}

func (s *PostgresStore) GetBlocks(ctx context.Context, query platstore.BlockQuery) ([]*venue.StoredBlock, error) {
	defer observe.StartSpan(ctx, "db.query", "store.GetBlocks "+blockScope(query))()
	return getBlocksOn(ctx, s.db, query)
}

// getBlocksOn is GetBlocks on q, which is the pool or one transaction.
func getBlocksOn(ctx context.Context, q Runner, query platstore.BlockQuery) ([]*venue.StoredBlock, error) {

	f := pgBlockFilter(query, true)

	// Constant skeleton + rendered fragments that carry $N placeholders only;
	// every value binds through args. Limit and offset are ints, formatted.
	const skeleton = `SELECT ` + storedBlockColumns + `
		 FROM blocks b %s WHERE %s ORDER BY %s%s`
	// A keyset page is walked by id, so it stays ordered by id whatever the
	// caller asked for. See BlockQuery.Order and OrderingOf.
	ord := platstore.OrderingOf(query)
	order := BlockOrderSQL(ord)
	page := ""
	if query.Limit > 0 {
		page += fmt.Sprintf(" LIMIT %d", query.Limit)
	}
	if query.Offset > 0 {
		page += fmt.Sprintf(" OFFSET %d", query.Offset)
	}

	rows, err := q.QueryContext(ctx, fmt.Sprintf(skeleton, f.join, f.where, order, page), f.args...)
	if err != nil {
		return nil, fmt.Errorf("query blocks: %w", err)
	}
	defer rows.Close()

	var result []*venue.StoredBlock
	for rows.Next() {
		sb, err := scanStoredBlockPg(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, sb)
	}
	// A backwards cursor selected the nearest rows first. Reversing hands the
	// caller a window that reads forwards, whichever side of a block it asked
	// for.
	if ord.Backward {
		slices.Reverse(result)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := HydrateOverlays(ctx, q, "pg", query.ProjectID, storeutil.DefaultStream(query.Stream), result); err != nil {
		return nil, err
	}
	return result, nil
}

// CountBlocks answers the editor's progress bar with one aggregate instead of
// a full page of hydrated blocks.
func (s *PostgresStore) CountBlocks(ctx context.Context, query platstore.BlockQuery) (platstore.BlockCounts, error) {
	defer observe.StartSpan(ctx, "db.query", "store.CountBlocks "+blockScope(query))()

	f := pgBlockFilter(query, false)
	bucket := "''"
	if f.join != "" {
		bucket = pgStatusBucket
	}

	const skeleton = `SELECT count(*),
			count(*) FILTER (WHERE x.translatable),
			count(*) FILTER (WHERE x.translatable AND x.bucket = 'not-started'),
			count(*) FILTER (WHERE x.translatable AND x.bucket = 'draft'),
			count(*) FILTER (WHERE x.translatable AND x.bucket = 'translated'),
			count(*) FILTER (WHERE x.translatable AND x.bucket = 'established')
		 FROM (SELECT ` + storeutil.PgAsksForTranslation + ` AS translatable, %s AS bucket FROM blocks b %s WHERE %s) x`

	var out platstore.BlockCounts
	err := s.db.QueryRowContext(ctx, fmt.Sprintf(skeleton, bucket, f.join, f.where), f.args...).
		Scan(&out.Total, &out.Translatable, &out.NotStarted, &out.Draft, &out.Translated, &out.Established)
	if err != nil {
		return platstore.BlockCounts{}, fmt.Errorf("count blocks: %w", err)
	}
	return out, nil
}

// CountBlocksEach counts the blocks matching each word list in one
// aggregate over the query's rows, one FILTER per list.
func (s *PostgresStore) CountBlocksEach(ctx context.Context, query platstore.BlockQuery, words [][]string) ([]int, error) {
	defer observe.StartSpan(ctx, "db.query", "store.CountBlocksEach "+blockScope(query))()

	out := make([]int, len(words))
	var counted []int
	for i, w := range words {
		if len(w) > 0 {
			counted = append(counted, i)
		}
	}
	if len(counted) == 0 {
		return out, nil
	}
	query.TextAny = nil
	query.TargetLocale = ""
	f := pgBlockFilter(query, false)
	args := f.args
	bind := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	// Each row's run texts are lowered and joined once, with a separator no
	// word holds, so a word still matches only within one run, and each list
	// is a substring test on that text. MATERIALIZED keeps the planner from
	// inlining the texts into every FILTER, which parses each row's run JSON
	// once per list.
	filters := make([]string, len(counted))
	for j, i := range counted {
		alts := make([]string, len(words[i]))
		for k, w := range words[i] {
			alts[k] = "strpos(x.t, lower(" + bind(w) + ")) > 0"
		}
		filters[j] = "count(*) FILTER (WHERE " + strings.Join(alts, " OR ") + ")"
	}
	// Constant fragments and $N placeholders only; every word binds through
	// args (this package's G201 contract).
	sqlText := "WITH x AS MATERIALIZED (SELECT " + pgRunTexts + " AS t FROM blocks b " + f.join + " WHERE " + f.where + ") SELECT " + strings.Join(filters, ", ") + " FROM x"
	dest := make([]any, len(counted))
	got := make([]int, len(counted))
	for j := range got {
		dest[j] = &got[j]
	}
	if err := s.db.QueryRowContext(ctx, sqlText, args...).Scan(dest...); err != nil {
		return nil, fmt.Errorf("count blocks each: %w", err)
	}
	for j, i := range counted {
		out[i] = got[j]
	}
	return out, nil
}

// ListPendingReview pages the (block, locale) pairs whose stored target still
// needs a review decision. It is one indexed join; a blocks fetch per item
// takes minutes at dogfood scale (978 items).
func (s *PostgresStore) ListPendingReview(ctx context.Context, q platstore.PendingReviewQuery) ([]platstore.PendingReviewRef, int, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	}
	scope, args := pendingReviewScope(q)
	next := len(args) + 1

	var total int
	countQuery := fmt.Sprintf(pendingReviewSelect, "count(*)", scope)
	if err := s.db.DB.QueryRowContext(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count pending review: %w", err)
	}

	query := fmt.Sprintf(pendingReviewSelect+` ORDER BY `+pendingReviewOrder+` LIMIT $%d OFFSET $%d`,
		"b.id, b.item_name, t.locale, COALESCE(i.collection_id, '')", scope, next, next+1)
	rows, err := s.db.DB.QueryContext(ctx, query, append(args, limit, q.Offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list pending review: %w", err)
	}
	defer rows.Close()
	var refs []platstore.PendingReviewRef
	for rows.Next() {
		var r platstore.PendingReviewRef
		if err := rows.Scan(&r.BlockID, &r.ItemName, &r.Locale, &r.CollectionID); err != nil {
			return nil, 0, fmt.Errorf("scan pending review: %w", err)
		}
		refs = append(refs, r)
	}
	return refs, total, rows.Err()
}

func (s *PostgresStore) GetBlockStats(ctx context.Context, projectID, stream string) ([]platstore.BlockStatRow, error) {
	defer observe.StartSpan(ctx, "db.query", "store.GetBlockStats")()

	stream = storeutil.DefaultStream(stream)

	// The blocks of the stream's items, scoped by a join rather than by an
	// IN list of item names, so the items are not read (with their previews)
	// just to be named back to the database. Only legacy rows with a NULL
	// word_count carry their source_json for decoding.
	rows, err := s.db.QueryContext(ctx,
		`SELECT b.id, b.item_name, `+storeutil.PgAsksForTranslation+`,
			CASE WHEN b.word_count IS NULL THEN b.source_json ELSE '' END,
			COALESCE(b.word_count, -1)
		 FROM blocks b
		 JOIN items i ON i.project_id = b.project_id AND i.stream = b.stream AND i.name = b.item_name
		 WHERE b.project_id = $1 AND b.stream = $2
		 ORDER BY b.item_name, b.id`, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("query block stats: %w", err)
	}
	defer rows.Close()

	type pending struct {
		blockID      string
		itemName     string
		translatable bool
		sourceWords  int
	}
	var ordered []pending
	for rows.Next() {
		var blockID, itemName, sourceJSON string
		var translatable bool
		var wordCount int
		if err := rows.Scan(&blockID, &itemName, &translatable, &sourceJSON, &wordCount); err != nil {
			return nil, fmt.Errorf("scan block stat: %w", err)
		}
		if wordCount < 0 {
			wordCount = model.CountWordsInRunsJSON(sourceJSON)
		}
		ordered = append(ordered, pending{
			blockID: blockID, itemName: itemName, translatable: translatable,
			sourceWords: wordCount,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if len(ordered) == 0 {
		return nil, nil
	}
	states, err := loadStreamTargetStates(ctx, s.db.DB, projectID, stream)
	if err != nil {
		return nil, err
	}
	result := make([]platstore.BlockStatRow, 0, len(ordered))
	for _, p := range ordered {
		locales, approved := SplitTargetStates(states[p.blockID])
		result = append(result, platstore.BlockStatRow{
			ItemName:        p.itemName,
			Translatable:    p.translatable,
			SourceWords:     p.sourceWords,
			TargetLocales:   locales,
			ApprovedLocales: approved,
		})
	}
	return result, nil
}

// loadStreamTargetStates reads the locale and status of every translation in
// a stream that somebody or something has written, keyed by block. It answers what LoadBlockTargetStates answers for
// every block of the stream in one scan of the stream's translations, where
// naming the blocks costs a round trip per few thousand of them. A row of a
// block the caller does not hold is never looked up.
func loadStreamTargetStates(ctx context.Context, db Querier, projectID, stream string) (map[string][]TargetLocaleState, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT t.block_id, t.locale, COALESCE(t.target_json->>'status', '') FROM translations t
		 WHERE t.project_id = $1 AND t.stream = $2 AND NOT (`+pgUnwritten+`)`, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("load target states: %w", err)
	}
	defer rows.Close()
	out := map[string][]TargetLocaleState{}
	for rows.Next() {
		var bid, locale, status string
		if err := rows.Scan(&bid, &locale, &status); err != nil {
			return nil, fmt.Errorf("scan target state: %w", err)
		}
		out[bid] = append(out[bid], TargetLocaleState{Locale: locale, Status: model.TargetStatus(status)})
	}
	return out, rows.Err()
}

// CountItemBlocks aggregates each item's blocks and translatable source words
// in SQL.
func (s *PostgresStore) CountItemBlocks(ctx context.Context, projectID, stream string) (map[string]platstore.ItemBlockTotals, error) {
	defer observe.StartSpan(ctx, "db.query", "store.CountItemBlocks")()

	totals, err := s.countItems(ctx, projectID, storeutil.DefaultStream(stream), nil)
	if err != nil {
		return nil, err
	}
	out := make(map[string]platstore.ItemBlockTotals, len(totals))
	for name, t := range totals {
		out[name] = t.ItemBlockTotals
	}
	return out, nil
}

// CountItemTranslations counts each item's translated blocks in SQL. The items
// join is the one of GetBlockStats.
func (s *PostgresStore) CountItemTranslations(ctx context.Context, projectID, stream, locale string) (map[string]int, error) {
	defer observe.StartSpan(ctx, "db.query", "store.CountItemTranslations")()

	rows, err := s.db.QueryContext(ctx,
		`SELECT b.item_name, count(*)
		 FROM blocks b
		 JOIN items i ON i.project_id = b.project_id AND i.stream = b.stream AND i.name = b.item_name
		 JOIN translations t ON t.project_id = b.project_id AND t.stream = b.stream AND t.block_id = b.id
		 WHERE b.project_id = $1 AND b.stream = $2 AND t.locale = $3
			AND `+storeutil.PgAsksForTranslation+` AND NOT (`+pgUnwritten+`)
		 GROUP BY b.item_name`, projectID, storeutil.DefaultStream(stream), locale)
	if err != nil {
		return nil, fmt.Errorf("count item translations: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var name string
		var n int
		if err := rows.Scan(&name, &n); err != nil {
			return nil, fmt.Errorf("scan item translations: %w", err)
		}
		out[name] = n
	}
	return out, rows.Err()
}

// itemCounts are an item's totals, and how many of its blocks are
// translatable.
type itemCounts struct {
	platstore.ItemBlockTotals
	translatable int
}

// countItems counts the blocks and translatable source words of items, and of
// every item of the stream where items is nil. Rows that predate the word_count
// column are counted from their source_json, as GetBlockStats counts them.
func (s *PostgresStore) countItems(ctx context.Context, projectID, stream string, items []string) (map[string]itemCounts, error) {
	args, scope := []any{projectID, stream}, ""
	if items != nil {
		args, scope = append(args, items), ` AND item_name = ANY($3)`
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT item_name, count(*), count(*) FILTER (WHERE `+storeutil.PgAsksForTranslation+`),
			COALESCE(sum(CASE WHEN translatable THEN word_count ELSE 0 END), 0)
		 FROM blocks b WHERE project_id = $1 AND stream = $2`+scope+`
		 GROUP BY item_name`, args...)
	if err != nil {
		return nil, fmt.Errorf("count item blocks: %w", err)
	}
	defer rows.Close()
	out := map[string]itemCounts{}
	for rows.Next() {
		var name string
		var t itemCounts
		if err := rows.Scan(&name, &t.Blocks, &t.translatable, &t.Words); err != nil {
			return nil, fmt.Errorf("scan item blocks: %w", err)
		}
		out[name] = t
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	legacy, err := s.db.QueryContext(ctx,
		`SELECT item_name, source_json FROM blocks
		 WHERE project_id = $1 AND stream = $2 AND translatable AND word_count IS NULL`+scope, args...)
	if err != nil {
		return nil, fmt.Errorf("count legacy item words: %w", err)
	}
	defer legacy.Close()
	for legacy.Next() {
		var name, sourceJSON string
		if err := legacy.Scan(&name, &sourceJSON); err != nil {
			return nil, fmt.Errorf("scan legacy item words: %w", err)
		}
		t := out[name]
		t.Words += model.CountWordsInRunsJSON(sourceJSON)
		out[name] = t
	}
	return out, legacy.Err()
}

// layoutHashColumn reads the layout hash a block b was stored with out of its
// properties (platstore.PropLayoutHash). The column is text, and most blocks
// have no such property, so nothing is parsed for them.
const layoutHashColumn = `CASE WHEN strpos(b.properties, '"` + platstore.PropLayoutHash + `"') > 0
	THEN COALESCE(substring(b.properties from '"` + platstore.PropLayoutHash + `": ?"([0-9a-f]*)"'), '') ELSE '' END`

// ListBlockHashes reads the stream's identity and hash columns in one query,
// with the version each block's file last pushed.
func (s *PostgresStore) ListBlockHashes(ctx context.Context, projectID, stream string) ([]platstore.BlockHashRow, error) {
	return listBlockHashes(ctx, s.db, projectID, storeutil.DefaultStream(stream))
}

func listBlockHashes(ctx context.Context, q Runner, projectID, stream string) ([]platstore.BlockHashRow, error) {
	defer observe.StartSpan(ctx, "db.query", "store.ListBlockHashes")()
	rows, err := q.QueryContext(ctx,
		`SELECT b.item_name, b.id, b.source_id, b.content_hash, b.context_hash, b.source_revision, `+layoutHashColumn+`, b.translatable, b.position, `+pushedColumns+`
		 FROM blocks b`+pushedJoin+` WHERE b.project_id = $1 AND b.stream = $2
		 ORDER BY `+BlockListOrder, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("list block hashes: %w", err)
	}
	defer rows.Close()
	var out []platstore.BlockHashRow
	for rows.Next() {
		var r platstore.BlockHashRow
		var p pushedScan
		if err := rows.Scan(append([]any{&r.ItemName, &r.ID, &r.SourceID, &r.ContentHash, &r.ContextHash, &r.SourceRevision, &r.LayoutHash, &r.Translatable, &r.Position}, p.into()...)...); err != nil {
			return nil, fmt.Errorf("scan block hash: %w", err)
		}
		p.set(&r)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DeleteBlock(ctx context.Context, projectID, stream, blockID string) error {
	stream = storeutil.DefaultStream(stream)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// The decision ledger keys on the block's unit identity (source_id), not its
	// id, so read the scope before the row is gone.
	var itemName, sourceID, itemID string
	err = tx.QueryRowContext(ctx,
		`SELECT item_name, source_id, item_id FROM blocks WHERE project_id=$1 AND stream=$2 AND id=$3`,
		projectID, stream, blockID).Scan(&itemName, &sourceID, &itemID)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("block %s not found in project %s stream %s", blockID, projectID, stream)
	}
	if err != nil {
		return fmt.Errorf("look up block %s: %w", blockID, err)
	}

	if _, err := tx.ExecContext(ctx,
		`DELETE FROM blocks WHERE project_id=$1 AND stream=$2 AND id=$3`,
		projectID, stream, blockID); err != nil {
		return fmt.Errorf("delete block: %w", err)
	}

	// Remove rows for this block only in the selected stream. Other branches
	// may retain rows with the same block ID.
	for _, table := range storeutil.BlockScopedTables() {
		//nolint:gosec // table is a fixed literal from storeutil, never user input
		q := `DELETE FROM ` + table + ` WHERE project_id=$1 AND stream=$2 AND block_id=$3`
		if _, err := tx.ExecContext(ctx, q, projectID, stream, blockID); err != nil {
			return fmt.Errorf("delete %s for block %s: %w", table, blockID, err)
		}
	}
	if sourceID != "" {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM unit_decisions WHERE project_id=$1 AND stream=$2 AND item_id=$3 AND unit=$4`,
			projectID, stream, itemID, sourceID); err != nil {
			return fmt.Errorf("delete the decisions on block %s: %w", blockID, err)
		}
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM edition_writers WHERE project_id=$1 AND stream=$2 AND item_name=$3 AND unit=$4`,
			projectID, stream, itemName, sourceID); err != nil {
			return fmt.Errorf("delete the writers of block %s: %w", blockID, err)
		}
	}

	if err := logChange(ctx, tx, projectID, stream, blockID, "source_removed", "", ""); err != nil {
		return fmt.Errorf("log change for deleted block %s: %w", blockID, err)
	}
	return auditoutbox.Commit(ctx, tx)
}

// ---------------------------------------------------------------------------
// Version management
// ---------------------------------------------------------------------------

func (s *PostgresStore) CreateVersion(ctx context.Context, projectID, stream, label, description string) (*platstore.Version, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	versionID := id.New()
	now := time.Now().UTC()
	// Scope the snapshot to the requested stream so other branches do not
	// contribute content or counts to this version.
	stream = storeutil.DefaultStream(stream)

	var blockCount int
	err = tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM blocks WHERE project_id=$1 AND stream=$2`,
		projectID, stream).Scan(&blockCount)
	if err != nil {
		return nil, fmt.Errorf("count blocks: %w", err)
	}

	_, err = tx.ExecContext(ctx,
		`INSERT INTO versions (id, project_id, label, description, block_count, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		versionID, projectID, label, description, blockCount, now)
	if err != nil {
		return nil, fmt.Errorf("insert version: %w", err)
	}

	_, err = tx.ExecContext(ctx,
		`INSERT INTO version_blocks (version_id, block_id, content_hash)
		 SELECT $1, id, content_hash FROM blocks WHERE project_id=$2 AND stream=$3`,
		versionID, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("snapshot blocks: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit version: %w", err)
	}

	return &platstore.Version{
		ID:          versionID,
		ProjectID:   projectID,
		Label:       label,
		Description: description,
		BlockCount:  blockCount,
		CreatedAt:   now,
	}, nil
}

func (s *PostgresStore) GetVersion(ctx context.Context, versionID string) (*platstore.Version, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, project_id, label, description, block_count, created_at FROM versions WHERE id=$1`,
		versionID)

	var v platstore.Version
	err := row.Scan(&v.ID, &v.ProjectID, &v.Label, &v.Description, &v.BlockCount, &v.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("scan version: %w", err)
	}
	return &v, nil
}

func (s *PostgresStore) ListVersions(ctx context.Context, projectID, stream string) ([]*platstore.Version, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, project_id, label, description, block_count, created_at
		 FROM versions WHERE project_id=$1 ORDER BY created_at DESC`, projectID)
	if err != nil {
		return nil, fmt.Errorf("list versions: %w", err)
	}
	defer rows.Close()

	var result []*platstore.Version
	for rows.Next() {
		var v platstore.Version
		if err := rows.Scan(&v.ID, &v.ProjectID, &v.Label, &v.Description, &v.BlockCount, &v.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan version: %w", err)
		}
		result = append(result, &v)
	}
	return result, rows.Err()
}

func (s *PostgresStore) Diff(ctx context.Context, fromVersionID, toVersionID string) (*platstore.VersionDiff, error) {
	diff := &platstore.VersionDiff{
		FromVersion: fromVersionID,
		ToVersion:   toVersionID,
	}

	fromBlocks, err := queryVersionBlocks(ctx, s.db.DB, fromVersionID)
	if err != nil {
		return nil, fmt.Errorf("query from blocks: %w", err)
	}

	toBlocks, err := queryVersionBlocks(ctx, s.db.DB, toVersionID)
	if err != nil {
		return nil, fmt.Errorf("query to blocks: %w", err)
	}

	for id, toHash := range toBlocks {
		fromHash, existed := fromBlocks[id]
		if !existed {
			diff.Changes = append(diff.Changes, platstore.BlockChange{
				BlockID: id, ChangeType: platstore.ChangeAdded, NewHash: toHash,
			})
		} else if fromHash != toHash {
			diff.Changes = append(diff.Changes, platstore.BlockChange{
				BlockID: id, ChangeType: platstore.ChangeModified, OldHash: fromHash, NewHash: toHash,
			})
		}
	}
	for id, fromHash := range fromBlocks {
		if _, exists := toBlocks[id]; !exists {
			diff.Changes = append(diff.Changes, platstore.BlockChange{
				BlockID: id, ChangeType: platstore.ChangeRemoved, OldHash: fromHash,
			})
		}
	}
	// Changes are listed by block ID, so the same two versions always
	// diff to the same list.
	slices.SortFunc(diff.Changes, func(a, b platstore.BlockChange) int { return cmp.Compare(a.BlockID, b.BlockID) })

	return diff, nil
}

// ---------------------------------------------------------------------------
// Scan helpers (PostgreSQL; time.Time is used directly for TIMESTAMPTZ)
// ---------------------------------------------------------------------------

func scanProject(row scanner) (*platstore.Project, error) {
	var p platstore.Project
	var srcLocale, targetLocales, propsJSON string
	err := row.Scan(&p.ID, &p.Name, &srcLocale, &targetLocales, &p.TargetLanguageMode, &p.DefaultStream, &p.DashboardVisibility, &propsJSON, &p.WorkspaceID,
		&p.ConvergePolicy, &p.ContextKey, &p.Archived, &p.ArchivedAt, &p.CreatedAt, &p.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("scan project: %w", err)
	}
	p.DefaultSourceLanguage = model.LocaleID(srcLocale)
	p.TargetLanguages = storeutil.SplitLocales(targetLocales)
	if p.DashboardVisibility == "" {
		p.DashboardVisibility = "private"
	}
	if err := json.Unmarshal([]byte(propsJSON), &p.Properties); err != nil {
		p.Properties = map[string]string{}
	}
	return &p, nil
}

func scanItemPg(row scanner) (*platstore.Item, error) {
	var item platstore.Item
	var propsJSON string
	err := row.Scan(&item.ID, &item.ProjectID, &item.Name, &item.Format, &item.ItemType,
		&propsJSON, &item.CollectionID, &item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("scan item: %w", err)
	}
	if err := json.Unmarshal([]byte(propsJSON), &item.Properties); err != nil {
		item.Properties = map[string]string{}
	}
	return &item, nil
}

// storedBlockColumns are the columns scanStoredBlockPg reads, in its order.
const storedBlockColumns = `b.id, b.project_id, b.item_name, b.source_id, b.name, b.type, b.mime_type, b.translatable,
			b.content_hash, b.context_hash, b.source_revision, b.source_json, b.properties, b.overlays, b.stored_at, b.updated_at`

func scanStoredBlockPg(row scanner) (*venue.StoredBlock, error) {
	var sb venue.StoredBlock
	// Translations and annotations are hydrated separately by HydrateOverlays
	// after all rows are scanned (see GetBlock and GetBlocks). The block starts
	// with none.
	sb.Block = model.NewRunsBlock("", nil)
	var sourceJSON, propsJSON, overlaysJSON string

	err := row.Scan(
		&sb.Block.ID, &sb.ProjectID, &sb.ItemName, &sb.SourceID, &sb.Block.Name, &sb.Block.Type,
		&sb.Block.MimeType, &sb.Block.Translatable, &sb.ContentHash, &sb.ContextHash, &sb.SourceRevision,
		&sourceJSON, &propsJSON, &overlaysJSON, &sb.StoredAt, &sb.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("scan block: %w", err)
	}

	sb.Block.SetSourceRuns(UnmarshalSourceRuns(sourceJSON))
	if err := json.Unmarshal([]byte(propsJSON), &sb.Block.Properties); err != nil {
		sb.Block.Properties = make(map[string]string)
	}
	// Rehydrate stand-off overlays from the sibling column (symmetric with the
	// MarshalOverlays write above).
	if overlays, err := UnmarshalOverlays([]byte(overlaysJSON)); err == nil {
		sb.Block.Overlays = overlays
	}
	// Lift the folded source-authoring status back onto the block (source-first
	// gate). Symmetric with PropsForStore on the write side.
	platstore.ApplySourceStatusFromProps(sb.Block)
	// The stored source id IS the block's durable unit: a decision, a
	// translation and a history entry are filed under it here. Reading it back
	// onto the block is what makes a pull round-trip the identity rather than
	// hand back a block whose key would be re-derived from its name.
	sb.Block.Key = sb.SourceID
	return &sb, nil
}

// UnmarshalSourceRuns decodes a block row's source_json column. A column that
// does not decode reads as a block with no source content.
func UnmarshalSourceRuns(sourceJSON string) []model.Run {
	var runs []model.Run
	if err := json.Unmarshal([]byte(sourceJSON), &runs); err != nil {
		return nil
	}
	return runs
}

// HydrateOverlays adds the translations (as editions) and annotations of
// the supplied freshly scanned blocks from the kind-specific tables.
// Single round trip per table, not per-block. Safe for empty input. Each row
// is filed onto its block as LoadBlockOverlays scans it, so a hydrate holds
// the blocks and the row it is filing. A hydrate that fails can leave a block
// with part of its rows, and the caller discards the blocks with the error.
func HydrateOverlays(
	ctx context.Context,
	db Querier,
	dialect string,
	projectID, stream string,
	blocks []*venue.StoredBlock,
) error {
	if len(blocks) == 0 {
		return nil
	}
	ids := make([]string, 0, len(blocks))
	byID := make(map[string]*venue.StoredBlock, len(blocks))
	for _, sb := range blocks {
		if sb == nil || sb.Block == nil {
			continue
		}
		ids = append(ids, sb.Block.ID)
		byID[sb.Block.ID] = sb
	}
	translation := func(id string, key model.EditionKey, e model.Edition) {
		sb := byID[id]
		// A row filed under no language names no translation: that key
		// reaches the edition the block was read in, which the block row
		// holds.
		if sb == nil || sb.Block.IsSourceEdition(key) {
			return
		}
		// The decoded runs are filed as they were read, the way a reader
		// files a target, so a large hydrate copies no content.
		sb.Block.SetTargetEdition(key, e)
	}
	annotation := func(id, kind string, ann model.Payload) {
		if sb := byID[id]; sb != nil {
			sb.Block.SetAnno(kind, ann)
		}
	}
	// LoadBlockOverlays reads the ids in chunks (overlayChunk), so a
	// whole-project hydrate (the review loop, an unscoped GetBlocks) at corpus
	// scale stays within the driver's bind-parameter limit.
	if err := LoadBlockOverlays(ctx, db, dialect, projectID, stream, ids, translation, annotation); err != nil {
		return fmt.Errorf("hydrate overlays: %w", err)
	}
	return nil
}

// queryVersionBlocks loads block_id→content_hash map for a version, using defer for cleanup.
func queryVersionBlocks(ctx context.Context, db *sql.DB, versionID string) (map[string]string, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT block_id, content_hash FROM version_blocks WHERE version_id=$1`, versionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	result := map[string]string{}
	for rows.Next() {
		var id, hash string
		if err := rows.Scan(&id, &hash); err != nil {
			return nil, err
		}
		result[id] = hash
	}
	return result, rows.Err()
}

// logChange inserts a single change log entry within a PostgreSQL transaction.
func logChange(ctx context.Context, tx Runner, projectID, stream, blockID, changeType, locale, contentHash string) error {
	stream = storeutil.DefaultStream(stream)
	now := time.Now().UTC()
	var localeVal any
	if locale == "" {
		localeVal = nil
	} else {
		localeVal = locale
	}
	var hashVal any
	if contentHash == "" {
		hashVal = nil
	} else {
		hashVal = contentHash
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO change_log (project_id, stream, block_id, change_type, locale, content_hash, correlation_id, logged_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		projectID, stream, blockID, changeType, localeVal, hashVal, ChangeContextFromContext(ctx).CorrelationID, now)
	return err
}

// ---------------------------------------------------------------------------
// Asset CRUD (Bowrain AD-007)
// ---------------------------------------------------------------------------

func (s *PostgresStore) StoreAsset(ctx context.Context, projectID, stream string, asset *venue.Asset) error {
	stream = storeutil.DefaultStream(stream)
	if asset.ID == "" {
		asset.ID = id.New()
	}
	now := time.Now().UTC()
	asset.ProjectID = projectID
	asset.Stream = stream
	asset.CreatedAt = now
	asset.UpdatedAt = now

	if asset.ProcessingStatus == "" {
		asset.ProcessingStatus = "none"
	}

	propsJSON, err := json.Marshal(asset.Properties)
	if err != nil {
		return fmt.Errorf("marshal asset properties: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var existingID string
	_ = tx.QueryRowContext(ctx,
		`SELECT id FROM assets WHERE project_id=$1 AND blob_key=$2 AND stream=$3`,
		projectID, asset.BlobKey, stream).Scan(&existingID)
	isNew := existingID == ""

	_, err = tx.ExecContext(ctx,
		`INSERT INTO assets (id, project_id, item_name, source_id, blob_key, mime_type, filename,
			size_bytes, alt_text, properties, processing_status, processing_hint, stream, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)
		 ON CONFLICT (project_id, blob_key) WHERE stream = 'main' DO UPDATE SET
			item_name=EXCLUDED.item_name, source_id=EXCLUDED.source_id, mime_type=EXCLUDED.mime_type,
			filename=EXCLUDED.filename, size_bytes=EXCLUDED.size_bytes, alt_text=EXCLUDED.alt_text,
			properties=EXCLUDED.properties, processing_status=EXCLUDED.processing_status,
			processing_hint=EXCLUDED.processing_hint, updated_at=EXCLUDED.updated_at`,
		asset.ID, projectID, asset.ItemName, asset.SourceID, asset.BlobKey, asset.MimeType,
		asset.Filename, asset.SizeBytes, asset.AltText, string(propsJSON),
		asset.ProcessingStatus, asset.ProcessingHint, stream, now, now)
	if err != nil {
		return fmt.Errorf("store asset: %w", err)
	}

	changeType := "asset_modified"
	if isNew {
		changeType = "asset_added"
	}
	assetID := asset.ID
	if existingID != "" {
		assetID = existingID
	}
	if err := logChange(ctx, tx, projectID, stream, assetID, changeType, "", asset.BlobKey); err != nil {
		return fmt.Errorf("log asset change: %w", err)
	}

	return tx.Commit()
}

func (s *PostgresStore) GetAsset(ctx context.Context, projectID, stream, assetID string) (*venue.Asset, error) {
	stream = storeutil.DefaultStream(stream)
	row := s.db.QueryRowContext(ctx,
		`SELECT id, project_id, item_name, source_id, blob_key, mime_type, filename,
			size_bytes, alt_text, properties, processing_status, processing_hint, stream, created_at, updated_at
		 FROM assets WHERE project_id=$1 AND stream=$2 AND id=$3`, projectID, stream, assetID)
	return scanAsset(row)
}

func (s *PostgresStore) ListAssets(ctx context.Context, projectID, stream, itemName string) ([]*venue.Asset, error) {
	stream = storeutil.DefaultStream(stream)
	var rows *sql.Rows
	var err error
	if itemName != "" {
		rows, err = s.db.QueryContext(ctx,
			`SELECT id, project_id, item_name, source_id, blob_key, mime_type, filename,
				size_bytes, alt_text, properties, processing_status, processing_hint, stream, created_at, updated_at
			 FROM assets WHERE project_id=$1 AND stream=$2 AND item_name=$3 ORDER BY filename`, projectID, stream, itemName)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT id, project_id, item_name, source_id, blob_key, mime_type, filename,
				size_bytes, alt_text, properties, processing_status, processing_hint, stream, created_at, updated_at
			 FROM assets WHERE project_id=$1 AND stream=$2 ORDER BY filename`, projectID, stream)
	}
	if err != nil {
		return nil, fmt.Errorf("list assets: %w", err)
	}
	defer rows.Close()

	var result []*venue.Asset
	for rows.Next() {
		a, err := scanAsset(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, a)
	}
	return result, rows.Err()
}

func (s *PostgresStore) DeleteAsset(ctx context.Context, projectID, stream, assetID string) error {
	stream = storeutil.DefaultStream(stream)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`DELETE FROM assets WHERE project_id=$1 AND stream=$2 AND id=$3`, projectID, stream, assetID)
	if err != nil {
		return fmt.Errorf("delete asset: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("asset %q not found: %w", assetID, sql.ErrNoRows)
	}

	if err := logChange(ctx, tx, projectID, stream, assetID, "asset_removed", "", ""); err != nil {
		return fmt.Errorf("log asset removal: %w", err)
	}

	return tx.Commit()
}

type assetScanner interface {
	Scan(dest ...any) error
}

func scanAsset(row assetScanner) (*venue.Asset, error) {
	var a venue.Asset
	var propsJSON string
	err := row.Scan(&a.ID, &a.ProjectID, &a.ItemName, &a.SourceID, &a.BlobKey, &a.MimeType,
		&a.Filename, &a.SizeBytes, &a.AltText, &propsJSON, &a.ProcessingStatus, &a.ProcessingHint,
		&a.Stream, &a.CreatedAt, &a.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("scan asset: %w", err)
	}
	if err := json.Unmarshal([]byte(propsJSON), &a.Properties); err != nil {
		a.Properties = map[string]string{}
	}
	return &a, nil
}

// ---------------------------------------------------------------------------
// Asset Variants (Bowrain AD-007)
// ---------------------------------------------------------------------------

func (s *PostgresStore) StoreAssetVariant(ctx context.Context, projectID string, variant *venue.AssetVariant) error {
	now := time.Now().UTC()
	variant.CreatedAt = now
	variant.UpdatedAt = now

	if variant.Status == "" {
		variant.Status = "pending"
	}

	propsJSON, err := json.Marshal(variant.Properties)
	if err != nil {
		return fmt.Errorf("marshal variant properties: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// The asset must be one of the project's: a variant is stored only
	// beside an asset of the project it is stored for.
	var assetProjectID, assetStream string
	if err := tx.QueryRowContext(ctx,
		`SELECT project_id, stream FROM assets WHERE id=$1 AND project_id=$2`, variant.AssetID, projectID).Scan(&assetProjectID, &assetStream); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("asset %s: %w", variant.AssetID, sql.ErrNoRows)
		}
		return fmt.Errorf("read asset %s: %w", variant.AssetID, err)
	}

	var existingKey string
	_ = tx.QueryRowContext(ctx,
		`SELECT blob_key FROM asset_variants WHERE asset_id=$1 AND locale=$2`,
		variant.AssetID, variant.Locale).Scan(&existingKey)
	isNew := existingKey == ""

	_, err = tx.ExecContext(ctx,
		`INSERT INTO asset_variants (asset_id, locale, blob_key, status, mime_type, size_bytes, properties, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		 ON CONFLICT (asset_id, locale) DO UPDATE SET
			blob_key=EXCLUDED.blob_key, status=EXCLUDED.status, mime_type=EXCLUDED.mime_type,
			size_bytes=EXCLUDED.size_bytes, properties=EXCLUDED.properties, updated_at=EXCLUDED.updated_at`,
		variant.AssetID, variant.Locale, variant.BlobKey, variant.Status, variant.MimeType,
		variant.SizeBytes, string(propsJSON), now, now)
	if err != nil {
		return fmt.Errorf("store asset variant: %w", err)
	}

	changeType := "variant_modified"
	if isNew {
		changeType = "variant_added"
	}
	if variant.Status == "approved" && existingKey != "" {
		changeType = "variant_approved"
	}
	if err := logChange(ctx, tx, assetProjectID, assetStream, variant.AssetID, changeType, variant.Locale, variant.BlobKey); err != nil {
		return fmt.Errorf("log change for asset variant %s/%s: %w", variant.AssetID, variant.Locale, err)
	}

	return tx.Commit()
}

func (s *PostgresStore) GetAssetVariant(ctx context.Context, projectID, assetID, locale string) (*venue.AssetVariant, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT v.asset_id, v.locale, v.blob_key, v.status, v.mime_type, v.size_bytes, v.properties, v.created_at, v.updated_at
		 FROM asset_variants v JOIN assets a ON a.id = v.asset_id
		 WHERE v.asset_id=$1 AND v.locale=$2 AND a.project_id=$3`, assetID, locale, projectID)
	return scanAssetVariant(row)
}

func (s *PostgresStore) WorkspaceHoldsBlob(ctx context.Context, workspaceID, blobKey string) (bool, error) {
	var held bool
	err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (
			SELECT 1 FROM assets a JOIN projects p ON p.id = a.project_id
			 WHERE p.workspace_id = $1 AND a.blob_key = $2
			UNION ALL
			SELECT 1 FROM asset_variants v JOIN assets a ON a.id = v.asset_id
			 JOIN projects p ON p.id = a.project_id
			 WHERE p.workspace_id = $1 AND v.blob_key = $2)`,
		workspaceID, blobKey).Scan(&held)
	if err != nil {
		return false, fmt.Errorf("workspace holds blob: %w", err)
	}
	return held, nil
}

func (s *PostgresStore) ListAssetVariants(ctx context.Context, projectID, assetID string) ([]*venue.AssetVariant, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT v.asset_id, v.locale, v.blob_key, v.status, v.mime_type, v.size_bytes, v.properties, v.created_at, v.updated_at
		 FROM asset_variants v JOIN assets a ON a.id = v.asset_id
		 WHERE v.asset_id=$1 AND a.project_id=$2 ORDER BY v.locale`, assetID, projectID)
	if err != nil {
		return nil, fmt.Errorf("list asset variants: %w", err)
	}
	defer rows.Close()

	var result []*venue.AssetVariant
	for rows.Next() {
		v, err := scanAssetVariant(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}

func scanAssetVariant(row assetScanner) (*venue.AssetVariant, error) {
	var v venue.AssetVariant
	var propsJSON string
	err := row.Scan(&v.AssetID, &v.Locale, &v.BlobKey, &v.Status, &v.MimeType,
		&v.SizeBytes, &propsJSON, &v.CreatedAt, &v.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("scan asset variant: %w", err)
	}
	if err := json.Unmarshal([]byte(propsJSON), &v.Properties); err != nil {
		v.Properties = map[string]string{}
	}
	return &v, nil
}
