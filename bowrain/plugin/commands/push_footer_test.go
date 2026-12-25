package commands

import (
	"testing"

	"github.com/neokapi/neokapi/bowrain/plugin/commands/output"
	bproject "github.com/neokapi/neokapi/host/venue/project"
	"github.com/neokapi/neokapi/host/venue/schema"
	"github.com/stretchr/testify/assert"
)

func footerProject(url string, converge schema.ConvergePolicy) *bproject.Project {
	return &bproject.Project{
		Recipe: &bproject.Recipe{
			Server: &bproject.ServerSpec{URL: url, Converge: converge},
		},
	}
}

func TestApplyLoopStatus_WorkspaceProjectDefaultsOnPush(t *testing.T) {
	out := output.PushOutput{}
	applyLoopStatus(&out, footerProject("https://bowrain.example.com/acme/proj123", ""), "main", false)

	// An empty converge resolves to the connected-project default.
	assert.Equal(t, "on-push", out.Converge)
	assert.Equal(t, "https://bowrain.example.com/acme/p/proj123/s/main", out.ProjectURL)
	assert.Equal(t, "https://bowrain.example.com/acme/review", out.ReviewURL)
}

func TestApplyLoopStatus_ManualPolicyAndStream(t *testing.T) {
	out := output.PushOutput{}
	applyLoopStatus(&out, footerProject("https://bowrain.example.com/acme/proj123", "manual"), "v2.0", false)

	assert.Equal(t, "manual", out.Converge)
	assert.Equal(t, "https://bowrain.example.com/acme/p/proj123/s/v2.0", out.ProjectURL)
	assert.Equal(t, "https://bowrain.example.com/acme/review", out.ReviewURL)
}

func TestApplyLoopStatus_EmptyStreamFallsBackToMain(t *testing.T) {
	out := output.PushOutput{}
	applyLoopStatus(&out, footerProject("https://bowrain.example.com/acme/proj123", ""), "", false)

	assert.Equal(t, "https://bowrain.example.com/acme/p/proj123/s/main", out.ProjectURL)
}

func TestApplyLoopStatus_DirectProjectHasPolicyButNoWebURLs(t *testing.T) {
	// A direct (workspace-less) compound URL cannot address the web surfaces,
	// which live under /<workspace>/ — the policy still prints.
	out := output.PushOutput{}
	applyLoopStatus(&out, footerProject("https://bowrain.example.com/projects/proj123", ""), "main", false)

	assert.Equal(t, "on-push", out.Converge)
	assert.Empty(t, out.ProjectURL)
	assert.Empty(t, out.ReviewURL)
}

func TestApplyLoopStatus_NoServerBlockIsSilent(t *testing.T) {
	out := output.PushOutput{}
	applyLoopStatus(&out, &bproject.Project{Recipe: &bproject.Recipe{}}, "main", false)

	assert.Empty(t, out.Converge)
	assert.Empty(t, out.ProjectURL)
	assert.Empty(t, out.ReviewURL)
}

func TestApplyLoopStatus_PreviewSaysNothingIsDrafted(t *testing.T) {
	out := output.PushOutput{}
	applyLoopStatus(&out, footerProject("https://bowrain.example.com/acme/proj123", ""), "pr-1", true)

	// A preview lands in an overlay, which no AI drafts whatever the policy.
	assert.Equal(t, output.ConvergePreview, out.Converge)
	assert.Equal(t, "https://bowrain.example.com/acme/p/proj123/s/pr-1", out.ProjectURL)
}
