package commands

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/devenvtest"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/host/venue/source"
	"github.com/neokapi/neokapi/host/venue/transfer"
)

const dryRunKey = "prj_dryrunaaaaaaaaaaaaaaaaaa"

// contextVenue is a server that holds the context objects of one project, and
// admits each operation that is pushed to it.
type contextVenue struct {
	mu      sync.Mutex
	objects map[string][]byte
	writes  int
	down    bool
}

func (v *contextVenue) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	v.mu.Lock()
	defer v.mu.Unlock()
	const base = "/api/v1/harbour/rest01/context/objects"
	name := strings.TrimPrefix(r.URL.Path, base+"/")
	switch {
	case v.down:
		http.Error(w, "bad gateway", http.StatusBadGateway)
	case r.Method == http.MethodPost && r.URL.Path == base:
		var batch apiclient.ContextObjectBatch
		if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, o := range batch.Objects {
			v.objects[o.Name] = o.Data
			if !strings.HasPrefix(o.Name, workspace.RemoteLogDir) {
				continue
			}
			ops, err := workspace.DecodeSegment(o.Data, dryRunKey)
			if err != nil || len(ops) == 0 {
				http.Error(w, "unreadable log", http.StatusBadRequest)
				return
			}
			ids := make([]string, 0, len(ops))
			for _, op := range ops {
				ids = append(ids, op.ID)
			}
			marker, err := workspace.EncodeJudgement(ids)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			v.objects[workspace.JudgementName("bowrain", ids[0])] = marker
		}
		v.writes++
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && r.URL.Path == base:
		names := []string{}
		for n := range v.objects {
			if strings.HasPrefix(n, r.URL.Query().Get("dir")) {
				names = append(names, n)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string][]string{"names": names})
	case r.Method == http.MethodGet && v.objects[name] != nil:
		_, _ = w.Write(v.objects[name])
	default:
		http.NotFound(w, r)
	}
}

func (v *contextVenue) sent() int {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.writes
}

func (v *contextVenue) fail() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.down = true
}

// TestPushDryRun_ReadsTheContextFirst: a fresh machine has kapi.yaml and not the
// voice that it binds, which another member shared. A dry run of a push reads the
// project's context from the server, as the push does, and sends nothing. When the
// server cannot be read, the report says so and rests on what the machine has.
func TestPushDryRun_ReadsTheContextFirst(t *testing.T) {
	t.Setenv("KAPI_SERVER_TOKEN", "test-token")
	venue := &contextVenue{objects: map[string][]byte{}}
	srv := httptest.NewServer(venue)
	t.Cleanup(srv.Close)
	t.Setenv("KAPI_SERVER_URL", srv.URL)

	checkout := func(files map[string]string) *bproject.Project {
		t.Helper()
		root := t.TempDir()
		files["kapi.yaml"] = `version: v1
id: ` + dryRunKey + `
name: harbour
defaults:
  source_language: en
  target_languages: [nb]
  voice: Harbour
server:
  url: ` + srv.URL + `/harbour/rest01
collections:
  - name: docs
    content:
      - path: "docs/*.md"
`
		for name, body := range files {
			path := filepath.Join(root, name)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
		}
		proj, err := bproject.Load(root)
		require.NoError(t, err)
		return proj
	}
	dryRun := func(proj *bproject.Project) (*PushReport, error) {
		t.Helper()
		conn, err := source.NewLocalConnector(t.Context(), app, proj, app.FormatReg)
		require.NoError(t, err)
		defer conn.Close()
		cmd, _, _ := hookCmd(t)
		return PushProject(cmd, proj, conn, transfer.PushOptions{DryRun: true})
	}

	returnLegApp(t)
	app.InitRegistries()
	first := checkout(map[string]string{".kapi/voice.yaml": "name: Harbour\ndescription: Plain, exact writing.\n"})
	_, err := app.ImportProjectContext(t.Context(), first.Layout.RecipePath, host.ContextImportRequest{})
	require.NoError(t, err)
	_, err = app.PushProjectContext(t.Context(), first.Layout.RecipePath)
	require.NoError(t, err)
	sent := venue.sent()
	require.Positive(t, sent)

	devenvtest.AnotherDataRoot(t)
	returnLegApp(t)
	app.InitRegistries()
	second := checkout(map[string]string{"docs/index.md": "# Harbour\n"})
	report, err := dryRun(second)
	require.NoError(t, err)
	assert.True(t, report.DryRun)
	require.NotNil(t, report.Context)
	assert.Positive(t, report.Context.Read)
	assert.Equal(t, "Harbour", report.VoiceProfile)
	assert.Equal(t, sent, venue.sent(), "a dry run sends nothing")

	venue.fail()
	report, err = dryRun(second)
	require.NoError(t, err)
	assert.Contains(t, report.Context.NotRead, "502")
	assert.Equal(t, "Harbour", report.VoiceProfile, "the machine has read it before")
}
