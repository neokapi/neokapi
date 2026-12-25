package store

import (
	"context"
	"errors"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/neokapi/neokapi/core/project"
)

const constrainedRecipe = `version: v1
name: constrained
defaults:
  source_language: en
profiles:
  app:
    channels:
      - id: buttons
        surface: phone
collections:
  - name: ui
    channel: app/buttons
    content:
      - path: ui/toolbar.json
      - path: ui/*.json
`

// constrainedContext is constrainedRecipe's context file: the toolbar's own
// hard limit, stated beside the file.
var constrainedContext = fstest.MapFS{"ui/toolbar.json.kapictx.yaml": {Data: []byte("max_chars: 12\n")}}

// heldGovernance is a stream holding one governance document.
type heldGovernance struct {
	stream string
	doc    *ProjectGovernance
}

func (h heldGovernance) GetProjectGovernance(_ context.Context, _, stream string) (*ProjectGovernance, error) {
	if stream != h.stream {
		return nil, nil
	}
	return h.doc, nil
}

func holding(t *testing.T, src string) heldGovernance {
	t.Helper()
	var p project.KapiProject
	require.NoError(t, yaml.Unmarshal([]byte(src), &p))
	require.NoError(t, p.Validate())
	require.NoError(t, p.LoadContextFiles(constrainedContext))
	doc, digest, err := project.EncodeGovernance(&p)
	require.NoError(t, err)
	return heldGovernance{stream: "main", doc: &ProjectGovernance{ProjectID: "p1", Stream: "main", Digest: digest, Document: doc}}
}

// The constraint at an item is resolved from the stream's governance document
// at the item's own point: the channel's surface, with the hard limit the
// file's context file states, which the document carries.
func TestItemConstraints_ResolvesTheItemsPoint(t *testing.T) {
	held := holding(t, constrainedRecipe)
	ui := &Collection{Name: "ui"}

	toolbar, err := ItemConstraints(t.Context(), held, "p1", "main", ui, "ui/toolbar.json")
	require.NoError(t, err)
	assert.Equal(t, 12, toolbar.MaxChars, "the file's context file's limit")
	assert.Equal(t, "phone", toolbar.Surface, "at its channel's surface")

	menu, err := ItemConstraints(t.Context(), held, "p1", "main", ui, "ui/menu.json")
	require.NoError(t, err)
	assert.Zero(t, menu.MaxChars, "an item without a limit has no hard limit")
	assert.Equal(t, "phone", menu.Surface)

	none, err := ItemConstraints(t.Context(), held, "p1", "feature", ui, "ui/toolbar.json")
	require.NoError(t, err)
	assert.True(t, none.IsZero(), "a stream that holds no document constrains nothing")
	none, err = ItemConstraints(t.Context(), struct{}{}, "p1", "main", ui, "ui/toolbar.json")
	require.NoError(t, err)
	assert.True(t, none.IsZero(), "a store that keeps no governance constrains nothing")
}

type unreadGovernance struct{ err error }

func (u unreadGovernance) GetProjectGovernance(context.Context, string, string) (*ProjectGovernance, error) {
	return nil, u.err
}

// A document that could not be read is an error: an item without limits would
// say that none hold.
func TestItemConstraints_AFailedReadIsAnError(t *testing.T) {
	down := errors.New("connection refused")
	_, err := ItemConstraints(t.Context(), unreadGovernance{err: down}, "p1", "main", &Collection{Name: "ui"}, "ui/toolbar.json")
	require.ErrorIs(t, err, down)
}

// A document is decoded once per digest and shared.
func TestGovernanceProject_DecodesOncePerDigest(t *testing.T) {
	held := holding(t, constrainedRecipe)
	a, err := GovernanceProject(t.Context(), held, "p1", "main")
	require.NoError(t, err)
	b, err := GovernanceProject(t.Context(), held, "p1", "")
	require.NoError(t, err)
	assert.Same(t, a, b)
}
