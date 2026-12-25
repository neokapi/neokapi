package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/store/internal/storeutil"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

var _ platstore.HeadingReader = (*PostgresStore)(nil)

// pgIsHeading is passage.RoleOf's answer "heading" for block h with structure
// annotation ha: the role its reader recorded, and its type where that is none
// a passage draws. What the element of a component's string says is left out,
// because such a string stands under its component. A property of the file is no
// heading of its document.
const pgIsHeading = `CASE COALESCE(ha.payload#>>'{data,role}', '')
		WHEN '` + model.RoleHeading + `' THEN TRUE WHEN '` + model.RoleTitle + `' THEN TRUE
		WHEN '` + model.RoleListItem + `' THEN FALSE WHEN '` + model.RoleCaption + `' THEN FALSE
		WHEN '` + model.RoleTableCell + `' THEN FALSE WHEN '` + model.RoleTableHeader + `' THEN FALSE
		WHEN '` + model.RoleCode + `' THEN FALSE WHEN '` + model.RoleParagraph + `' THEN FALSE
		ELSE lower(h.type) IN ('heading', 'title', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'admonition-title', 'docusaurus-admonition-title') END
	AND COALESCE(ha.payload#>>'{data,layer}', '') <> '` + model.LayerMetadata + `'`

// pgStructureOf joins the structure annotation of a block.
func pgStructureOf(block, as string) string {
	return ` LEFT JOIN annotations ` + as + ` ON ` + as + `.project_id = $1 AND ` + as + `.stream = $2 AND ` + as + `.block_id = ` + block + `.id AND ` + as + `.kind = '` + model.AnnoStructure + `'`
}

// pgHeadingAbove finds the nearest heading from a position up. It reads the few
// blocks above by their position, and no more than a container reaches.
func pgHeadingAbove(item, position string) string {
	return ` LEFT JOIN LATERAL (SELECT h.source_json FROM blocks h` + pgStructureOf("h", "ha") + `
		WHERE h.project_id = $1 AND h.stream = $2 AND h.item_name = ` + item + `
			AND h.position < ` + position + ` AND h.position >= ` + position + ` - ` + strconv.Itoa(passage.Reach) + ` AND ` + pgIsHeading + `
		ORDER BY h.position DESC LIMIT 1) above ON TRUE`
}

// HeadingsAbove implements platstore.HeadingReader. A cell far down its table
// has no heading near it, and the heading of its table is its own. The table is
// known by the name of its first block, which takes a walk of the document to
// find, so it is looked for only then.
func (s *PostgresStore) HeadingsAbove(ctx context.Context, projectID, stream string, blockIDs []string) (map[string]platstore.HeadingAbove, error) {
	defer observe.StartSpan(ctx, "db.query", "store.HeadingsAbove")()

	out := make(map[string]platstore.HeadingAbove, len(blockIDs))
	if len(blockIDs) == 0 {
		return out, nil
	}
	stream = storeutil.DefaultStream(stream)
	read := func(query string, ids []string, row func(id, format, table string, heading []model.Run)) error {
		rows, err := s.db.QueryContext(ctx, query, projectID, stream, ids)
		if err != nil {
			return fmt.Errorf("query headings: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var id, format, table, source string
			if err := rows.Scan(&id, &format, &table, &source); err != nil {
				return fmt.Errorf("scan heading: %w", err)
			}
			var heading []model.Run
			if source != "" {
				if err := json.Unmarshal([]byte(source), &heading); err != nil {
					return fmt.Errorf("decode heading above block %s: %w", id, err)
				}
			}
			row(id, format, table, heading)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("iterate headings: %w", err)
		}
		return nil
	}

	var far []string
	err := read(`SELECT b.id, COALESCE(i.format, ''), COALESCE(a.payload#>>'{data,cell,table}', ''), COALESCE(above.source_json, '')
		FROM blocks b LEFT JOIN items i ON i.project_id = $1 AND i.stream = $2 AND i.name = b.item_name`+
		pgStructureOf("b", "a")+pgHeadingAbove("b.item_name", "b.position")+`
		WHERE b.project_id = $1 AND b.stream = $2 AND b.id = ANY($3)`, blockIDs,
		func(id, format, table string, heading []model.Run) {
			out[id] = platstore.HeadingAbove{Format: format, Runs: heading}
			if heading == nil && table != "" {
				far = append(far, id)
			}
		})
	if err != nil || len(far) == 0 {
		return out, err
	}
	err = read(`WITH cells AS MATERIALIZED (
			SELECT b.id, b.item_name, a.payload#>>'{data,cell,table}' AS first FROM blocks b`+pgStructureOf("b", "a")+`
			WHERE b.project_id = $1 AND b.stream = $2 AND b.id = ANY($3)),
		tables AS MATERIALIZED (
			SELECT t.item_name, t.first, min(f.position) AS position
			FROM (SELECT DISTINCT item_name, first FROM cells) t
			JOIN blocks f ON f.project_id = $1 AND f.stream = $2 AND f.item_name = t.item_name AND f.name = t.first
			GROUP BY t.item_name, t.first)
		SELECT c.id, '', t.first, COALESCE(above.source_json, '')
		FROM cells c JOIN tables t ON t.item_name = c.item_name AND t.first = c.first`+
		pgHeadingAbove("t.item_name", "t.position"), far,
		func(id, _, _ string, heading []model.Run) {
			at := out[id]
			at.Runs = heading
			out[id] = at
		})
	return out, err
}
