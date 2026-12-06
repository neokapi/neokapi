package server

import (
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termslog"
)

// termsRecorder is the recorder of the workspace terms stores opened on
// termsDB: every write is appended to the operation log of the projects it
// reaches, held in content's database. Where the two are one database the
// record is written on the terms write's own transaction.
func termsRecorder(content *bstore.PostgresStore, termsDB *storage.PgDB) sqlterms.Recorder {
	if content.DB() == termsDB {
		return &termslog.Log{Content: content}
	}
	return &termslog.Log{Content: content, Pool: content.DB()}
}
