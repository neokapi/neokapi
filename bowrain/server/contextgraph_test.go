package server

import (
	"testing"

	"github.com/stretchr/testify/assert"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
)

// The stream a push landed on is part of a node's identity, so a rebuild that
// guessed differently from the push would write a second subgraph beside the
// first rather than replacing it.
func TestPushedStream(t *testing.T) {
	tests := map[string]struct {
		fromEvent string
		project   *platstore.Project
		want      string
	}{
		"the event names it":      {"release", &platstore.Project{DefaultStream: "main"}, "release"},
		"the project's default":   {"", &platstore.Project{DefaultStream: "trunk"}, "trunk"},
		"neither, so the default": {"", &platstore.Project{}, "main"},
		"no project at all":       {"", nil, "main"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, pushedStream(tt.fromEvent, tt.project))
		})
	}
}

// The address is the one the workspace has now. An event can carry an earlier
// one, which serves only when the workspace cannot be read.
func TestWorkspaceSlugIsTheOneTheWorkspaceHasNow(t *testing.T) {
	srv, _ := newTestServer(t)
	ctx := t.Context()

	assert.Equal(t, "test", srv.workspaceSlug(ctx, "carried", "test-ws"))
	assert.Equal(t, "carried", srv.workspaceSlug(ctx, "carried", "no-such-workspace"))
	assert.Equal(t, "test", srv.workspaceSlug(ctx, "", "test-ws"))
	assert.Empty(t, srv.workspaceSlug(ctx, "", ""))
	assert.Empty(t, srv.workspaceSlug(ctx, "", "no-such-workspace"))
}
