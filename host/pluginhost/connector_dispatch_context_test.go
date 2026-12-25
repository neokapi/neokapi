//go:build !js

package pluginhost

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/neokapi/neokapi/core/plugin/manifest"
	"github.com/neokapi/neokapi/core/venue/connector"
)

var basketConflict = connector.ContextConflict{Kind: connector.ConflictTerm, ID: "c-1", Name: "basket", Fields: []connector.ConflictField{{
	Field:  "definition",
	Yours:  connector.ConflictVersion{Entry: "0wsv3m38zdabcdefghjkmnpq", Value: json.RawMessage(`"Holds it."`)},
	Theirs: connector.ConflictVersion{Entry: "0wsv3p9c2tabcdefghjkmnpq", Value: json.RawMessage("null"), By: "Ben"},
}}}

// TestPullRouteReportsTheContext: the context report of a pull reaches the
// text and the JSON `kapi pull` prints.
func TestPullRouteReportsTheContext(t *testing.T) {
	buildFakeDaemon(t)
	proj := writeConnectorProject(t, filepath.Join(t.TempDir(), "proj"))
	t.Setenv("KAPI_NO_PROJECT", "")
	t.Setenv("KAPI_PROJECT", "")
	t.Setenv("FAKE_DAEMON_CONTEXT", `{"read":3,"conflicts":[{"kind":"term","id":"c-1","name":"basket","fields":[{"field":"definition","yours":{"entry":"0wsv3m38zdabcdefghjkmnpq","value":"\"Holds it.\""},"theirs":{"entry":"0wsv3p9c2tabcdefghjkmnpq","value":"null","by":"Ben"}}]}],"rules_files":[{"path":".kapi/rules.md","action":"updated"}],"left_to_review":["boat"],"outside_region":["ship"],"in_effect":["quay"],"waiting":[{"kind":"term","name":"wharf","change":"removed"}]}`)
	r := newConnectorRoute(t)

	var err error
	out := stdoutOf(t, func() { err = r.dispatch(t, "pull", "-p", proj) })
	require.NoError(t, err)
	assert.Contains(t, out, "Read 3 operations of the project's context")
	assert.Contains(t, out, `You and Ben both changed the term "basket".`)
	assert.Contains(t, out, ".kapi/rules.md (updated)")
	assert.Contains(t, out, "Your decision on 1 rule is saved as a suggestion: boat.")
	assert.Contains(t, out, "1 term is outside the region you manage: ship.")
	assert.Contains(t, out, "In effect: quay.")
	assert.Contains(t, out, "1 change to the project's rules waits for approval:\n  wharf: removed. Until then it still applies.")

	out = stdoutOf(t, func() { err = r.dispatch(t, "pull", "-p", proj, "--json") })
	require.NoError(t, err)
	var got struct {
		Context *connector.ContextExchange `json:"context"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &got), out)
	require.NotNil(t, got.Context)
	assert.Equal(t, connector.ContextExchange{
		Read:          3,
		Conflicts:     []connector.ContextConflict{basketConflict},
		RulesFiles:    []connector.RulesFileChange{{Path: ".kapi/rules.md", Action: "updated"}},
		LeftToReview:  []string{"boat"},
		OutsideRegion: []string{"ship"},
		InEffect:      []string{"quay"},
		Waiting:       []connector.WaitingChange{{Kind: connector.ConflictTerm, Name: "wharf", Change: connector.ChangeRemoved}},
	}, *got.Context)
}

// A push that waits for a choice is refused with everything the plugin's own
// refusal holds, and an error that carries nothing stays the message it is.
func TestRefusedPush(t *testing.T) {
	refused := &connector.BothChangedError{Conflicts: []connector.ContextConflict{basketConflict}}
	st, ok := status.FromError(RefusedPush(refused))
	require.True(t, ok)
	assert.Equal(t, refused.Error(), st.Message(), "a kapi that reads no details prints this")

	var got *connector.BothChangedError
	require.ErrorAs(t, daemonError("Push", st.Err()), &got)
	assert.Equal(t, refused, got)

	plain := daemonError("Push", status.Error(codes.FailedPrecondition, "not signed in"))
	assert.EqualError(t, plain, "not signed in")
}

// TestNoContextExchangeNotice: kapi names a plugin whose commands exchange no
// context, and says nothing about one that declares the feature.
func TestNoContextExchangeNotice(t *testing.T) {
	older := &Plugin{Manifest: &manifest.Manifest{Plugin: "bowrain", Version: "1.5.0-rc9"}}
	assert.Contains(t, NoContextExchangeNotice(older), "kapi context sync")
	current := &Plugin{Manifest: &manifest.Manifest{Plugin: "bowrain", Version: "1.5.0",
		Capabilities: manifest.Capabilities{Features: []string{manifest.FeatureContextExchange}}}}
	assert.Empty(t, NoContextExchangeNotice(current))
}

// TestExchangesContext: only a push that sends and a pull of the live
// translations exchange context.
func TestExchangesContext(t *testing.T) {
	for _, tc := range []struct {
		call SourceConnectorCall
		want bool
	}{
		{SourceConnectorCall{Op: "pull"}, true},
		{SourceConnectorCall{Op: "pull", DryRun: true}, false},
		{SourceConnectorCall{Op: "pull", At: "v1"}, false},
		{SourceConnectorCall{Op: "pull", Bundle: "latest"}, false},
		{SourceConnectorCall{Op: "push"}, true},
		{SourceConnectorCall{Op: "push", DryRun: true}, false},
		{SourceConnectorCall{Op: "push", Preview: true}, false},
		{SourceConnectorCall{Op: "status"}, false},
	} {
		assert.Equal(t, tc.want, tc.call.exchangesContext(), "%+v", tc.call)
	}
}
