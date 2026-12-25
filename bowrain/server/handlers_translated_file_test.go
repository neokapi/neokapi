package server

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
)

const bikeGuide = `# Bikes

Rent a bike in the harbour.

Open every day.

Open every day.

` + "```\nbikes --today\n```" + `

Ask at the desk.
`

// uploadedGuide is a project of the grant workspace that holds guide.md, as
// a person uploaded it, with a translation into Norwegian of every text and one
// into French of the first.
type uploadedGuide struct {
	*grantWorkspace
	t *testing.T
}

const guideItem = "guide.md"

func newUploadedGuide(t *testing.T, review bool) uploadedGuide {
	t.Helper()
	u := uploadedGuide{grantWorkspace: newGrantWorkspace(t), t: t}
	proj, err := u.srv.ContentStore.GetProject(t.Context(), u.project)
	require.NoError(t, err)
	proj.TargetLanguages = []model.LocaleID{"nb", "fr"}
	proj.Properties = map[string]string{}
	if !review {
		proj.Properties["workflow_enabled"] = "false"
	}
	require.NoError(t, u.srv.ContentStore.UpdateProject(t.Context(), proj))

	rec := u.send(http.MethodPost, "/items/main", "owner", map[string]string{guideItem: bikeGuide})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	nb := map[string]string{
		"Bikes": "Sykler", "Rent a bike in the harbour.": "Lei en sykkel i havna.",
		"Open every day.": "Åpent hver dag.", "Ask at the desk.": "Spør i skranken.",
	}
	u.change(func(_ int, b *model.Block) {
		if b.Translatable {
			b.SetTargetText("nb", nb[b.SourceText()])
		}
		if b.SourceText() == "Bikes" {
			b.SetTargetText("fr", "Vélos")
		}
	})
	return u
}

// change stores the document's texts as edit leaves them.
func (u uploadedGuide) change(edit func(i int, b *model.Block)) {
	u.t.Helper()
	held := u.blocks()
	blocks := make([]*model.Block, len(held))
	for i, sb := range held {
		edit(i, sb.Block)
		blocks[i] = sb.Block
	}
	require.NoError(u.t, u.srv.ContentStore.StoreBlocksForItem(u.t.Context(), u.project, "main", guideItem, blocks))
}

func (u uploadedGuide) approve(locale model.LocaleID, texts ...int) {
	u.change(func(i int, b *model.Block) {
		for _, n := range texts {
			if n == i {
				require.True(u.t, b.SetEditionStatus(model.Variant(locale), model.Status(model.TargetStatusEstablished)))
			}
		}
	})
}

func (u uploadedGuide) blocks() []*venue.StoredBlock {
	u.t.Helper()
	blocks, err := u.srv.ContentStore.GetBlocks(u.t.Context(), platstore.BlockQuery{
		ProjectID: u.project, Stream: "main", ItemName: guideItem, Order: platstore.BlockOrderDocument,
	})
	require.NoError(u.t, err)
	return blocks
}

// send makes one request of a person, or of the holder of a token, with files
// in it when there are any.
func (u uploadedGuide) send(method, path, who string, files map[string]string) *httptest.ResponseRecorder {
	u.t.Helper()
	body, contentType := &bytes.Buffer{}, ""
	if files != nil {
		body, contentType = multipartFiles(u.t, files)
	}
	req := httptest.NewRequest(method, "/api/v1/"+u.slug+"/"+u.project+path, body)
	req.Header.Set("Content-Type", contentType)
	bearer := u.bearer[who]
	if bearer == "" {
		bearer = who
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	rec := httptest.NewRecorder()
	u.srv.GetEcho().ServeHTTP(rec, req)
	return rec
}

func translatedPath(locale, more string) string {
	return "/items/main/translated?item=" + url.QueryEscape(guideItem) + "&locale=" + locale + more
}

func (u uploadedGuide) counts(locale string) fileTranslation {
	u.t.Helper()
	rec := u.send(http.MethodGet, translatedPath(locale, ""), "lead", nil)
	require.Equal(u.t, http.StatusOK, rec.Code, rec.Body.String())
	return decodeJSON[fileTranslation](u.t, rec)
}

func (u uploadedGuide) translate(locale, more, file string) *httptest.ResponseRecorder {
	u.t.Helper()
	return u.send(http.MethodPost, translatedPath(locale, more), "lead", map[string]string{"my copy.md": file})
}

// answeredWith is the code and the counts of a refusal.
func answeredWith(t *testing.T, rec *httptest.ResponseRecorder, status int) map[string]any {
	t.Helper()
	require.Equal(t, status, rec.Code, rec.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.NotEmpty(t, body["message"])
	delete(body, "message")
	delete(body, "reference")
	return body
}

func TestTranslatedFileWithReviewTakesWhatIsApproved(t *testing.T) {
	u := newUploadedGuide(t, true)
	assert.Equal(t, fileTranslation{Texts: 5, Waiting: 5, Writable: true, FileName: "guide.nb.md"}, u.counts("nb"))
	assert.Equal(t, map[string]any{"error": "nothing_translated", "texts": 5.0, "waiting": 5.0},
		answeredWith(t, u.translate("nb", "", bikeGuide), http.StatusConflict), "never the file as it was given")

	u.approve("nb", 0, 1)
	assert.Equal(t, fileTranslation{Texts: 5, Translated: 2, Waiting: 3, Writable: true, FileName: "guide.nb.md"}, u.counts("nb"))
	rec := u.translate("nb", "", bikeGuide)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, strings.NewReplacer("Bikes", "Sykler", "Rent a bike in the harbour.", "Lei en sykkel i havna.").Replace(bikeGuide), rec.Body.String())
	assert.Equal(t, `attachment; filename=guide.nb.md`, rec.Header().Get("Content-Disposition"))
	assert.Equal(t, []string{"5", "2"}, []string{rec.Header().Get(headerFileTexts), rec.Header().Get(headerFileTranslated)})
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
}

// The file gets the very translations a delivery to a repository would write.
func TestTranslatedFileTakesWhatADeliveryTakes(t *testing.T) {
	for _, review := range []bool{true, false} {
		u := newUploadedGuide(t, review)
		u.approve("nb", 0, 2, 5)
		// The harbour text was translated from other words.
		u.change(func(i int, b *model.Block) {
			if i == 1 {
				other := model.NewBlock("x", "Another text")
				require.True(t, b.SetDerivation(model.Variant("nb"), &model.Derivation{From: model.Variant("en"), Rev: other.SourceRevisions("en")[0]}))
			}
		})
		// The second "Open every day." was turned down.
		id := u.blocks()[3].SourceID
		decisions, ok := platstore.Capability[platstore.DecisionStore](u.srv.ContentStore)
		require.True(t, ok)
		_, err := decisions.UpsertUnitDecisions(t.Context(), u.project, "main", []venue.UnitDecision{{
			ItemName: guideItem, Unit: id, Variant: "nb", Status: string(model.TargetStatusDraft), ReviewState: venue.ReviewStateRejected,
			DecidedBy: "u-lead", Updated: "2030-01-01T00:00:00Z",
		}})
		require.NoError(t, err)

		proj, err := u.srv.ContentStore.GetProject(t.Context(), u.project)
		require.NoError(t, err)
		docs, err := u.srv.materializeDelivery(t.Context(), proj, "main")
		require.NoError(t, err)
		var ships []string
		for _, doc := range docs {
			if doc.Locale == "nb" {
				ships = shippedTexts(doc)
			}
		}
		assert.Equal(t, []string{"Sykler", "Åpent hver dag.", "Spør i skranken."}, ships)

		waiting := 0
		if review {
			waiting = 1 // the harbour text, and not the one turned down
		}
		assert.Equal(t, fileTranslation{Texts: 5, Translated: 3, Waiting: waiting, Writable: true, FileName: "guide.nb.md"}, u.counts("nb"))
		rec := u.translate("nb", "", bikeGuide)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Equal(t, "# Sykler\n\nRent a bike in the harbour.\n\nÅpent hver dag.\n\nOpen every day.\n\n```\nbikes --today\n```\n\nSpør i skranken.\n", rec.Body.String())
	}
}

// A file with other texts is answered with how many are the same, and is only
// written when the person says to go on.
func TestTranslatedFileOfAnotherVersion(t *testing.T) {
	u := newUploadedGuide(t, false)
	newer := strings.Replace(bikeGuide, "harbour", "station", 1)
	differs := map[string]any{"error": "file_differs", "matched": 4.0, "in_file": 5.0, "in_document": 5.0}
	assert.Equal(t, differs, answeredWith(t, u.translate("nb", "", newer), http.StatusConflict))
	rec := u.translate("nb", "&partial=true", newer)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "Rent a bike in the station.")
	assert.Contains(t, rec.Body.String(), "Åpent hver dag.")

	assert.Equal(t, map[string]any{"error": "file_differs", "matched": 5.0, "in_file": 6.0, "in_document": 5.0},
		answeredWith(t, u.translate("nb", "", bikeGuide+"\nBring a helmet.\n"), http.StatusConflict), "one text more")

	code := strings.Replace(bikeGuide, "--today", "--tomorrow", 1)
	rec = u.translate("nb", "", code)
	assert.Equal(t, http.StatusOK, rec.Code, "code is nothing to translate: %s", rec.Body)

	shorter := "# Bikes\n"
	assert.Equal(t, map[string]any{"error": "file_differs", "matched": 1.0, "in_file": 1.0, "in_document": 5.0},
		answeredWith(t, u.translate("nb", "", shorter), http.StatusConflict), "every text of the file is known, and four are missing")

	other := "# Boats\n\nRent a boat.\n"
	for _, more := range []string{"", "&partial=true"} {
		assert.Equal(t, map[string]any{"error": "file_differs", "matched": 0.0, "in_file": 2.0, "in_document": 5.0},
			answeredWith(t, u.translate("nb", more, other), http.StatusConflict), "nothing to go on with")
	}
}

// A translation of nothing but spaces, and one of a text that isn't for
// translation, leaves the document as it is.
func TestTranslatedFileKeepsATextWithoutATranslation(t *testing.T) {
	u := newUploadedGuide(t, false)
	u.change(func(i int, b *model.Block) {
		switch i {
		case 0:
			b.SetTargetText("nb", "  ")
		case 4:
			require.False(t, b.Translatable, "the code")
			b.SetTargetText("nb", "sykler --i-dag")
		}
	})
	assert.Equal(t, 4, u.counts("nb").Translated)
	rec := u.translate("nb", "", bikeGuide)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "# Bikes\n")
	assert.Contains(t, rec.Body.String(), "\nbikes --today\n")

	proj, err := u.srv.ContentStore.GetProject(t.Context(), u.project)
	require.NoError(t, err)
	docs, err := u.srv.materializeDelivery(t.Context(), proj, "main")
	require.NoError(t, err)
	for _, doc := range docs {
		if doc.Locale == "nb" {
			assert.Len(t, shippedTexts(doc), 4)
		}
	}
}

// A format that is only read takes no translation, and says so before anybody
// looks for the file.
func TestTranslatedFileOfAFormatThatIsOnlyRead(t *testing.T) {
	u := newUploadedGuide(t, false)
	item, err := u.srv.ContentStore.GetItem(t.Context(), u.project, "main", guideItem)
	require.NoError(t, err)
	item.Format = "doclang"
	require.NoError(t, u.srv.ContentStore.StoreItem(t.Context(), u.project, "main", item))
	assert.False(t, u.counts("nb").Writable)
	assert.Equal(t, map[string]any{"error": "file_only_read"},
		answeredWith(t, u.translate("nb", "", bikeGuide), http.StatusUnprocessableEntity))
}

// A file is translated in full when every text with something to translate is.
func TestTranslatedFileWithAnEmptyOriginal(t *testing.T) {
	u := newUploadedGuide(t, true)
	const app = `{"title": "Bikes", "suffix": ""}`
	rec := u.send(http.MethodPost, "/items/main", "owner", map[string]string{"app.json": app})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	stored, err := u.srv.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: u.project, Stream: "main", ItemName: "app.json"})
	require.NoError(t, err)
	require.Len(t, stored, 2)
	for _, sb := range stored {
		if sb.Block.SourceText() == "Bikes" {
			sb.Block.SetTargetText("nb", "Sykler")
			require.True(t, sb.Block.SetEditionStatus(model.Variant("nb"), model.Status(model.TargetStatusEstablished)))
			require.NoError(t, u.srv.ContentStore.StoreBlocksForItem(t.Context(), u.project, "main", "app.json", []*model.Block{sb.Block}))
		}
	}
	const path = "/items/main/translated?item=app.json&locale=nb"
	rec = u.send(http.MethodGet, path, "lead", nil)
	assert.Equal(t, fileTranslation{Texts: 1, Translated: 1, Writable: true, FileName: "app.nb.json"}, decodeJSON[fileTranslation](t, rec))
	rec = u.send(http.MethodPost, path, "lead", map[string]string{"app.json": app})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, `{"title": "Sykler", "suffix": ""}`, rec.Body.String())
	assert.Equal(t, []string{"1", "1"}, []string{rec.Header().Get(headerFileTexts), rec.Header().Get(headerFileTranslated)})

	rec = u.send(http.MethodPost, path, "lead", map[string]string{"app.json": `{"title": "Boats", "suffix": ""}`})
	assert.Equal(t, map[string]any{"error": "file_differs", "matched": 0.0, "in_file": 1.0, "in_document": 1.0},
		answeredWith(t, rec, http.StatusConflict), "the empty text matches nothing")
}

// Two texts with the same words get each its own translation, also in a file
// that lost the paragraph above them.
func TestTranslatedFileThatSaysTheSameTwice(t *testing.T) {
	u := newUploadedGuide(t, false)
	const same = "Moor the boat.\n\nOpen.\n\nOpen.\n"
	rec := u.send(http.MethodPost, "/items/main", "owner", map[string]string{guideItem: same})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	u.change(func(i int, b *model.Block) {
		b.SetTargetText("nb", []string{"Fortøy båten.", "Åpent.", "Åpent igjen."}[i])
	})
	rec = u.translate("nb", "", same)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "Fortøy båten.\n\nÅpent.\n\nÅpent igjen.\n", rec.Body.String())

	rec = u.translate("nb", "&partial=true", strings.TrimPrefix(same, "Moor the boat.\n\n"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "Åpent.\n\nÅpent igjen.\n", rec.Body.String())
}

// Somebody limited to some languages gets those, and a tool token gets what the
// person behind it may read.
func TestTranslatedFileForWhom(t *testing.T) {
	u := newUploadedGuide(t, false)
	u.join(t, standing{person: "french", role: "lead", languages: []string{"fr"}})
	file := map[string]string{"guide.md": bikeGuide}
	token := u.tokenOf(t, "u-norwegian", "")
	for _, tc := range []struct {
		who, locale string
		want        int
	}{
		{"norwegian", "nb", http.StatusOK},
		{"norwegian", "fr", http.StatusForbidden},
		{"french", "fr", http.StatusOK},
		{"french", "nb", http.StatusForbidden},
		{u.outsider, "nb", http.StatusForbidden},
		{token, "nb", http.StatusOK},
		{token, "fr", http.StatusForbidden},
		{"lead", "de", http.StatusBadRequest},
		{"lead", "", http.StatusBadRequest},
	} {
		get := u.send(http.MethodGet, translatedPath(tc.locale, ""), tc.who, nil)
		assert.Equal(t, tc.want, get.Code, "%s reads %s: %s", tc.who, tc.locale, get.Body)
		post := u.send(http.MethodPost, translatedPath(tc.locale, ""), tc.who, file)
		assert.Equal(t, tc.want, post.Code, "%s gets %s: %s", tc.who, tc.locale, post.Body)
	}
}

func TestTranslatedFileLimits(t *testing.T) {
	u := newUploadedGuide(t, false)
	assert.Equal(t, http.StatusRequestEntityTooLarge, u.translate("nb", "", strings.Repeat("a", maxUploadFileBytes+1)).Code)
	assert.Equal(t, http.StatusBadRequest, u.send(http.MethodPost, translatedPath("nb", ""), "lead", map[string]string{"a.md": bikeGuide, "b.md": bikeGuide}).Code)
	assert.Equal(t, http.StatusBadRequest, u.send(http.MethodPost, translatedPath("nb", ""), "lead", map[string]string{}).Code)
	assert.Equal(t, http.StatusBadRequest, u.send(http.MethodPost, translatedPath("nb", ""), "lead", nil).Code)
	missing := "/items/main/translated?item=none.md&locale=nb"
	assert.Equal(t, http.StatusNotFound, u.send(http.MethodGet, missing, "lead", nil).Code)
}

// The words of the file reach no log and no answer but the file itself, and the
// project keeps what it had.
func TestTranslatedFileLeavesNothingBehind(t *testing.T) {
	u := newUploadedGuide(t, false)
	var log bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	before, err := json.Marshal(u.blocks())
	require.NoError(t, err)
	items := func() int {
		list, err := u.srv.ContentStore.ListItems(t.Context(), u.project, "main")
		require.NoError(t, err)
		return len(list)
	}
	require.Equal(t, 1, items())

	const secret = "Zebrafish"
	require.Equal(t, http.StatusConflict, u.translate("nb", "", bikeGuide+secret+"\n").Code)
	require.Equal(t, http.StatusOK, u.translate("nb", "&partial=true", bikeGuide+secret+"\n").Code)

	// A catalog that breaks off, whose reader quotes what it was reading.
	rec := u.send(http.MethodPost, "/items/main", "owner", map[string]string{"app.json": `{"title": "Bikes"}`})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	held, err := u.srv.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: u.project, Stream: "main", ItemName: "app.json"})
	require.NoError(t, err)
	held[0].Block.SetTargetText("nb", "Sykler")
	require.NoError(t, u.srv.ContentStore.StoreBlocksForItem(t.Context(), u.project, "main", "app.json", []*model.Block{held[0].Block}))
	rec = u.send(http.MethodPost, "/items/main/translated?item=app.json&locale=nb", "lead", map[string]string{secret + ".json": `{"title": "` + secret + `" "next": 1}`})
	assert.Equal(t, map[string]any{"error": "file_unreadable"}, answeredWith(t, rec, http.StatusUnprocessableEntity))

	assert.NotContains(t, rec.Body.String(), secret)
	assert.Contains(t, log.String(), "a file took no translation")
	assert.NotContains(t, log.String(), secret)
	after, err := json.Marshal(u.blocks())
	require.NoError(t, err)
	assert.JSONEq(t, string(before), string(after))
	assert.Equal(t, 2, items(), "the guide and the catalog")
}

func TestTranslatedFileName(t *testing.T) {
	for source, want := range map[string]string{
		"guide.docx": "guide.nb.docx", "docs/en/guide.docx": "guide.nb.docx", "en.json": "nb.json",
	} {
		assert.Equal(t, want, translatedFileName(platconn.DocumentTranslation{Source: source, SourceLocale: "en", Locale: "nb"}), source)
	}
}
