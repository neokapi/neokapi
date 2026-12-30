package fileuse

import (
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/bowrain/store"
)

// use is a column of the database that keeps the keys of files.
type use struct {
	// column is the table and the column.
	column string
	// kind is what the files are, for the report.
	kind string
	// rows is a query for those of the keys $1 that a row of the column uses.
	rows string
	// shared marks files that something else can use too, because a file is stored once
	// for everybody who has the same content. DeleteUnused looks for these uses.
	shared bool
}

// uses is every column that keeps the key of a file. A new column goes here, and with it
// into the look before a deletion (shared) and into the report. TestEveryStoredFileHasAUse
// and TestEveryKeyColumnIsAUse fail when one is missing.
//
// A row counts while its workspace exists, or while its project is one that nobody has
// claimed. The rest is being deleted.
var uses = []use{
	{
		column: "assets.blob_key", kind: "picture", shared: true,
		rows: `SELECT a.blob_key FROM assets a JOIN projects p ON p.id = a.project_id
			WHERE a.blob_key = ANY($1) AND ` + projectInUse,
	},
	{
		column: "asset_variants.blob_key", kind: "picture for a language", shared: true,
		rows: `SELECT v.blob_key FROM asset_variants v JOIN assets a ON a.id = v.asset_id JOIN projects p ON p.id = a.project_id
			WHERE v.blob_key = ANY($1) AND ` + projectInUse,
	},
	{
		column: "context_scan_jobs.request", kind: "upload for a scan", shared: true,
		rows: `SELECT file.key FROM context_scan_jobs j
			JOIN workspaces w ON w.id = j.workspace_id OR (j.workspace_id = '' AND w.slug = j.workspace_slug)
			CROSS JOIN LATERAL jsonb_array_elements_text(
				CASE WHEN jsonb_typeof(j.request->'upload_keys') = 'array' THEN j.request->'upload_keys' ELSE '[]' END) AS file(key)
			WHERE file.key = ANY($1)`,
	},
	// The manifest of a push has the ID of its project in it, so nothing else has the same
	// content. A push that failed is never tried again.
	{
		column: "translation_jobs.model", kind: "push",
		rows: `SELECT model FROM translation_jobs
			WHERE model = ANY($1) AND item_name = '` + store.SyncPushItemName + `' AND status NOT IN ('completed', 'failed')`,
	},
	// The worker is about to delete these files, or to find that something uses them.
	{
		column: "project_deletions.file_keys", kind: "file of a deleted project",
		rows: `SELECT file.key FROM project_deletions d CROSS JOIN LATERAL unnest(d.file_keys) AS file(key)
			WHERE file.key = ANY($1)`,
	},
}

const projectInUse = `(p.workspace_id = '' OR EXISTS (SELECT 1 FROM workspaces w WHERE w.id = p.workspace_id))`

// shared is the uses of files that something else can use too.
func shared() []use {
	var list []use
	for _, u := range uses {
		if u.shared {
			list = append(list, u)
		}
	}
	return list
}

// rowsWith is one query for all the uses. Each row is the kind of the use and the key.
func rowsWith(list []use) string {
	queries := make([]string, len(list))
	for i, u := range list {
		queries[i] = fmt.Sprintf("SELECT '%s' AS kind, key FROM (%s) AS use%d(key)", u.kind, u.rows, i)
	}
	return strings.Join(queries, "\nUNION ALL\n")
}
