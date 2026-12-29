package storeutil

import "github.com/neokapi/neokapi/core/model"

// PgWrittenByHand is platstore.WrittenByHand over the translation row t, in
// PostgreSQL.
const PgWrittenByHand = `(COALESCE(t.target_json->'origin'->>'kind', '') IN ('` +
	model.OriginHuman + `', '` + model.OriginAgent + `'))`

// SQLiteWrittenByHand is PgWrittenByHand in SQLite.
const SQLiteWrittenByHand = `(COALESCE(json_extract(t.target_json, '$.origin.kind'), '') IN ('` +
	model.OriginHuman + `', '` + model.OriginAgent + `'))`
