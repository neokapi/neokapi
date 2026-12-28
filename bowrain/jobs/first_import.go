package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// DataFirstImport is the key that is "true" in the event of a first import that
// stored files. The files wait for a person to start their translation, so the
// event starts no run.
const DataFirstImport = "first_import"

// FirstImportStore records the files of a first import that wait for a person.
// *bstore.ConvergenceRunStore implements it.
type FirstImportStore interface {
	HoldNewItems(ctx context.Context, projectID, stream, connectorID string, items []string) error
	HoldImported(ctx context.Context, projectID, stream, connectorID string, changed []string) error
}

// ConnectorConfigReader reads a persisted connector config.
type ConnectorConfigReader interface {
	Get(ctx context.Context, workspaceID, configID string, opts ...bstore.GetOption) (bstore.ConnectorConfig, error)
}

// HoldFirstImport is what a fetch calls before and after it stores content
// (service.ConnectorService.SetStoring). The files of the first import from a
// connected repository wait until a person starts their translation. The new
// ones are recorded before they are stored, so no run finds them in between,
// and also not when the process stops halfway. A fetch whose files cannot be
// recorded stores nothing.
func HoldFirstImport(configs ConnectorConfigReader, work FirstImportStore) service.StoringFunc {
	return func(ctx context.Context, f service.Storing) (service.StoredFunc, error) {
		cfg, err := configs.Get(ctx, f.WorkspaceID, f.ConnectorID, bstore.WithRedactedSecrets())
		if errors.Is(err, bstore.ErrConnectorConfigNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read the connector of an import: %w", err)
		}
		if cfg.Type != "forge" || !cfg.ImportedAt.IsZero() {
			return nil, nil
		}
		if err := work.HoldNewItems(ctx, f.ProjectID, f.Stream, f.ConnectorID, f.Items); err != nil {
			return nil, err
		}
		return func(ctx context.Context, changed []string) error {
			// A fetch that was stopped has stored these files too.
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), leaveOutTimeout)
			defer cancel()
			if err := work.HoldImported(ctx, f.ProjectID, f.Stream, f.ConnectorID, changed); err != nil {
				return err
			}
			slog.InfoContext(ctx, "first import: its files wait until a person starts the translation",
				"project", f.ProjectID, "connector", f.ConnectorID, "files", len(changed))
			return nil
		}, nil
	}
}
