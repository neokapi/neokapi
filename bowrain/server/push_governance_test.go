package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/host/venue/client"
)

const governedPushRecipe = `version: v1
name: governed
defaults:
  source_language: en
  target_languages: [fr]
  voice: {profile: house}
profiles:
  app:
    channels:
      - id: buttons
        surface: phone
collections:
  - name: ui
    channel: app/buttons
    content:
      - path: locales/toolbar.json
      - path: locales/*.json
`

// governanceDoc is the governance document the governed recipe declares,
// with the toolbar file's limit, stated in its context file, and the default
// voice set as given.
func governanceDoc(t *testing.T, toolbarLimit int, voice string) []byte {
	t.Helper()
	recipe := strings.Replace(governedPushRecipe, "voice: {profile: house}", "voice: {profile: "+voice+"}", 1)
	var p project.KapiProject
	require.NoError(t, yaml.Unmarshal([]byte(recipe), &p))
	require.NoError(t, p.Validate())
	require.NoError(t, p.LoadContextFiles(fstest.MapFS{
		"locales/toolbar.json.kapictx.yaml": {Data: []byte("max_chars: " + strconv.Itoa(toolbarLimit) + "\n")},
	}))
	doc, _, err := project.EncodeGovernance(&p)
	require.NoError(t, err)
	return doc
}

// A governance write in a push's ledger part puts its document and recipe
// settings in force for a member who may manage the project, each change
// audited; the next write over it replaces both; a write over a head that has
// moved is refused with the head; and a write the venue could not project is
// refused before anything is appended.
func TestGovernanceWrites(t *testing.T) {
	env := newMatrixEnv(t, backendPostgres)
	f := env.fixture(t)
	ctx := t.Context()

	var mu sync.Mutex
	var audited []platev.Event
	env.s.EventBus.Subscribe(platev.EventProjectSettingChanged, func(ev platev.Event) {
		if ev.ProjectID != f.A {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		audited = append(audited, ev)
	})
	auditedOf := func(resourceType string) []platev.Event {
		mu.Lock()
		defer mu.Unlock()
		var out []platev.Event
		for _, ev := range audited {
			if ev.ResourceType == resourceType {
				out = append(out, ev)
			}
		}
		return out
	}
	heldIn := func(pid string) string {
		t.Helper()
		g, err := env.s.ContentStore.(platstore.GovernanceReader).GetProjectGovernance(ctx, pid, "main")
		require.NoError(t, err)
		if g == nil {
			return ""
		}
		return g.Digest
	}
	held := func() string { return heldIn(f.A) }
	// Each case below commits to projects of its own, since the server takes
	// only a burst of three commits a minute to one project.
	governed := func(t *testing.T) (*matrixFixture, string) {
		t.Helper()
		f := env.fixture(t)
		status, id := env.commitGovernance(t, pAdmin, f, f.A, f.KeyA, projector.Governance{Document: governanceDoc(t, 12, "house")})
		require.Equal(t, http.StatusAccepted, status)
		return f, id
	}
	coll := &platstore.Collection{Name: "ui"}
	toolbarLimit := func() int {
		at, err := platstore.ItemConstraints(ctx, env.s.ContentStore, f.A, "main", coll, "locales/toolbar.json")
		require.NoError(t, err)
		return at.MaxChars
	}

	first := governanceDoc(t, 12, "house")
	status, firstID := env.commitGovernance(t, pAdmin, f, f.A, f.KeyA, projector.Governance{
		Document: first, Settings: map[string]string{venue.SettingConvergePolicy: platstore.ConvergePolicyManual},
	})
	require.Equal(t, http.StatusAccepted, status)
	assert.Equal(t, project.GovernanceDigest(first), held())
	assert.Equal(t, 12, toolbarLimit(), "the server's checks read the item's limit from the document")
	menu, err := platstore.ItemConstraints(ctx, env.s.ContentStore, f.A, "main", coll, "locales/menu.json")
	require.NoError(t, err)
	assert.Zero(t, menu.MaxChars, "an item without its own limit has no hard limit")
	assert.Equal(t, "phone", menu.Surface, "and sits at its channel's surface")
	assert.Equal(t, platstore.ConvergePolicyManual, env.convergePolicy(t, f.A))
	require.Eventually(t, func() bool {
		return len(auditedOf("project_governance")) == 1 && len(auditedOf("project_setting")) == 1
	}, 5*time.Second, 10*time.Millisecond)
	ev := auditedOf("project_governance")[0]
	assert.Equal(t, matrixAdmin, ev.Actor)
	assert.Equal(t, map[string]string{"governance_digest": ""}, ev.Before)
	assert.Equal(t, map[string]string{"governance_digest": project.GovernanceDigest(first)}, ev.After)
	assert.Equal(t, firstID, ev.Data["governance_write"])

	t.Run("a write over the head replaces the document and the settings", func(t *testing.T) {
		next := governanceDoc(t, 20, "house")
		status, _ := env.commitGovernance(t, pAdmin, f, f.A, f.KeyA, projector.Governance{
			Document: next, Settings: map[string]string{venue.SettingConvergePolicy: platstore.ConvergePolicyOnPush}, Base: firstID,
		})
		require.Equal(t, http.StatusAccepted, status)
		assert.Equal(t, project.GovernanceDigest(next), held())
		assert.Equal(t, 20, toolbarLimit())
		assert.Equal(t, platstore.ConvergePolicyOnPush, env.convergePolicy(t, f.A))
	})

	t.Run("a write over a head that moved is refused with the head", func(t *testing.T) {
		f, firstID := governed(t)
		status, _ := env.commitGovernance(t, pAdmin, f, f.A, f.KeyA, projector.Governance{Document: governanceDoc(t, 20, "house"), Base: firstID})
		require.Equal(t, http.StatusAccepted, status)
		current := heldIn(f.A)
		op := newOp(t)(projector.GovernanceWrite(f.KeyA, time.Now(), projector.Origin{By: "push"},
			projector.Governance{Document: governanceDoc(t, 8, "promo"), Base: firstID}))
		data, err := workspace.EncodeSegment([]workspace.Op{op})
		require.NoError(t, err)
		code, body := env.send(t, pAdmin, f, http.MethodPost, "/api/v1/projects/"+f.A+"/sync/main/push/commit", map[string]any{
			"context_objects": []client.ContextObjectWire{{Name: workspace.SegmentName("mxkapi", op.ID), Data: data}},
		})
		assert.Equal(t, http.StatusConflict, code, string(body))
		assert.Contains(t, string(body), client.ContextGovernanceMovedCode)
		assert.Equal(t, current, heldIn(f.A), "nothing was replaced")
	})

	t.Run("a write whose id runs ahead of the server's clock is refused", func(t *testing.T) {
		f, firstID := governed(t)
		current := heldIn(f.A)
		op, err := projector.GovernanceWrite(f.KeyA, time.Now(), projector.Origin{By: "push"},
			projector.Governance{Document: governanceDoc(t, 8, "house"), Base: firstID})
		require.NoError(t, err)
		op.ID = workspace.NewOpID(time.Now().Add(24*time.Hour), firstID)
		data, err := workspace.EncodeSegment([]workspace.Op{op})
		require.NoError(t, err)
		code, body := env.send(t, pAdmin, f, http.MethodPost, "/api/v1/projects/"+f.A+"/sync/main/push/commit", map[string]any{
			"context_objects": []client.ContextObjectWire{{Name: workspace.SegmentName("mxkapi", op.ID), Data: data}},
		})
		assert.Equal(t, http.StatusBadRequest, code, string(body))
		assert.Contains(t, string(body), "operation_order")
		assert.Equal(t, current, heldIn(f.A))
	})

	t.Run("a member who may not manage the project suggests the write", func(t *testing.T) {
		f, firstID := governed(t)
		current, before := heldIn(f.A), env.convergePolicy(t, f.A)
		status, opID := env.commitGovernance(t, pTranslator, f, f.A, f.KeyA, projector.Governance{
			Document: governanceDoc(t, 6, "house"), Settings: map[string]string{venue.SettingConvergePolicy: platstore.ConvergePolicyManual},
			Base: firstID,
		})
		require.Equal(t, http.StatusAccepted, status)
		assert.Equal(t, current, heldIn(f.A), "the document stays")
		assert.Equal(t, before, env.convergePolicy(t, f.A), "and the settings")
		assert.True(t, env.judgedByVerdict(t, f, f.A, f.KeyA, opID), "the write stands as a suggestion")
	})

	t.Run("the context objects route projects a write it appends", func(t *testing.T) {
		f := env.fixture(t)
		doc := governanceDoc(t, 14, "house")
		op := newOp(t)(projector.GovernanceWrite(f.KeyA, time.Now(), projector.Origin{By: "push"}, projector.Governance{
			Document: doc, Settings: map[string]string{venue.SettingConvergePolicy: platstore.ConvergePolicyManual},
		}))
		ok, body := env.pushOps(t, pAdmin, f, f.A, "mxkapi", op)
		require.True(t, ok, body)
		assert.Equal(t, project.GovernanceDigest(doc), heldIn(f.A))
		assert.Equal(t, platstore.ConvergePolicyManual, env.convergePolicy(t, f.A))
	})

	for _, tc := range []struct {
		name string
		g    projector.Governance
	}{
		{"a document a resolver cannot read", projector.Governance{Document: json.RawMessage(`{"version":99,"recipe":{}}`)}},
		{"a document over the size bound", projector.Governance{
			Document: json.RawMessage(`{"version":1,"recipe":{"version":"v1","name":"` + strings.Repeat("x", platstore.MaxGovernanceDocument) + `"}}`),
		}},
		{"a setting value the recipe schema does not allow", projector.Governance{
			Document: first, Settings: map[string]string{venue.SettingConvergePolicy: "sometimes"},
		}},
	} {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			f, firstID := governed(t)
			current := heldIn(f.A)
			tc.g.Base = firstID
			status, _ := env.commitGovernance(t, pAdmin, f, f.A, f.KeyA, tc.g)
			assert.GreaterOrEqual(t, status, 400)
			assert.NotEqual(t, http.StatusTooManyRequests, status)
			assert.Equal(t, current, heldIn(f.A))
		})
	}
}
