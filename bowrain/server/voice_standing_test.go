package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// A translation's voice standing is worked out from its present words and the
// voice in force where its file sits. These tests hold every surface that shows
// or acts on it to one answer.

// twoVoices is a project with one text in two files. The files sit in two
// collections with a voice each. The translation uses a word the terms retired,
// which costs it a point, and only one of the voices asks for a perfect score.
type twoVoices struct {
	s            *Server
	cs           *bstore.PostgresStore
	wsID, projID string
	userID       string
	strict, open *platstore.Collection
}

const (
	strictDoc = "strict.txt"
	openDoc   = "open.txt"
)

func newTwoVoices(t *testing.T) *twoVoices {
	t.Helper()
	s, wsID, userID := newRecheckHarness(t)
	cs := s.ContentStore.(*bstore.PostgresStore)
	proj := &platstore.Project{
		Name: "Two voices", WorkspaceID: wsID, DefaultSourceLanguage: "en",
		TargetLanguages: []model.LocaleID{"fr"}, Properties: map[string]string{"translate_after": "none"},
	}
	require.NoError(t, cs.CreateProject(t.Context(), proj))
	v := &twoVoices{s: s, cs: cs, wsID: wsID, projID: proj.ID, userID: userID}
	add := func(doc string, voice *coreprofile.VoiceProfile) *platstore.Collection {
		require.NoError(t, s.VoiceStore.CreateProfile(t.Context(), voice))
		col := &platstore.Collection{
			ProjectID: proj.ID, Stream: "main", Name: voice.ID, Kind: platstore.CollectionUploaded, ItemLabel: "file",
			ConnectorConfig: map[string]string{coreprofile.PropertyProfileID: voice.ID},
		}
		require.NoError(t, cs.CreateCollection(t.Context(), col))
		v.put(t, doc, col)
		require.NoError(t, cs.StoreBlocksForItem(t.Context(), proj.ID, "main", doc,
			[]*model.Block{pendingFrBlock("b-"+voice.ID, "Save the app", "Sauver l'application")}))
		return col
	}
	retire(t, s, "Sauver")
	v.strict = add(strictDoc, demanding("strict-voice", wsID))
	open := demanding("open-voice", wsID)
	open.MinScore = 90
	v.open = add(openDoc, open)
	return v
}

// put places a file in a collection.
func (v *twoVoices) put(t *testing.T, doc string, col *platstore.Collection) {
	t.Helper()
	require.NoError(t, v.cs.StoreItem(t.Context(), v.projID, "main", &platstore.Item{
		Name: doc, Format: "txt", ItemType: "file", CollectionID: col.ID,
	}))
}

func (v *twoVoices) block(t *testing.T, doc string) *model.Block {
	t.Helper()
	stored, err := v.cs.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: v.projID, Stream: "main", ItemName: doc})
	require.NoError(t, err)
	require.Len(t, stored, 1)
	return stored[0].Block
}

func (v *twoVoices) project(t *testing.T) *platstore.Project {
	t.Helper()
	proj, err := v.cs.GetProject(t.Context(), v.projID)
	require.NoError(t, err)
	return proj
}

// held is a translation's score and the bar it is held to.
type held struct{ score, bar int }

// agree asserts the score and the bar each file's translation has on every
// surface, and that the rate counts and "Approve passing" would approve just
// those at or above their bar.
func (v *twoVoices) agree(t *testing.T, want map[string]held) {
	t.Helper()
	passing := 0
	for _, w := range want {
		if w.score >= w.bar {
			passing++
		}
	}

	queue := map[string]pendingReviewEntry{}
	for _, e := range listPendingReview(t, v.s, v.wsID, v.projID).Entries {
		queue[e.ItemName] = e
	}
	// The deck deals the same text once in a collection, with the other files
	// that hold it as copies of the card.
	deck := map[string]deckCard{}
	for _, col := range []*platstore.Collection{v.strict, v.open} {
		for _, c := range readDeck(t, v.s, v.wsID, v.projID, url.Values{"locale": {"fr"}, "collection": {col.ID}}).Cards {
			deck[c.ItemName] = c
			for _, other := range c.Copies {
				if _, dealt := deck[other.ItemName]; !dealt {
					deck[other.ItemName] = c
				}
			}
		}
	}
	for doc, w := range want {
		b := v.block(t, doc)
		assertVoiceShown(t, w.score, w.bar, queue[doc].VoiceScore, queue[doc].VoiceBar, doc+" in the queue")
		assertVoiceShown(t, w.score, w.bar, deck[doc].VoiceScore, deck[doc].VoiceBar, doc+" on its card")
		_, page := getReviewContext(t, v.s, v.wsID, v.projID, b.ID, "fr")
		assertVoiceShown(t, w.score, w.bar, page.VoiceScore, page.VoiceBar, doc+" in its review context")

		var below bool
		for _, m := range marksOf(readPassage(t, v.s, v.wsID, v.projID, passage.Request{Ref: addressOf(doc, b.ID, "fr")}), passage.MarkVoice) {
			below = below || m.ID == "voice.score"
		}
		assert.Equal(t, w.score < w.bar, below, "%s: the document page marks a translation below the bar", doc)
	}

	stats, err := v.s.shipStats(t.Context(), v.project(t), "main", v.wsID)
	require.NoError(t, err)
	assertCompliant(t, localeByCode(t, stats.LocaleStats, "fr"), passing, 0, 0, float64(passing)/float64(len(want)), platstore.ComplianceBasisVoiceTerms)

	_, preview := callApprovePassing(t, v.s, v.wsID, v.projID, v.userID, `{"dry_run":true}`)
	assert.Equal(t, passing, preview.Approved, "approve passing")
	assert.Equal(t, len(want)-passing, preview.SkippedBelowVoiceBar)
}

func TestVoice_TwoCollectionsHoldTheSameWordsToTheirOwnVoice(t *testing.T) {
	v := newTwoVoices(t)
	v.agree(t, map[string]held{strictDoc: {99, 100}, openDoc: {99, 90}})

	stats, err := v.s.shipStats(t.Context(), v.project(t), "main", v.wsID)
	require.NoError(t, err)
	strict := localeByCode(t, collByID(t, stats.CollectionStats, v.strict.ID).Locales, "fr")
	assertCompliant(t, strict, 0, 0, 0, 0, platstore.ComplianceBasisVoiceTerms)
	open := localeByCode(t, collByID(t, stats.CollectionStats, v.open.ID).Locales, "fr")
	assertCompliant(t, open, 1, 0, 0, 1, platstore.ComplianceBasisVoiceTerms)

	_, res := callApprovePassing(t, v.s, v.wsID, v.projID, v.userID, `{}`)
	assert.Equal(t, 1, res.Approved)
	assert.Equal(t, 1, res.SkippedBelowVoiceBar)
	approved := func(doc string) bool {
		target, _ := v.block(t, doc).TargetEdition("fr")
		return target.Status == model.Status(model.TargetStatusEstablished)
	}
	assert.True(t, approved(openDoc))
	assert.False(t, approved(strictDoc))
}

// Each of the three things a standing depends on changes, and every surface
// answers for the present one with nobody scoring anything.
func TestVoice_TheStandingFollowsTheWordsTheVoiceAndThePlace(t *testing.T) {
	v := newTwoVoices(t)
	v.agree(t, map[string]held{strictDoc: {99, 100}, openDoc: {99, 90}})

	changeTargetText(t, v.cs, v.projID, v.block(t, strictDoc).ID, "fr", "Enregistrer l'application")
	v.agree(t, map[string]held{strictDoc: {100, 100}, openDoc: {99, 90}})

	// The same words where the other voice is in force.
	changeTargetText(t, v.cs, v.projID, v.block(t, strictDoc).ID, "fr", "Sauver l'application")
	v.put(t, strictDoc, v.open)
	v.agree(t, map[string]held{strictDoc: {99, 90}, openDoc: {99, 90}})

	voice, err := v.s.voiceIn(v.wsID).GetProfile(t.Context(), "open-voice")
	require.NoError(t, err)
	voice.MinScore = 100
	rows := v.s.voiceIn(v.wsID).(interface {
		UpdateProfileAt(ctx context.Context, p *coreprofile.VoiceProfile, base string) error
	})
	require.NoError(t, rows.UpdateProfileAt(t.Context(), voice, voiceRevisionOf(t, v.s, v.wsID, voice.ID)))
	v.agree(t, map[string]held{strictDoc: {99, 100}, openDoc: {99, 100}})
}

// unreadVoice is a voice store that cannot answer for one voice.
type unreadVoice struct {
	coreprofile.Store
	id string
}

func (u *unreadVoice) ScopedTo(workspaceID string) coreprofile.Store {
	return &unreadVoice{Store: voicescope.InWorkspace(u.Store, workspaceID), id: u.id}
}

func (u *unreadVoice) GetProfile(ctx context.Context, id string) (*coreprofile.VoiceProfile, error) {
	if id == u.id {
		return nil, errors.New("database: connection refused")
	}
	return u.Store.GetProfile(ctx, id)
}

// A voice that could not be read judges nothing: the answer is to try again,
// and what was judged before stays on record without being counted as anything
// new.
func TestVoice_AFailedReadWritesNoVerdict(t *testing.T) {
	v := newTwoVoices(t)
	voices := v.s.VoiceStore
	v.s.VoiceStore = &unreadVoice{Store: voices, id: "strict-voice"}
	verdicts := func() (n int) {
		require.NoError(t, v.cs.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM ship_verdicts WHERE project_id=$1`, v.projID).Scan(&n))
		return n
	}

	_, err := v.s.shipStats(t.Context(), v.project(t), "main", v.wsID)
	require.ErrorIs(t, err, errRulesUnread)
	assert.Zero(t, verdicts())

	for name, h := range map[string]echo.HandlerFunc{
		"approve passing": v.s.HandleApprovePassing,
		"the queue":       v.s.HandleListPendingReview,
		"the deck":        v.s.HandleGetReviewDeck,
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/?locale=fr&locales=fr", strings.NewReader(`{}`))
		r.Header.Set("Content-Type", "application/json")
		c := v.s.GetEcho().NewContext(r, httptest.NewRecorder())
		c.SetPathValues(pathValuesOf([]string{"ws", "id", "ref"}, []string{"rc", v.projID, "main"}))
		c.Set("workspace_id", v.wsID)
		c.Set("user_id", v.userID)
		setCallerPermissions(c, platauth.PermAll)
		var refused *echo.HTTPError
		require.ErrorAs(t, h(c), &refused, name)
		assert.Equal(t, http.StatusServiceUnavailable, refused.Code, name)
	}

	v.s.VoiceStore = voices
	v.agree(t, map[string]held{strictDoc: {99, 100}, openDoc: {99, 90}})
	assert.Equal(t, 2, verdicts())
}

// A bound voice nothing can be held to leaves its place unjudged. The voice may
// hold word rules, so the terms there are not checked either.
func TestVoice_AnUnusableVoiceLeavesItsPlaceUnchecked(t *testing.T) {
	t.Run("the workspace does not hold it", func(t *testing.T) {
		leavesOpenUnchecked(t, newTwoVoices(t), "gone")
	})
	t.Run("one of its rules is invalid", func(t *testing.T) {
		v := newTwoVoices(t)
		broken := demanding("broken-voice", v.wsID)
		broken.Constraints = []coreprofile.Constraint{{ID: "c", Version: 1, Source: "legal", Statement: "No promises.", Kind: "unheard of"}}
		require.NoError(t, v.s.VoiceStore.CreateProfile(t.Context(), broken))
		leavesOpenUnchecked(t, v, broken.ID)
	})
}

// leavesOpenUnchecked binds the open collection to a voice nothing can be held
// to, and asserts what each surface makes of its translation.
func leavesOpenUnchecked(t *testing.T, v *twoVoices, voice string) {
	t.Helper()
	v.open.ConnectorConfig = map[string]string{coreprofile.PropertyProfileID: voice}
	require.NoError(t, v.cs.UpdateCollection(t.Context(), v.open))

	checks, err := v.s.checksAtPoint(t.Context(), v.projID, "main", openDoc, v.wsID, "rc", "fr")
	require.NoError(t, err)
	assert.Nil(t, checks.Voice)
	assert.NotEmpty(t, checks.VoiceUnresolved, "the checks at the place say the same")

	gate := testGate(t, v.s, v.project(t), v.wsID, "fr", "de")
	at := gate.voiceFor(openDoc, "fr")
	require.True(t, at.unusable)
	// There are no terms in German, so only the voice can govern there.
	assert.True(t, gate.termsGoverned(v.open.ID, "de"))
	assert.False(t, gate.termsGoverned(v.strict.ID, "de"))
	block := v.block(t, openDoc)
	assert.Equal(t, platstore.TermComplianceUnchecked, gate.compliance(t.Context(), block, openDoc, "fr"))
	gate = gate.withDeclared(coreprofile.RecipeTermRules{All: []coreprofile.TermRule{{Term: "Save", Replacement: "Enregistrer"}}})
	assert.Equal(t, platstore.TermComplianceViolation, gate.compliance(t.Context(), block, openDoc, "fr"),
		"a rule that can be read still finds its violation")

	stats, err := v.s.shipStats(t.Context(), v.project(t), "main", v.wsID)
	require.NoError(t, err)
	open := localeByCode(t, collByID(t, stats.CollectionStats, v.open.ID).Locales, "fr")
	assertNotChecked(t, open, 1, platstore.ComplianceBasisVoiceTerms)
	assert.Zero(t, open.CheckPendingBlocks, "no pass would change it")
	assert.Equal(t, platstore.ShipStatePending, open.ShipState)

	_, res := callApprovePassing(t, v.s, v.wsID, v.projID, v.userID, `{"dry_run":true}`)
	assert.Zero(t, res.Approved)
	assert.Equal(t, 1, res.SkippedTermsNotChecked)
	assert.Equal(t, 1, res.SkippedBelowVoiceBar)
}
