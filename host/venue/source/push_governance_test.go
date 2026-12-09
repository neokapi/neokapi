package source

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/venue"
	bowrainconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// ledgerServer is a venue that takes a push's ledger part and reports its
// ingest as status. It serves no tree, so the producer diffs against its own
// sync cache and an unchanged checkout has no content to send.
type ledgerServer struct {
	*httptest.Server

	mu      sync.Mutex
	commits []apiclient.PushCommitRequest
}

func newLedgerServer(t *testing.T, projectID, status string) *ledgerServer {
	t.Helper()
	ls := &ledgerServer{}
	// The venue already holds the (empty) declared context the pushes carry,
	// so the ledger part is the only thing that can move.
	published := ref.Ref{Content: 1, Context: venue.ContextHashOf(nil)}
	mux := http.NewServeMux()
	base := "/api/v1/projects/" + projectID
	mux.HandleFunc(base, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(apiclient.ProjectMetadata{ID: projectID, DefaultSourceLanguage: "en", TargetLanguages: []string{"fr"}})
	})
	mux.HandleFunc(base+"/sync/main/ref", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(published)
	})
	mux.HandleFunc(base+"/sync/main/status", func(w http.ResponseWriter, _ *http.Request) {
		st := map[string]any{"push_id": "p1", "status": status, "total": 1, "completed": 1}
		if status == "failed" {
			st["completed"], st["failed"] = 0, 1
		}
		_ = json.NewEncoder(w).Encode(st)
	})
	mux.HandleFunc(base+"/sync/main/tree", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no tree", http.StatusNotFound)
	})
	mux.HandleFunc(base+"/sync/main/push/chunks/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc(base+"/sync/main/push/init", func(w http.ResponseWriter, _ *http.Request) {
		current := published
		_ = json.NewEncoder(w).Encode(apiclient.PushInitResponse{
			UploadID: "u1", Status: "diff_computed", Ref: &current, Parts: apiclient.PushParts,
		})
	})
	mux.HandleFunc(base+"/sync/main/push/commit", func(w http.ResponseWriter, r *http.Request) {
		var manifest apiclient.PushCommitRequest
		_ = json.NewDecoder(r.Body).Decode(&manifest)
		ls.mu.Lock()
		ls.commits = append(ls.commits, manifest)
		ls.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(map[string]any{"push_id": "p1", "status": "queued"})
	})
	ls.Server = httptest.NewServer(mux)
	t.Cleanup(ls.Close)
	return ls
}

func (ls *ledgerServer) commitsMade() []apiclient.PushCommitRequest {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return ls.commits
}

// A push records the governance it agreed with the venue in the sync cache:
// a governance write once the venue applied the push that carried it, never
// before, and an agreement that sends nothing whatever the ingest.
func TestPushRecordsTheGovernanceAgreement(t *testing.T) {
	segment := []apiclient.ContextObjectWire{{Name: "log/w1/0vgg0000000000000000000a.jsonl", Data: []byte("{}\n")}}
	written := &host.GovernanceAgreement{Digest: "d-written", Head: "0vgg0000000000000000000a"}

	t.Run("a write the venue applied is agreed", func(t *testing.T) {
		srv := newLedgerServer(t, "p-gov-applied", "completed")
		conn := scopeConnector(t, srv.Server, "p-gov-applied")
		conn.SetPushContext(apiclient.NewPushContext(nil))
		conn.SetPushParts(nil, segment)
		conn.SetGovernanceAgreement(written, true)
		res, err := conn.Push(t.Context(), bowrainconn.PushOptions{})
		require.NoError(t, err)
		require.Equal(t, bowrainconn.IngestApplied, res.Ingest)
		commits := srv.commitsMade()
		require.Len(t, commits, 1, "a governance write reaches the venue with no content change")
		assert.Equal(t, segment, commits[0].ContextObjects)
		assert.Equal(t, *written, conn.GovernanceAgreement())
	})

	t.Run("a write the venue did not apply is not", func(t *testing.T) {
		srv := newLedgerServer(t, "p-gov-failed", "failed")
		conn := scopeConnector(t, srv.Server, "p-gov-failed")
		conn.SetPushContext(apiclient.NewPushContext(nil))
		conn.SetPushParts(nil, segment)
		conn.SetGovernanceAgreement(written, true)
		_, _ = conn.Push(t.Context(), bowrainconn.PushOptions{})
		assert.Equal(t, host.GovernanceAgreement{}, conn.GovernanceAgreement())
	})
}
