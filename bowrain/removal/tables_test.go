package removal

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
)

// schema is what the migrations build: the columns of each table, and the tables
// whose rows a foreign key deletes with a row of another one.
type schema struct {
	columns map[string][]string
	goesBy  map[string][]string
}

var (
	columnLine  = regexp.MustCompile(`^([a-z0-9_]+)\.([a-z0-9_]+) `)
	cascadeLine = regexp.MustCompile(`^([a-z0-9_]+) \S+ FOREIGN KEY \([^)]*\) REFERENCES ([a-z0-9_]+)\([^)]*\).* ON DELETE CASCADE`)
)

// readSchema reads the schema that package migrations keeps a copy of. Its own
// test compares the copy with what the migrations build.
func readSchema(t *testing.T) schema {
	t.Helper()
	raw, err := os.ReadFile("../migrations/testdata/schema.golden")
	require.NoError(t, err)
	s := schema{columns: map[string][]string{}, goesBy: map[string][]string{}}
	for line := range strings.Lines(string(raw)) {
		if m := columnLine.FindStringSubmatch(line); m != nil {
			// The bookkeeping of the migrations, and the statistics of PostgreSQL.
			if strings.HasSuffix(m[1], "_schema_migrations") || strings.HasPrefix(m[1], "pg_stat_") {
				continue
			}
			s.columns[m[1]] = append(s.columns[m[1]], m[2])
		} else if m := cascadeLine.FindStringSubmatch(line); m != nil {
			s.goesBy[m[1]] = append(s.goesBy[m[1]], m[2])
		}
	}
	require.NotEmpty(t, s.columns)
	require.NotEmpty(t, s.goesBy)
	return s
}

var createTable = regexp.MustCompile(`(?i)CREATE TABLE IF NOT EXISTS ([a-z0-9_]+)`)

// A store can create tables of its own, which the copy of the schema is without.
// tables has those too.
func TestTablesOutsideTheMigrations(t *testing.T) {
	s := readSchema(t)
	own := map[string]bool{}
	require.NoError(t, filepath.WalkDir("..", func(path string, entry fs.DirEntry, err error) error {
		name := filepath.Base(path)
		if err != nil || entry.IsDir() || filepath.Ext(name) != ".go" ||
			strings.HasSuffix(name, "_test.go") || strings.Contains(name, "migrations") {
			if err == nil && entry.IsDir() && name == "node_modules" {
				return filepath.SkipDir
			}
			return err
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range createTable.FindAllStringSubmatch(string(source), -1) {
			if _, migrated := s.columns[m[1]]; !migrated {
				own[m[1]] = true
			}
		}
		return nil
	}))
	require.Contains(t, own, "graph_nodes")
	for name := range own {
		assert.True(t, slices.Contains(Tables(), name) || kept[name] != "",
			"a deleted workspace leaves its rows in %s. Add the table to tables, or to kept with the reason", name)
	}
}

// deletedBy adds every table that a foreign key deletes with a row of these.
func (s schema) deletedBy(tables ...string) map[string]bool {
	gone := map[string]bool{}
	for _, name := range tables {
		gone[name] = true
	}
	for more := true; more; {
		more = false
		for name, parents := range s.goesBy {
			if !gone[name] && slices.ContainsFunc(parents, func(p string) bool { return gone[p] }) {
				gone[name], more = true, true
			}
		}
	}
	return gone
}

// A new table is a decision: either a deleted workspace empties it (tables), or it
// stays, with the reason (kept).
func TestEveryTableIsAccountedFor(t *testing.T) {
	s := readSchema(t)
	gone := s.deletedBy(append(Tables(), "workspaces", "projects")...)
	for _, name := range slices.Sorted(maps.Keys(s.columns)) {
		reason, stays := kept[name]
		switch {
		case stays && gone[name]:
			t.Errorf("%s is deleted with a workspace, and kept has it too", name)
		case !stays && !gone[name]:
			t.Errorf("a deleted workspace leaves its rows in %s. Add the table to tables, or to kept with the reason", name)
		case stays:
			assert.NotEmpty(t, reason, name)
		}
	}
}

// keyed are the tables that have the key of a workspace in the column for its id or
// its address, because their stores ask package storekey. Every other table has the
// id, and a job has the address that the workspace had then beside it.
var keyed = map[string]bool{
	"activities": true, "activity_rollup_events": true, "ai_quota_reservations": true, "ai_quotas": true, "ai_usage": true,
	"digest_settings": true, "digest_state": true, "memory_entry_decisions": true,
	"notification_preferences": true, "tb_concepts": true, "tb_imports": true, "tb_revision": true,
	"tm_entries": true, "tm_import_sessions": true,
}

// A table is emptied by the workspace of its rows when it has that column, and by
// their project when it has only that. An address finds only a row without an id.
func TestATableIsEmptiedByItsOwnColumns(t *testing.T) {
	s := readSchema(t)
	listed := map[string]bool{}
	for _, tab := range tables {
		assert.False(t, listed[tab.name], "%s is listed twice", tab.name)
		listed[tab.name] = true
		if tab.where == inGraph {
			continue
		}
		columns := s.columns[tab.name]
		require.NotEmpty(t, columns, "%s is not in the schema", tab.name)
		hasID, hasAddress := slices.Contains(columns, "workspace_id"), slices.Contains(columns, "workspace_slug")
		switch {
		case hasAddress && keyed[tab.name]:
			assert.Contains(t, tab.where, byQuotaKey, tab.name)
		case keyed[tab.name]:
			assert.Contains(t, tab.where, byKey, tab.name)
		case hasID:
			assert.Contains(t, tab.where, byID, tab.name)
		case slices.Contains(columns, "project_id"):
			assert.Contains(t, tab.where, ofProject, tab.name)
		}
		if !keyed[tab.name] {
			assert.NotContains(t, tab.where, "{keys}", tab.name)
			assert.NotContains(t, strings.ReplaceAll(tab.where, byAddress, ""), "workspace_slug", tab.name)
		}
	}
	for name := range keyed {
		assert.True(t, listed[name], name)
	}
}

func TestBind(t *testing.T) {
	d := &auth.WorkspaceDeletion{WorkspaceID: "W1", StoreKey: "fernwell", ProjectIDs: []string{"p1"}}

	where, args, err := bind(ofProject+` OR `+byKey+` OR chain_key = ANY({projects})`, d)

	require.NoError(t, err)
	const projects = `ARRAY(SELECT h.id FROM unnest($1::text[]) AS h(id) WHERE NOT EXISTS (SELECT 1 FROM projects p WHERE p.id = h.id AND p.workspace_id <> $2))`
	assert.Equal(t, `project_id = ANY(`+projects+`) OR workspace_id = ANY($3) OR chain_key = ANY(`+projects+`)`, where)
	assert.Equal(t, []any{[]string{"p1"}, "W1", []string{"fernwell", "W1"}}, args)
	assert.Panics(t, func() { _, _, _ = bind(`a = {other}`, d) })
}

// An empty value is in the rows that belong to no workspace or to no project.
func TestBindRejectsAnEmptyValue(t *testing.T) {
	for name, d := range map[string]auth.WorkspaceDeletion{
		"id":      {StoreKey: "fernwell"},
		"key":     {WorkspaceID: "W1"},
		"project": {WorkspaceID: "W1", StoreKey: "fernwell", ProjectIDs: []string{"p1", ""}},
		"address": {WorkspaceID: "W1", StoreKey: "fernwell", Addresses: []auth.AddressStay{{}}},
	} {
		_, _, err := bind(byID, &d)
		assert.Error(t, err, name)
	}
}

func TestWaitAfter(t *testing.T) {
	for failed, want := range map[int]string{0: "1m0s", 1: "2m0s", 5: "32m0s", 6: "1h0m0s", 60: "1h0m0s"} {
		assert.Equal(t, want, waitAfter(failed).String(), "after %d", failed)
	}
}
