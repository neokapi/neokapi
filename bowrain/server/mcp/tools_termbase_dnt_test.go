package mcp

import (
	"context"
	"errors"
	"testing"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/terms"
)

type singleTermsResolver struct{ tb sqlterms.Store }

func (r singleTermsResolver) GetTB(string) (sqlterms.Store, error) { return r.tb, nil }

// recordingProposer opens a change-set for each concept, and fails for the term
// failsOn.
type recordingProposer struct {
	workspace string
	concepts  []termtypes.Concept
	failsOn   string
}

func (p *recordingProposer) ProposeConcept(_ context.Context, workspace, _ string, concept termtypes.Concept) (string, error) {
	if p.failsOn != "" && concept.Terms[0].Text == p.failsOn {
		return "", errors.New("the database is gone")
	}
	p.workspace = workspace
	p.concepts = append(p.concepts, concept)
	return "cs-proposed", nil
}

// newTestTermsStore is an empty in-memory terms store with the write rules of the server's
// (sqlterms.WithRevisions).
func newTestTermsStore(t *testing.T) sqlterms.Store {
	t.Helper()
	tb, err := terms.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = tb.Close() })
	return sqlterms.WithRevisions(tb)
}

func newTermAddServer(t *testing.T, opts ...Option) (*MCPServer, terms.Store) {
	t.Helper()
	tb := newTestTermsStore(t)
	ms, err := NewMCPServerWithStore(&memVoiceStore{}, nil, Config{}, append([]Option{WithTermsResolver(singleTermsResolver{tb: tb})}, opts...)...)
	require.NoError(t, err)
	return ms, tb
}

func termTexts(t *testing.T, tb terms.Store) []string {
	t.Helper()
	all, err := tb.Concepts(t.Context())
	require.NoError(t, err)
	var texts []string
	for _, c := range all {
		require.NotEmpty(t, c.Terms)
		texts = append(texts, c.Terms[0].Text)
	}
	return texts
}

// TestTermAdd_DoNotTranslateIsProposed: a term marked do-not-translate is a
// governed creation, so term_add proposes it through the change-set proposer
// and writes nothing for it. The ordinary term beside it is added as before.
func TestTermAdd_DoNotTranslateIsProposed(t *testing.T) {
	proposer := &recordingProposer{}
	ms, tb := newTermAddServer(t, WithChangeSetProposer(proposer))

	_, out, err := ms.handleTermAdd(t.Context(), nil, termAddInput{
		WorkspaceID: "acme",
		Terms: []termAddEntry{
			{Term: "kapi", Locale: "en", DoNotTranslate: true},
			{Term: "dashboard", Locale: "en"},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, out.Added)
	assert.Equal(t, 1, out.Proposed)
	assert.Equal(t, []string{"cs-proposed"}, out.ChangeSetIDs)
	assert.Equal(t, []string{"dashboard"}, termTexts(t, tb), "only the ordinary term is written")

	require.Len(t, proposer.concepts, 1)
	assert.Equal(t, "acme", proposer.workspace)
	assert.True(t, proposer.concepts[0].DoNotTranslate)
	assert.NotEmpty(t, proposer.concepts[0].ID)
	require.NotEmpty(t, proposer.concepts[0].Terms)
	assert.Equal(t, "kapi", proposer.concepts[0].Terms[0].Text)
}

// TestTermAdd_DoNotTranslateWithoutAProposerIsRefused: a server that cannot open
// a change-set refuses a do-not-translate term rather than writing it.
func TestTermAdd_DoNotTranslateWithoutAProposerIsRefused(t *testing.T) {
	ms, tb := newTermAddServer(t)

	_, _, err := ms.handleTermAdd(t.Context(), nil, termAddInput{
		WorkspaceID: "acme",
		Terms:       []termAddEntry{{Term: "kapi", Locale: "en", DoNotTranslate: true}},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "change-set")
	assert.Empty(t, termTexts(t, tb), "nothing is written")
}

// oneWrite counts the writes of a terms store.
type oneWrite struct {
	sqlterms.Store
	writes [][]termtypes.Concept
	err    error
}

func (s *oneWrite) CreateConcepts(ctx context.Context, concepts []termtypes.Concept) error {
	s.writes = append(s.writes, concepts)
	if s.err != nil {
		return s.err
	}
	return s.Store.CreateConcepts(ctx, concepts)
}

// The terms of one call are one write. When it fails, no term is added and none is
// proposed.
func TestTermAdd_TheTermsAreOneWrite(t *testing.T) {
	proposer := &recordingProposer{}
	store := &oneWrite{Store: newTestTermsStore(t), err: errors.New("the disk is full")}
	ms, err := NewMCPServerWithStore(&memVoiceStore{}, nil, Config{}, WithTermsResolver(singleTermsResolver{tb: store}), WithChangeSetProposer(proposer))
	require.NoError(t, err)
	input := termAddInput{WorkspaceID: "acme", Terms: []termAddEntry{
		{Term: "dashboard", Locale: "en"}, {Term: "kapi", Locale: "en", DoNotTranslate: true}, {Term: "berth", Locale: "en"},
	}}
	_, out, err := ms.handleTermAdd(t.Context(), nil, input)
	require.ErrorIs(t, err, store.err)
	assert.Zero(t, out)
	assert.Empty(t, termTexts(t, store))
	assert.Empty(t, proposer.concepts)

	store.err = nil
	_, out, err = ms.handleTermAdd(t.Context(), nil, input)
	require.NoError(t, err)
	assert.Equal(t, termAddOutput{Added: 2, Proposed: 1, ChangeSetIDs: []string{"cs-proposed"}}, out)
	require.Len(t, store.writes, 2)
	assert.Len(t, store.writes[1], 2)
	assert.ElementsMatch(t, []string{"dashboard", "berth"}, termTexts(t, store))
}

// A term that could not be proposed is in the error, with what was done before it.
func TestTermAdd_AProposalThatFails(t *testing.T) {
	ms, tb := newTermAddServer(t, WithChangeSetProposer(&recordingProposer{failsOn: "bowrain"}))
	_, out, err := ms.handleTermAdd(t.Context(), nil, termAddInput{WorkspaceID: "acme", Terms: []termAddEntry{
		{Term: "kapi", Locale: "en", DoNotTranslate: true}, {Term: "bowrain", Locale: "en", DoNotTranslate: true}, {Term: "dashboard", Locale: "en"},
	}})
	require.Error(t, err)
	assert.Equal(t, 1, out.Added)
	assert.Equal(t, 1, out.Proposed)
	assert.Equal(t, []string{"dashboard"}, termTexts(t, tb))
	assert.EqualError(t, shown(t.Context(), "term_add", err),
		`2 of 3 terms were added, suggested or proposed, and "bowrain" was not; send it again, with the do_not_translate terms after it`)
}
