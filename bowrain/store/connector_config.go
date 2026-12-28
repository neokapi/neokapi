package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/neokapi/neokapi/bowrain/crypto"
	"github.com/neokapi/neokapi/bowrain/storage"
	"github.com/neokapi/neokapi/core/id"
)

// ErrConnectorConfigNotFound is returned when no connector config matches the
// requested workspace scope. Handlers map it to HTTP 404; a config belonging to
// another workspace is indistinguishable from a missing one, so one tenant never
// learns another tenant's connector ids.
var ErrConnectorConfigNotFound = errors.New("connector config not found")

// ErrConnectorConfigExists is returned when a new connector config names an id
// the workspace uses already.
var ErrConnectorConfigExists = errors.New("connector config exists")

// secretConfigKeys lists, per connector type, the config keys whose values are
// credentials: they are sealed at rest with crypto.Cipher and never returned to
// a client. Keep in sync with the connector constructors in bowrain/connector
// (wordpress=password, figma=token, hubspot=api_key). A type absent from the map
// has no secret fields; its whole config is stored (and returned) in plaintext.
var secretConfigKeys = map[string][]string{
	"wordpress": {"password"},
	"figma":     {"token"},
	"hubspot":   {"api_key"},
	"forge":     {"token", "webhook_secret"},
}

// ConnectorConfig is a workspace-scoped, persisted connector configuration.
// With it a connector survives a server restart: the ConnectorService holds
// live instances in memory only.
type ConnectorConfig struct {
	ID          string
	WorkspaceID string
	Type        string
	Name        string
	// Config holds the connector's full key/value settings. Get and ListAll
	// return it decrypted, ready to build a connector from. List and Upsert
	// return it redacted, safe for a client: a secret is "", with its key kept
	// to show that it is set, and an address has no user name or password.
	Config map[string]string
	// UnreadableSecrets lists the secrets that are stored but do not open with
	// the server's key, because it was changed or removed. Config has no value
	// for them, and the connector needs them again before it can be used.
	UnreadableSecrets []string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	// LastSyncAt is the timestamp of the last successful fetch or delivery through
	// this connector, recorded server-side (TouchLastSync). Zero when the
	// connector has never synced: the status path reports it as "never synced"
	// instead of the connector's own fabricated wall-clock time.
	LastSyncAt time.Time
	// LastError is the most recent sync failure for this connector, recorded
	// server-side (SetLastError) and cleared by the next successful sync
	// (TouchLastSync). It shows a failed background ingest, such as the initial
	// fetch after a GitHub App bind, on the status path instead of leaving a
	// silently empty project.
	LastError string
	// LastDelivery is how the last delivery of a project's translations through
	// this connector went (SetLastDelivery), or nil before the first.
	LastDelivery *ConnectorLastDelivery
	// ImportedAt is when an import of all content of the connector last
	// completed (SetImported). It is zero before the first one, and again after
	// a change of the repository or of the project (sameContent).
	ImportedAt time.Time
}

// SecretsNeeded is an UnreadableSecretError for a connector that needs its
// secrets again, and nil for any other.
func (c *ConnectorConfig) SecretsNeeded() error {
	if len(c.UnreadableSecrets) == 0 {
		return nil
	}
	return &UnreadableSecretError{Fields: c.UnreadableSecrets}
}

// ConnectorLastDelivery is how a delivery of a project's translations to a
// repository went. It holds counts and the paths of the project's own files,
// and no text of a document.
type ConnectorLastDelivery struct {
	// ProjectID is the project the translations are of. A connector can be
	// bound to another one afterwards, whose members then see nothing of it.
	ProjectID string    `json:"project_id"`
	At        time.Time `json:"at"`
	// Outcome is what the delivery did to the repository, one of the publish
	// outcomes of core/connector, or DeliveryFailed.
	Outcome string `json:"outcome"`
	// Files is how many files the delivery added or changed.
	Files int `json:"files"`
	// LeftOut is how many files were not written, or not with every
	// translation, and LeftOutPaths names the first of them.
	LeftOut      int      `json:"left_out"`
	LeftOutPaths []string `json:"left_out_paths"`
}

// ConnectorConfigStore persists connector configurations, sealing secret fields
// at rest. A single store serves both PostgreSQL and SQLite: SQLite-compatible
// `$N` placeholders and TEXT timestamps (RFC3339 UTC) scan identically on both
// drivers, and the config is stored as a TEXT JSON blob (as collections do), so
// no dialect-specific JSON handling is needed. Every method takes a workspace
// scope, so one tenant can never read, mutate, or delete another tenant's rows,
// except ListAll, the boot-time rehydration read that spans all workspaces.
type ConnectorConfigStore struct {
	db     *sql.DB
	cipher *crypto.Cipher // seals secret config values at rest; nil = plaintext (dev/no key)
}

// NewConnectorConfigStore wraps a *sql.DB whose schema already carries the
// connector_configs table (created by the store baseline migrations). A nil
// cipher stores secret values as plaintext (pass-through), matching the
// provider-config behavior.
func NewConnectorConfigStore(db *sql.DB, cipher *crypto.Cipher) *ConnectorConfigStore {
	return &ConnectorConfigStore{db: db, cipher: cipher}
}

// Create saves a new connector config and returns it redacted. An id the
// workspace uses already is refused with ErrConnectorConfigExists.
func (s *ConnectorConfigStore) Create(ctx context.Context, cfg *ConnectorConfig) (ConnectorConfig, error) {
	if cfg.WorkspaceID == "" || cfg.ID == "" || cfg.Type == "" {
		return ConnectorConfig{}, errors.New("connector config: workspace_id, id and type required")
	}
	config, err := s.seal(cfg.Type, maps.Clone(cfg.Config), nil)
	if err != nil {
		return ConnectorConfig{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO connector_configs (id, workspace_id, type, name, config, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $6)
		 ON CONFLICT (workspace_id, id) DO NOTHING`,
		cfg.ID, cfg.WorkspaceID, cfg.Type, cfg.Name, config, now)
	if err != nil {
		return ConnectorConfig{}, fmt.Errorf("create connector config: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return ConnectorConfig{}, fmt.Errorf("create connector config: %w", err)
	} else if n == 0 {
		return ConnectorConfig{}, ErrConnectorConfigExists
	}
	return s.Get(ctx, cfg.WorkspaceID, cfg.ID, WithRedactedSecrets())
}

// seal is config as it is stored, with every secret sealed. kept names the
// secrets taken from the stored config. One of them that was saved before the
// server had a key is sealed now. It changes config.
func (s *ConnectorConfigStore) seal(connectorType string, config map[string]string, kept map[string]bool) (string, error) {
	for _, k := range secretConfigKeys[connectorType] {
		v := config[k]
		if v == "" || kept[k] && crypto.Sealed(v) {
			continue
		}
		var err error
		if config[k], err = s.cipher.Seal(v); err != nil {
			return "", fmt.Errorf("seal connector secret %q: %w", k, err)
		}
	}
	stored, err := json.Marshal(config)
	if err != nil {
		return "", fmt.Errorf("marshal connector config: %w", err)
	}
	return string(stored), nil
}

// Upsert creates or updates a connector config, keyed by (workspace_id, id),
// and returns it redacted. Secret values are sealed.
//
// A secret left blank or out keeps the stored one, so a rename or a new path
// does not wipe it. The stored secret stays with the server it was given for: a
// config that goes to another scheme, host or port, or is of another type, is
// refused with a SecretNeededError until the secret is given again. An address
// that comes back as it was shown, without its user name and password, keeps
// the stored one.
func (s *ConnectorConfigStore) Upsert(ctx context.Context, cfg *ConnectorConfig) (ConnectorConfig, error) {
	if cfg.WorkspaceID == "" {
		return ConnectorConfig{}, errors.New("connector config: workspace_id required")
	}
	if cfg.Type == "" {
		return ConnectorConfig{}, errors.New("connector config: type required")
	}
	if cfg.ID == "" {
		cfg.ID = id.New()
	}

	// Load the existing stored config (secret values still sealed) so a blank
	// secret in the new config preserves the previously stored credential. A
	// nil error means the row exists (drives INSERT vs UPDATE below).
	existingSealed, existingType, rawErr := s.rawConfig(ctx, cfg.WorkspaceID, cfg.ID)
	rowExists := rawErr == nil
	if rawErr != nil && !errors.Is(rawErr, ErrConnectorConfigNotFound) {
		return ConnectorConfig{}, rawErr
	}

	toStore, kept, err := joinStored(cfg, existingSealed, existingType)
	if err != nil {
		return ConnectorConfig{}, err
	}
	configJSON, err := s.seal(cfg.Type, toStore, kept)
	if err != nil {
		return ConnectorConfig{}, err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	// UPSERT via explicit INSERT-vs-UPDATE keeps the SQL dialect-neutral (no
	// ON CONFLICT / RETURNING differences between PostgreSQL and SQLite).
	if rowExists {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE connector_configs SET type=$1, name=$2, config=$3, updated_at=$4,
			        imported_at = CASE WHEN $5 THEN imported_at ELSE '' END
			 WHERE workspace_id=$6 AND id=$7`,
			cfg.Type, cfg.Name, configJSON, now, sameContent(existingSealed, toStore), cfg.WorkspaceID, cfg.ID); err != nil {
			return ConnectorConfig{}, fmt.Errorf("update connector config: %w", err)
		}
	} else {
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO connector_configs (id, workspace_id, type, name, config, created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $6)`,
			cfg.ID, cfg.WorkspaceID, cfg.Type, cfg.Name, configJSON, now); err != nil {
			return ConnectorConfig{}, fmt.Errorf("insert connector config: %w", err)
		}
	}

	return s.Get(ctx, cfg.WorkspaceID, cfg.ID, WithRedactedSecrets())
}

// Resolve is the config Upsert would save for cfg, with its secrets in plain
// text. It saves nothing, so a caller can build the connector before it saves.
// A secret that cfg leaves blank and that does not open with the server's key
// is an UnreadableSecretError.
func (s *ConnectorConfigStore) Resolve(ctx context.Context, cfg *ConnectorConfig) (map[string]string, error) {
	stored, storedType, err := s.rawConfig(ctx, cfg.WorkspaceID, cfg.ID)
	if err != nil && !errors.Is(err, ErrConnectorConfigNotFound) {
		return nil, err
	}
	config, kept, err := joinStored(cfg, stored, storedType)
	if err != nil {
		return nil, err
	}
	// Only a stored secret is sealed. One that cfg gives is plain text, whatever
	// it looks like.
	sealed := slices.DeleteFunc(slices.Clone(secretConfigKeys[cfg.Type]), func(k string) bool { return !kept[k] })
	if unreadable := s.open(sealed, config); len(unreadable) > 0 {
		return nil, &UnreadableSecretError{Fields: unreadable}
	}
	return config, nil
}

// open replaces the secrets of config that keys names with their plain text.
// One that does not open becomes blank. It returns the names of those the
// connector needs: one that acts as the GitHub App uses no secret of its own.
func (s *ConnectorConfigStore) open(keys []string, config map[string]string) (unreadable []string) {
	for _, k := range keys {
		sealed, ok := config[k]
		if !ok {
			continue
		}
		opened, err := s.cipher.Open(sealed)
		if err != nil && config["auth"] != "app" {
			unreadable = append(unreadable, k)
		}
		config[k] = opened
	}
	return unreadable
}

// joinStored is the config to save for cfg, given what is stored under its id:
// cfg's own values, with the stored one for each secret it leaves blank or out
// and for each address it sends back as it was shown. kept names the secrets
// taken from stored.
func joinStored(cfg *ConnectorConfig, stored map[string]string, storedType string) (config map[string]string, kept map[string]bool, err error) {
	config = maps.Clone(cfg.Config)
	if config == nil {
		config = map[string]string{}
	}
	for _, k := range addressConfigKeys {
		if prev := stored[k]; prev != "" && config[k] == publicAddress(prev) {
			config[k] = prev
		}
	}

	stays := cfg.Type == storedType && sameServer(config, stored)
	kept = map[string]bool{}
	var needed []string
	for _, k := range secretConfigKeys[cfg.Type] {
		if config[k] != "" {
			continue
		}
		delete(config, k)
		switch {
		case stored[k] == "":
		case stays:
			config[k], kept[k] = stored[k], true
		default:
			needed = append(needed, k)
		}
	}
	// A connector that acts as the GitHub App uses no secret of its own.
	if len(needed) > 0 && config["auth"] != "app" {
		return nil, nil, &SecretNeededError{Fields: needed}
	}
	return config, kept, nil
}

// getOptions controls how a read projects secret config values.
type getOptions struct{ redact bool }

// GetOption configures Get.
type GetOption func(*getOptions)

// WithRedactedSecrets makes Get blank secret values instead of decrypting them,
// yielding a config safe to return to a client.
func WithRedactedSecrets() GetOption { return func(o *getOptions) { o.redact = true } }

// Get returns one connector config, scoped to the workspace. By default secret
// values are decrypted (ready to re-instantiate a connector); pass
// WithRedactedSecrets to blank them instead. Returns ErrConnectorConfigNotFound
// when the id does not belong to this workspace, and an UnreadableSecretError
// when a secret to decrypt does not open.
func (s *ConnectorConfigStore) Get(ctx context.Context, workspaceID, configID string, opts ...GetOption) (ConnectorConfig, error) {
	var o getOptions
	for _, fn := range opts {
		fn(&o)
	}
	row := s.db.QueryRowContext(ctx,
		`SELECT id, workspace_id, type, name, config, created_at, updated_at, last_sync_at, last_error, last_delivery, imported_at
		 FROM connector_configs WHERE workspace_id=$1 AND id=$2`, workspaceID, configID)
	cfg, err := s.scan(row, o.redact)
	if err == nil && !o.redact {
		err = cfg.SecretsNeeded()
	}
	if err != nil {
		return ConnectorConfig{}, err
	}
	return cfg, nil
}

// List returns all connector configs for a workspace with secret values
// REDACTED, the read that backs the connectors listing. Never returns secrets.
func (s *ConnectorConfigStore) List(ctx context.Context, workspaceID string) ([]ConnectorConfig, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_id, type, name, config, created_at, updated_at, last_sync_at, last_error, last_delivery, imported_at
		 FROM connector_configs WHERE workspace_id=$1 ORDER BY name, id`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("list connector configs: %w", err)
	}
	return s.scanRows(rows, true)
}

// ListAll returns every persisted connector config across all workspaces with
// secret values DECRYPTED. The server reads it to build each connector at boot
// and to find the ones a webhook or a delivery is for; it is never exposed to a
// client. A connector whose secret does not open is among them, with that secret
// blank and listed in UnreadableSecrets, so that it holds up no other.
func (s *ConnectorConfigStore) ListAll(ctx context.Context) ([]ConnectorConfig, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, workspace_id, type, name, config, created_at, updated_at, last_sync_at, last_error, last_delivery, imported_at
		 FROM connector_configs ORDER BY workspace_id, id`)
	if err != nil {
		return nil, fmt.Errorf("list all connector configs: %w", err)
	}
	return s.scanRows(rows, false)
}

// TouchLastSync stamps a connector's last successful sync time, scoped to the
// workspace, and clears any recorded last error, which a successful sync
// supersedes. Called after a successful fetch or delivery so the status
// path can report a real timestamp instead of the connector's fabricated
// wall-clock time. A no-op (nil) when nothing matched: a missing row is not
// worth failing a sync.
func (s *ConnectorConfigStore) TouchLastSync(ctx context.Context, workspaceID, configID string, t time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE connector_configs SET last_sync_at=$1, last_error='' WHERE workspace_id=$2 AND id=$3`,
		t.UTC().Format(time.RFC3339), workspaceID, configID)
	if err != nil {
		return fmt.Errorf("touch connector last_sync_at: %w", err)
	}
	return nil
}

// SetImported is TouchLastSync for an import of all content of the connector.
func (s *ConnectorConfigStore) SetImported(ctx context.Context, workspaceID, configID string, t time.Time) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE connector_configs SET last_sync_at=$1, imported_at=$1, last_error='' WHERE workspace_id=$2 AND id=$3`,
		t.UTC().Format(time.RFC3339), workspaceID, configID)
	if err != nil {
		return fmt.Errorf("set connector imported_at: %w", err)
	}
	return nil
}

// sameContent reports whether two configs of a connector bring the same content
// to the same project.
func sameContent(a, b map[string]string) bool {
	return a["project_id"] == b["project_id"] && publicAddress(a["repo"]) == publicAddress(b["repo"])
}

// SetLastError records a sync failure on a connector, scoped to the workspace.
// The status endpoint appends it to the connector's reported errors, so a
// background ingest that fails (a webhook re-ingest, the first fetch after a
// GitHub App bind) is observable rather than leaving a silently empty project.
// Cleared by the next successful sync (TouchLastSync). Like TouchLastSync, a
// no-op (nil) when nothing matched.
func (s *ConnectorConfigStore) SetLastError(ctx context.Context, workspaceID, configID, msg string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE connector_configs SET last_error=$1 WHERE workspace_id=$2 AND id=$3`,
		msg, workspaceID, configID)
	if err != nil {
		return fmt.Errorf("set connector last_error: %w", err)
	}
	return nil
}

// SetLastDelivery records how a delivery of a project's translations went,
// scoped to the workspace. It replaces what the delivery before it recorded.
// Like TouchLastSync, a no-op (nil) when nothing matched.
func (s *ConnectorConfigStore) SetLastDelivery(ctx context.Context, workspaceID, configID string, d ConnectorLastDelivery) error {
	recorded, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("marshal connector last_delivery: %w", err)
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE connector_configs SET last_delivery=$1 WHERE workspace_id=$2 AND id=$3`,
		string(recorded), workspaceID, configID)
	if err != nil {
		return fmt.Errorf("set connector last_delivery: %w", err)
	}
	return nil
}

// Delete removes a connector config scoped to the workspace. Returns
// ErrConnectorConfigNotFound when nothing matched (missing or cross-tenant).
func (s *ConnectorConfigStore) Delete(ctx context.Context, workspaceID, configID string) error {
	res, err := s.db.ExecContext(ctx,
		`DELETE FROM connector_configs WHERE workspace_id=$1 AND id=$2`, workspaceID, configID)
	if err != nil {
		return fmt.Errorf("delete connector config: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrConnectorConfigNotFound
	}
	return nil
}

// rawConfig loads the stored config map with secret values left AS STORED
// (sealed). Used by Upsert to preserve blank secrets without decrypting them.
func (s *ConnectorConfigStore) rawConfig(ctx context.Context, workspaceID, configID string) (map[string]string, string, error) {
	var configJSON, connType string
	err := s.db.QueryRowContext(ctx,
		`SELECT config, type FROM connector_configs WHERE workspace_id=$1 AND id=$2`,
		workspaceID, configID).Scan(&configJSON, &connType)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", ErrConnectorConfigNotFound
	}
	if err != nil {
		return nil, "", fmt.Errorf("load connector config: %w", err)
	}
	m := map[string]string{}
	if err := json.Unmarshal([]byte(configJSON), &m); err != nil {
		return nil, "", fmt.Errorf("unmarshal connector config: %w", err)
	}
	return m, connType, nil
}

// scanRows scans a result set of connector-config rows.
func (s *ConnectorConfigStore) scanRows(rows *sql.Rows, redact bool) ([]ConnectorConfig, error) {
	defer rows.Close()
	out := make([]ConnectorConfig, 0)
	for rows.Next() {
		cfg, err := s.scan(rows, redact)
		if err != nil {
			return nil, err
		}
		out = append(out, cfg)
	}
	return out, rows.Err()
}

// scan reads one row and projects its config either redacted (secrets blanked)
// or decrypted (secrets in plaintext), per redact. A secret that does not open is
// blank and listed in UnreadableSecrets either way.
func (s *ConnectorConfigStore) scan(sc storage.Scanner, redact bool) (ConnectorConfig, error) {
	var cfg ConnectorConfig
	var configJSON, createdStr, updatedStr, lastSyncStr, lastDelivery, importedStr string
	err := sc.Scan(&cfg.ID, &cfg.WorkspaceID, &cfg.Type, &cfg.Name, &configJSON, &createdStr, &updatedStr, &lastSyncStr, &cfg.LastError, &lastDelivery, &importedStr)
	if errors.Is(err, sql.ErrNoRows) {
		return ConnectorConfig{}, ErrConnectorConfigNotFound
	}
	if err != nil {
		return ConnectorConfig{}, fmt.Errorf("scan connector config: %w", err)
	}
	// A timestamp that will not parse is a corrupt row, not an old one, and
	// silently becoming the zero time makes a connector look as though it were
	// created at the start of the epoch and had never synced, which is exactly
	// what the sync scheduler reads these for.
	var perr error
	if cfg.CreatedAt, perr = time.Parse(time.RFC3339, createdStr); perr != nil {
		return ConnectorConfig{}, fmt.Errorf("connector config %s: parse created_at: %w", cfg.ID, perr)
	}
	if cfg.UpdatedAt, perr = time.Parse(time.RFC3339, updatedStr); perr != nil {
		return ConnectorConfig{}, fmt.Errorf("connector config %s: parse updated_at: %w", cfg.ID, perr)
	}
	// last_sync_at is "" until the first successful sync; leave the zero value.
	if lastSyncStr != "" {
		if cfg.LastSyncAt, perr = time.Parse(time.RFC3339, lastSyncStr); perr != nil {
			return ConnectorConfig{}, fmt.Errorf("connector config %s: parse last_sync_at: %w", cfg.ID, perr)
		}
	}
	if importedStr != "" {
		if cfg.ImportedAt, perr = time.Parse(time.RFC3339, importedStr); perr != nil {
			return ConnectorConfig{}, fmt.Errorf("connector config %s: parse imported_at: %w", cfg.ID, perr)
		}
	}
	if lastDelivery != "" {
		if err := json.Unmarshal([]byte(lastDelivery), &cfg.LastDelivery); err != nil {
			return ConnectorConfig{}, fmt.Errorf("connector config %s: unmarshal last_delivery: %w", cfg.ID, err)
		}
	}

	if err := json.Unmarshal([]byte(configJSON), &cfg.Config); err != nil {
		return ConnectorConfig{}, fmt.Errorf("unmarshal connector config: %w", err)
	}
	if cfg.Config == nil {
		cfg.Config = map[string]string{}
	}
	cfg.UnreadableSecrets = s.open(secretConfigKeys[cfg.Type], cfg.Config)
	if redact {
		for _, k := range secretConfigKeys[cfg.Type] {
			if _, ok := cfg.Config[k]; ok {
				cfg.Config[k] = "" // key kept, value hidden
			}
		}
		for _, k := range addressConfigKeys {
			if v, ok := cfg.Config[k]; ok {
				cfg.Config[k] = publicAddress(v)
			}
		}
	}
	return cfg, nil
}
