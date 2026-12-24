package mcp

import (
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/store"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestContentStore(t *testing.T) store.ContentStore {
	t.Helper()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	return cs
}

func newTestMCPServerWithContent(t *testing.T) *MCPServer {
	t.Helper()
	bs := &memVoiceStore{}
	cs := newTestContentStore(t)
	ms, err := NewMCPServerWithStore(bs, cs, Config{})
	require.NoError(t, err)
	return ms
}

func TestHandleCreateProject(t *testing.T) {
	ms := newTestMCPServerWithContent(t)
	ctx := t.Context()

	_, out, err := ms.handleCreateProject(ctx, nil, createProjectInput{
		Name:            "My Project",
		SourceLanguage:  "en-US",
		TargetLanguages: []string{"fr-FR", "de-DE"},
	})
	require.NoError(t, err)
	assert.NotEmpty(t, out.ID)
	assert.Equal(t, "My Project", out.Name)
}

func TestHandleCreateProject_MissingName(t *testing.T) {
	ms := newTestMCPServerWithContent(t)
	ctx := t.Context()

	_, _, err := ms.handleCreateProject(ctx, nil, createProjectInput{
		SourceLanguage: "en-US",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "name is required")
}

func TestHandleUpdateProject(t *testing.T) {
	ms := newTestMCPServerWithContent(t)
	ctx := t.Context()

	// Create first.
	p := &store.Project{
		Name:                  "Original",
		DefaultSourceLanguage: model.LocaleEnglish,
	}
	require.NoError(t, ms.contentStore.CreateProject(ctx, p))

	// Update.
	_, out, err := ms.handleUpdateProject(ctx, nil, updateProjectInput{
		ProjectID:       p.ID,
		Name:            "Updated",
		TargetLanguages: []string{"ja-JP"},
	})
	require.NoError(t, err)
	assert.Equal(t, "Updated", out.Name)
	assert.Equal(t, []string{"ja-JP"}, out.TargetLanguages)
}
