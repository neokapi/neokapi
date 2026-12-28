package store

import (
	"context"
	"fmt"
)

// The files of a first import wait in the needs-work set until a person starts
// their translation: one held row for each file, for every language, with the
// reason FirstImportHold and the connector that brought it. A view leaves them
// out of what it derives, and a mark of the whole stream does not release them.
// A person who starts a run releases all of them (ReleaseHeldAndOpenRun). In a
// project that converges on push, a change to the source of one file releases
// that file alone (MarkWork).

// FirstImportHold is the hold reason of a file of a first import.
const FirstImportHold = "first_import"

// manualProject is the SQL for a project, $1, that starts no run by itself.
const manualProject = `EXISTS (SELECT 1 FROM projects WHERE id = $1 AND converge_policy = 'manual')`

// inStream is the SQL for an item that the stream $2 of the project $1 has.
func (s *ConvergenceRunStore) inStream(name string) string {
	return `EXISTS (SELECT 1 FROM items i WHERE i.project_id = $1 AND i.stream = $2 AND i.name = ` + name + s.notRetired() + `)`
}

// notRetired narrows the items i to those that are not retired. SQLite keeps no
// retired item.
func (s *ConvergenceRunStore) notRetired() string {
	if s.pg {
		return ` AND i.retired_at IS NULL`
	}
	return ""
}

// namesFrom is the SQL for the distinct names in a parameter bound by listArg,
// as a table n with the column item.
func (s *ConvergenceRunStore) namesFrom(param string) string {
	if s.pg {
		return `(SELECT DISTINCT unnest(CAST(` + param + ` AS TEXT[])) AS item) n`
	}
	return `(SELECT DISTINCT value AS item FROM json_each(` + param + `)) n`
}

// HoldNewItems records that the items of a first import that the stream does
// not have yet wait for a person. It runs before the import stores them, so no
// view derives one of them in between.
func (s *ConvergenceRunStore) HoldNewItems(ctx context.Context, projectID, stream, connectorID string, items []string) error {
	if len(items) == 0 {
		return nil
	}
	//nolint:gosec // fixed SQL fragments; every value is bound
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO convergence_work (project_id, stream, item, locale, kind, generation, read_generation,
			marked_at, updated_at, state, hold_reason, connector_id)
		 SELECT $1, $2, n.item, '', 'draft', 1, 1, $3, $3, $4, $5, $6 FROM `+s.namesFrom("$7")+`
		 WHERE n.item <> '' AND NOT `+s.inStream("n.item")+`
		 ON CONFLICT (project_id, stream, item, locale) DO UPDATE SET
			state = excluded.state, hold_reason = excluded.hold_reason,
			connector_id = excluded.connector_id, updated_at = excluded.updated_at`,
		projectID, RunStream(stream), workStamp(), WorkHeld, FirstImportHold, connectorID, s.listArg(items))
	if err != nil {
		return fmt.Errorf("hold the new files of an import: %w", err)
	}
	return nil
}

// HoldImported records that the items whose texts a first import changed wait
// for a person, once the import has stored them. It resets their draft
// attempts, as a mark for a changed source does. A file recorded before it was
// stored (HoldNewItems) that the stream still does not have waits no more.
func (s *ConvergenceRunStore) HoldImported(ctx context.Context, projectID, stream, connectorID string, changed []string) error {
	stream = RunStream(stream)
	now := workStamp()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("hold the files of an import: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if len(changed) > 0 {
		names := s.listArg(changed)
		//nolint:gosec // fixed SQL fragments; every value is bound
		if _, err := tx.ExecContext(ctx,
			`UPDATE convergence_work
			 SET source_generation = source_generation + 1, attempts = 0, state = $3, hold_reason = '', updated_at = $4
			 WHERE project_id = $1 AND stream = $2 AND locale <> '' AND item IN (SELECT item FROM `+s.namesFrom("$5")+`)`,
			projectID, stream, WorkNeedsWork, now, names); err != nil {
			return fmt.Errorf("hold the files of an import: reset draft attempts: %w", err)
		}
		//nolint:gosec // fixed SQL fragments; every value is bound
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO convergence_work (project_id, stream, item, locale, kind, generation, read_generation,
				marked_at, updated_at, state, hold_reason, connector_id)
			 SELECT $1, $2, n.item, '', 'draft', 1, 1, $3, $3, $4, $5, $6 FROM `+s.namesFrom("$7")+`
			 WHERE n.item <> ''
			 ON CONFLICT (project_id, stream, item, locale) DO UPDATE SET
				generation = convergence_work.generation + 1,
				source_generation = convergence_work.source_generation + 1, attempts = 0, kind = excluded.kind,
				state = excluded.state, hold_reason = excluded.hold_reason, connector_id = excluded.connector_id,
				marked_at = excluded.marked_at, updated_at = excluded.updated_at`,
			projectID, stream, now, WorkHeld, FirstImportHold, connectorID, names); err != nil {
			return fmt.Errorf("hold the files of an import: %w", err)
		}
	}
	//nolint:gosec // fixed SQL fragments; every value is bound
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM convergence_work
		 WHERE project_id = $1 AND stream = $2 AND state = $3 AND hold_reason = $4 AND connector_id = $5
		   AND NOT `+s.inStream("convergence_work.item"),
		projectID, stream, WorkHeld, FirstImportHold, connectorID); err != nil {
		return fmt.Errorf("hold the files of an import: drop what it did not store: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("hold the files of an import: %w", err)
	}
	return nil
}

// FirstImportItems returns the items of the project's stream that wait for a
// person to start the translation of a first import.
func (s *ConvergenceRunStore) FirstImportItems(ctx context.Context, projectID, stream string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT item FROM convergence_work
		 WHERE project_id = $1 AND stream = $2 AND locale = '' AND state = $3 AND hold_reason = $4`,
		projectID, RunStream(stream), WorkHeld, FirstImportHold)
	if err != nil {
		return nil, fmt.Errorf("files of a first import: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var item string
		if err := rows.Scan(&item); err != nil {
			return nil, fmt.Errorf("files of a first import: %w", err)
		}
		out[item] = true
	}
	return out, rows.Err()
}

// FirstImport is how many files of a first import wait on a stream, for one
// connector.
type FirstImport struct {
	ProjectID   string
	Stream      string
	ConnectorID string
	Files       int
}

// FirstImports returns the first imports that wait in the projects, by
// project, stream and connector. A file that is not stored counts for none.
func (s *ConvergenceRunStore) FirstImports(ctx context.Context, projectIDs []string) ([]FirstImport, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	match := "w.project_id = ANY($1)"
	if !s.pg {
		match = "w.project_id IN (SELECT value FROM json_each($1))"
	}
	//nolint:gosec // fixed SQL fragments; every value is bound
	rows, err := s.db.QueryContext(ctx,
		`SELECT w.project_id, w.stream, w.connector_id, COUNT(*) FROM convergence_work w
		 JOIN items i ON i.project_id = w.project_id AND i.stream = w.stream AND i.name = w.item`+s.notRetired()+`
		 WHERE `+match+` AND w.locale = '' AND w.state = $2 AND w.hold_reason = $3
		 GROUP BY w.project_id, w.stream, w.connector_id
		 ORDER BY w.project_id, w.stream, w.connector_id`,
		s.listArg(projectIDs), WorkHeld, FirstImportHold)
	if err != nil {
		return nil, fmt.Errorf("first imports: %w", err)
	}
	defer rows.Close()
	var out []FirstImport
	for rows.Next() {
		var f FirstImport
		if err := rows.Scan(&f.ProjectID, &f.Stream, &f.ConnectorID, &f.Files); err != nil {
			return nil, fmt.Errorf("first imports: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
