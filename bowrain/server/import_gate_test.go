package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/service"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/formats"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests drive the upload and fetch routes against PostgreSQL to show
// that a status in a file is never a verdict (platstore.ImportGate).

const importWorkspace = "ws-1"

type importFixture struct {
	srv  *Server
	cs   *bstore.PostgresStore
	db   *storage.PgDB
	proj *platstore.Project
	// fetched is what the stub connector returns on its next fetch.
	fetched []*platconn.ContentItem
	connID  string
}

func newImportFixture(t *testing.T) *importFixture {
	t.Helper()
	db := pgtest.NewTestDB(t)
	cs, err := bstore.NewPostgresStoreFromDB(db)
	require.NoError(t, err)
	formatReg := registry.NewFormatRegistry()
	formats.RegisterAll(formatReg)
	connReg := platconn.NewRegistry()
	f := &importFixture{cs: cs, db: db}
	f.srv = &Server{
		ContentStore:   cs,
		FormatRegistry: formatReg,
		ConnectorReg:   connReg,
		Services:       service.NewServices(cs, connReg, formatReg, registry.NewToolRegistry()),
		wsStores:       newWorkspaceStores(),
	}
	f.proj = &platstore.Project{
		Name:                  "import-proj",
		DefaultSourceLanguage: "en",
		TargetLanguages:       []model.LocaleID{"fr"},
		WorkspaceID:           importWorkspace,
		Properties:            map[string]string{},
	}
	require.NoError(t, cs.CreateProject(t.Context(), f.proj))

	connReg.Register("stub", venueconn.CategoryCMS, func(config map[string]string) (platconn.IntegrationConnector, error) {
		return &fetchingConnector{id: config["id"], items: func() []*platconn.ContentItem { return f.fetched }}, nil
	})
	info, err := f.srv.Services.Connector.AddConnector(importWorkspace, "stub", map[string]string{"id": "cms"})
	require.NoError(t, err)
	f.connID = info.ID()
	return f
}

// xliff2 is a one-unit XLIFF 2.0 file from en to fr whose target is target at
// the segment state state.
func xliff2(target, state string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<xliff xmlns="urn:oasis:names:tc:xliff:document:2.0" version="2.0" srcLang="en" trgLang="fr">
  <file id="f1">
    <unit id="hello">
      <segment state="` + state + `">
        <source>Hello</source>
        <target>` + target + `</target>
      </segment>
    </unit>
  </file>
</xliff>
`
}

type importResponse struct {
	NotTaken []platstore.KeptTranslation `json:"not_taken"`
}

// upload sends app.xlf to the project's upload route as actor, holding perms
// in the languages given (all of them when none).
func (f *importFixture) upload(t *testing.T, actor string, perms platauth.Permission, content string, languages ...string) importResponse {
	t.Helper()
	body, contentType := multipartFiles(t, map[string]string{"app.xlf": content})
	r := httptest.NewRequest(http.MethodPost, "/api/v1/acme/"+f.proj.ID+"/files", body)
	r.Header.Set("Content-Type", contentType)
	r = r.WithContext(bstore.WithChangeContext(r.Context(), bstore.ChangeContext{Actor: actor}))
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(r, rec)
	c.SetPathValues(echo.PathValues{{Name: "ws", Value: "acme"}, {Name: "id", Value: f.proj.ID}})
	c.Set("user_id", actor)
	setCallerPermissions(c, perms)
	if len(languages) > 0 {
		setCallerLanguages(c, languages)
	}
	require.NoError(t, f.srv.HandleUploadFiles(c))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp importResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp
}

// fetch runs the fetch route as actor, storing the blocks the connector
// returns as app.xlf.
func (f *importFixture) fetch(t *testing.T, actor string, blocks ...*model.Block) importResponse {
	t.Helper()
	f.fetched = []*platconn.ContentItem{{ID: "app", Path: "app.xlf", Format: "xliff2", Blocks: blocks}}
	c, rec := connCtx(t, http.MethodPost, `{"project_id":"`+f.proj.ID+`"}`, importWorkspace, f.connID)
	c.SetRequest(c.Request().WithContext(bstore.WithChangeContext(c.Request().Context(), bstore.ChangeContext{Actor: actor})))
	require.NoError(t, f.srv.HandleFetch(c))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var resp importResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	return resp
}

// fetchedBlock is the block a connector reads for the hello unit, with its
// French translation at status.
func fetchedBlock(target string, status model.TargetStatus) *model.Block {
	b := model.NewBlock("hello", "Hello")
	b.SourceLocale = "en"
	b.SetTargetEdition(model.EditionKey{Locale: "fr"}, model.Edition{Runs: []model.Run{{Text: &model.TextRun{Text: target}}}, Status: model.Status(status)})
	return b
}

// held is the stored hello block's French translation.
func (f *importFixture) held(t *testing.T) (string, model.TargetStatus) {
	t.Helper()
	sb := f.hello(t)
	tgt, ok := sb.Block.TargetEdition("fr")
	require.True(t, ok, "the block holds a French translation")
	return model.RunsText(tgt.Runs), model.TargetStatus(tgt.Status)
}

func (f *importFixture) hello(t *testing.T) *venue.StoredBlock {
	t.Helper()
	blocks, err := f.cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: f.proj.ID, Stream: "main", ItemName: "app.xlf"})
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	return blocks[0]
}

// approve marks the stored French translation approved, as a reviewer's
// verdict leaves it.
func (f *importFixture) approve(t *testing.T) {
	t.Helper()
	sb := f.hello(t)
	_, err := f.cs.UpdateBlock(t.Context(), f.proj.ID, "main", sb.Block.ID, func(sb *venue.StoredBlock) error {
		tgt, _ := sb.Block.TargetEdition("fr")
		tgt.Status = model.Status(model.TargetStatusEstablished)
		sb.Block.SetTargetEdition(model.EditionKey{Locale: "fr"}, tgt)
		return nil
	})
	require.NoError(t, err)
	_, status := f.held(t)
	require.Equal(t, model.TargetStatusEstablished, status)
}

// lastAuthor is the author of the newest history row of the French
// translation, empty for a row nobody wrote.
func (f *importFixture) lastAuthor(t *testing.T) string {
	t.Helper()
	var author string
	require.NoError(t, f.db.QueryRowContext(t.Context(),
		`SELECT author FROM block_history WHERE project_id=$1 AND block_id=$2 AND locale='fr' ORDER BY id DESC LIMIT 1`,
		f.proj.ID, f.hello(t).Block.ID).Scan(&author))
	return author
}

func TestAnUploadedTranslationAboveTranslatedIsStoredAtTranslated(t *testing.T) {
	f := newImportFixture(t)
	resp := f.upload(t, "ann", platauth.PermAll, xliff2("Bonjour", "final"))
	text, status := f.held(t)
	assert.Equal(t, "Bonjour", text)
	assert.Equal(t, model.TargetStatusTranslated, status, "a status in a file is not a verdict")
	assert.Empty(t, resp.NotTaken)

	// The same for a fetch.
	g := newImportFixture(t)
	g.fetch(t, "ann", fetchedBlock("Bonjour", model.TargetStatusEstablished))
	_, status = g.held(t)
	assert.Equal(t, model.TargetStatusTranslated, status)
}

func TestTheSameWordingKeepsTheStatusTheProjectHolds(t *testing.T) {
	f := newImportFixture(t)
	f.upload(t, "ann", platauth.PermAll, xliff2("Bonjour", "translated"))
	f.approve(t)

	// A file stating less, and a file stating approval, leave it approved.
	f.upload(t, "bob", platauth.PermManageFiles, xliff2("Bonjour", "initial"))
	_, status := f.held(t)
	assert.Equal(t, model.TargetStatusEstablished, status)
	resp := f.upload(t, "bob", platauth.PermManageFiles, xliff2("Bonjour", "final"))
	_, status = f.held(t)
	assert.Equal(t, model.TargetStatusEstablished, status)
	assert.Empty(t, resp.NotTaken, "the same wording is not a change to report")

	resp = f.fetch(t, "", fetchedBlock("Bonjour", model.TargetStatusDraft))
	_, status = f.held(t)
	assert.Equal(t, model.TargetStatusEstablished, status)
	assert.Empty(t, resp.NotTaken)
}

func TestAReviewersUploadReplacesAnApprovedTranslationAtTranslated(t *testing.T) {
	f := newImportFixture(t)
	f.upload(t, "ann", platauth.PermAll, xliff2("Bonjour", "translated"))
	f.approve(t)

	resp := f.upload(t, "rita", platauth.PermManageFiles|platauth.PermReview, xliff2("Salut", "final"), "fr")
	text, status := f.held(t)
	assert.Equal(t, "Salut", text)
	assert.Equal(t, model.TargetStatusTranslated, status, "the new wording waits for review")
	assert.Empty(t, resp.NotTaken)
}

func TestAnUploadWithoutReviewKeepsAnApprovedTranslation(t *testing.T) {
	f := newImportFixture(t)
	f.upload(t, "ann", platauth.PermAll, xliff2("Bonjour", "translated"))
	f.approve(t)

	// Review in another language does not reach French.
	for _, languages := range [][]string{nil, {"de"}} {
		perms := platauth.PermManageFiles
		if languages != nil {
			perms |= platauth.PermReview
		}
		resp := f.upload(t, "bob", perms, xliff2("Salut", "translated"), languages...)
		text, status := f.held(t)
		assert.Equal(t, "Bonjour", text, "the approved translation stays")
		assert.Equal(t, model.TargetStatusEstablished, status)
		require.Len(t, resp.NotTaken, 1)
		assert.Equal(t, platstore.KeptTranslation{ItemName: "app.xlf", Unit: f.hello(t).SourceID, Locale: "fr", Reason: platstore.KeptForReview}, resp.NotTaken[0])
	}
}

func TestAFetchNeverReplacesAnApprovedTranslation(t *testing.T) {
	f := newImportFixture(t)
	f.fetch(t, "", fetchedBlock("Bonjour", model.TargetStatusTranslated))
	f.approve(t)

	// The person who asks for the fetch may review French: a fetch is
	// nobody's work all the same.
	resp := f.fetch(t, "rita", fetchedBlock("Salut", model.TargetStatusEstablished))
	text, status := f.held(t)
	assert.Equal(t, "Bonjour", text)
	assert.Equal(t, model.TargetStatusEstablished, status)
	require.Len(t, resp.NotTaken, 1)
	assert.Equal(t, platstore.KeptTranslation{ItemName: "app.xlf", Unit: f.hello(t).SourceID, Locale: "fr", Reason: platstore.KeptForFetch}, resp.NotTaken[0])

	// A translation that is not approved takes the upstream wording.
	g := newImportFixture(t)
	g.fetch(t, "", fetchedBlock("Bonjour", model.TargetStatusTranslated))
	resp = g.fetch(t, "", fetchedBlock("Salut", model.TargetStatusTranslated))
	text, _ = g.held(t)
	assert.Equal(t, "Salut", text)
	assert.Empty(t, resp.NotTaken)
}

func TestAnUploadIsTheUploadersWorkAndAFetchIsNobodys(t *testing.T) {
	f := newImportFixture(t)
	f.upload(t, "ann", platauth.PermAll, xliff2("Bonjour", "translated"))
	assert.Equal(t, "ann", f.lastAuthor(t))

	f.fetch(t, "rita", fetchedBlock("Salut", model.TargetStatusTranslated))
	text, _ := f.held(t)
	require.Equal(t, "Salut", text)
	assert.Empty(t, f.lastAuthor(t), "the person who asked for the fetch did not write its wording")

	f.upload(t, "bob", platauth.PermManageFiles, xliff2("Coucou", "translated"))
	assert.Equal(t, "bob", f.lastAuthor(t))
}

// fetchingConnector is a stub IntegrationConnector whose Fetch returns the
// items its fixture sets.
type fetchingConnector struct {
	id    string
	items func() []*platconn.ContentItem
}

func (r *fetchingConnector) ID() string                        { return r.id }
func (r *fetchingConnector) Name() string                      { return r.id }
func (r *fetchingConnector) Category() venueconn.Category      { return venueconn.CategoryCMS }
func (r *fetchingConnector) Configure(map[string]string) error { return nil }
func (r *fetchingConnector) Close() error                      { return nil }
func (r *fetchingConnector) Fetch(context.Context, platconn.FetchOptions) ([]*platconn.ContentItem, error) {
	return r.items(), nil
}
func (r *fetchingConnector) Publish(context.Context, []*platconn.ContentItem, platconn.PublishOptions) error {
	return nil
}
func (r *fetchingConnector) List(context.Context) ([]*platconn.ContentItem, error) { return nil, nil }
func (r *fetchingConnector) Status(context.Context) (*venueconn.SyncStatus, error) {
	return &venueconn.SyncStatus{ConnectorID: r.id}, nil
}

func TestReplaceItemAppliesTheImportRulesWhenTheCallerNamesNoGate(t *testing.T) {
	f := newImportFixture(t)
	ctx := bstore.WithChangeContext(t.Context(), bstore.ChangeContext{Actor: "rita"})
	replace := func(target string, status model.TargetStatus) {
		t.Helper()
		_, err := platstore.ReplaceItem(ctx, f.cs, f.proj.ID, "main",
			&platstore.Item{Name: "app.xlf", Format: "xliff2", ItemType: "file", Properties: map[string]string{}},
			[]*model.Block{fetchedBlock(target, status)}, nil)
		require.NoError(t, err)
	}

	replace("Bonjour", model.TargetStatusEstablished)
	_, status := f.held(t)
	assert.Equal(t, model.TargetStatusTranslated, status, "a status the caller passes is not a verdict")
	assert.Empty(t, f.lastAuthor(t), "a write that names no gate is nobody's")

	f.approve(t)
	replace("Salut", model.TargetStatusTranslated)
	text, status := f.held(t)
	assert.Equal(t, "Bonjour", text, "an approved translation stays")
	assert.Equal(t, model.TargetStatusEstablished, status)
}
