//go:build integration

package migrations_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/event"
	"github.com/neokapi/neokapi/bowrain/migrations"
)

// The upgrade removes the auto_translate action from the stored rules. A rule
// that did nothing else is deleted, one with other actions keeps those, and the
// project keeps its setting for new content.
func TestUpgradeRemovesTheTranslateAction(t *testing.T) {
	db := databaseBeforeStoreVersion(t, 129)
	ctx := t.Context()
	_, err := db.ExecContext(ctx, `INSERT INTO projects (id, name, converge_policy) VALUES ('at-once', 'A', 'on-push'), ('waits', 'B', 'manual')`)
	require.NoError(t, err)
	for id, actions := range map[string]string{
		"only":     `[{"type":"auto_translate"}]`,
		"twice":    `[{"type":"auto_translate","config":{"a":"b"}},{"type":"auto_translate"}]`,
		"mixed":    `[{"type":"notify","config":{"title":"Pushed"}},{"type":"auto_translate"},{"type":"run_flow","config":{"flow":"qa"}}]`,
		"mentions": `[{"type":"notify","config":{"title":"auto_translate"}}]`,
		"none":     `null`,
	} {
		for _, project := range []string{"at-once", "waits"} {
			_, err := db.ExecContext(ctx, `INSERT INTO automation_rules (id, project_id, name, trigger, actions) VALUES ($1, $2, $1, 'connector.push.completed', $3)`,
				project+"/"+id, project, actions)
			require.NoError(t, err)
		}
	}

	require.NoError(t, migrations.Apply(db, nil))

	rules := event.NewRuleStore(db.DB)
	for project, policy := range map[string]string{"at-once": "on-push", "waits": "manual"} {
		stored, err := rules.ListRules(ctx, project)
		require.NoError(t, err)
		got := map[string][]event.AutomationAction{}
		for _, r := range stored {
			got[r.ID] = r.Actions
		}
		assert.Equal(t, map[string][]event.AutomationAction{
			project + "/mixed":    {{Type: "notify", Config: map[string]string{"title": "Pushed"}}, {Type: "run_flow", Config: map[string]string{"flow": "qa"}}},
			project + "/mentions": {{Type: "notify", Config: map[string]string{"title": "auto_translate"}}},
			project + "/none":     nil,
		}, got)
		var now string
		require.NoError(t, db.QueryRowContext(ctx, `SELECT converge_policy FROM projects WHERE id = $1`, project).Scan(&now))
		assert.Equal(t, policy, now)
	}
}
