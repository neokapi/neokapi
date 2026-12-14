package host

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/workspace"
)

// A sync that reads a segment of another project says which key the checkout
// must answer to and where to set it. A checkout of a recipe with no id: is
// keyed by its name or its directory, so it cannot read a server project
// created elsewhere, and the bare decode error named no fix.
func TestSyncError_NamesTheKeyToSet(t *testing.T) {
	for _, tc := range []struct {
		name    string
		segment workspace.ProjectKey
		want    string
	}{
		{name: "a server project with an id", segment: "prj_5b5nvofgjh7c7ppjqf3m3bsvla",
			want: "Set `id: prj_5b5nvofgjh7c7ppjqf3m3bsvla` in kapi.yaml"},
		{name: "a server project keyed by a name", segment: "site",
			want: "Set `name: site` in kapi.yaml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decode := &workspace.ForeignProjectError{Line: 1, Segment: tc.segment, Project: "at_abcdefghijklmnop"}
			err := syncError(fmt.Errorf("workspace: read log/x.jsonl: %w", decode), "pull", 0)
			require.Error(t, err)
			require.ErrorIs(t, err, decode)
			assert.Contains(t, err.Error(), tc.want)
			assert.Contains(t, err.Error(), "at_abcdefghijklmnop")
		})
	}
}
