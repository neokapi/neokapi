package jobs

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// settingsParts is what a push of a kapi.yaml named name carries, with the
// write recorded at at by a checkout that read no settings on the server.
func settingsParts(t *testing.T, writer, name string, at time.Time) map[string]any {
	t.Helper()
	_, objs, err := projector.GovernanceObjects("prj_parts", writer, workspace.NewOpID(at, ""), at, projector.Origin{By: "push"},
		projector.Governance{Document: []byte(`{"version":1,"recipe":{"version":"v1","name":"` + name + `"}}`)})
	require.NoError(t, err)
	wire := make([]apiclient.ContextObjectWire, 0, len(objs))
	for _, obj := range objs {
		wire = append(wire, apiclient.ContextObjectWire{Name: obj.Name, Data: obj.Data})
	}
	return map[string]any{"context_objects": wire, "context_operations": 1, "context_key": "prj_parts"}
}

// Two jobs push the same commit shortly after each other, each written while
// the server held no settings yet. The one the worker applies second is
// applied too, in either order of the writes. One whose kapi.yaml says
// something else is not, and its reason tells the person what to do.
func TestPushParts_TheSameSettingsFromTwoCheckouts(t *testing.T) {
	for name, second := range map[string]time.Duration{"written later": time.Minute, "written earlier": -time.Minute} {
		t.Run(name, func(t *testing.T) {
			e := newPartsEnv(t)
			require.NoError(t, e.push(t, "job-first", settingsParts(t, "w1", "shop", ruleAt)))
			require.NoError(t, e.push(t, "job-second", settingsParts(t, "w2", "shop", ruleAt.Add(second))))

			require.Error(t, e.push(t, "job-other", settingsParts(t, "w3", "another shop", ruleAt.Add(time.Hour))))
			job, err := e.deps.JobStore.GetJob(t.Context(), "job-other")
			require.NoError(t, err)
			assert.Equal(t, StatusFailed, job.Status)
			assert.Equal(t, "the settings in kapi.yaml were changed on the server after this checkout read them. "+
				"Bring that change into your kapi.yaml, then push again", job.Error)
		})
	}
}
