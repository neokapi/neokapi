package source

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host"
)

// A venue that refuses a source approval counts the refusal under a reason of
// its own and names no unit. The project then keeps its approval record, for
// a later push to carry, and retires the refused approvals of a translation
// that the same report names.
func TestRetireRefusedVerdicts_KeepsARefusedSourceApproval(t *testing.T) {
	for _, reason := range []string{venue.RefusedSourceApproval, venue.RefusedSeparationOfDuties} {
		t.Run(reason, func(t *testing.T) {
			a := &host.App{}
			defer a.Shutdown()
			c, _ := committedProject(t, a, approvedUnit("greeting", "en"), approvedUnit("greeting", "fr"))

			retired, err := c.retireRefusedVerdicts(t.Context(), &venue.PushGovernance{
				Refusals: []venue.DecisionRefusal{
					{Locale: "en", Kind: venue.VerdictApproval, Reason: reason, Count: 1},
					{Locale: "fr", Kind: venue.VerdictApproval, Reason: venue.RefusedNoReviewPermission, Count: 1},
				},
				UnitsTruncated: true,
			})
			require.NoError(t, err)
			assert.Equal(t, 1, retired, "the refused approval of the translation is retired")

			after, err := c.projectDecisions(t.Context())
			require.NoError(t, err)
			var verdicts []string
			for _, d := range after {
				if d.CarriesVerdict() {
					verdicts = append(verdicts, d.Variant)
				}
			}
			assert.Equal(t, []string{"en"}, verdicts,
				"the source approval is still the project's to send, and the translation's is not")
		})
	}
}

// tokenRefusalReport is the report a venue gives a push that an API token
// made and that carried one approved source and one approved Norwegian
// translation. It is the report the server's own test asserts, to the letter
// (bowrain/server, TestSyncPush_AnAPITokenCarriesNoApprovals).
const tokenRefusalReport = `{"refusals":[
	{"locale":"en","kind":"approval","reason":"an API token cannot record approvals: a person approves with their own sign-in","count":1},
	{"locale":"nb","kind":"approval","reason":"an API token cannot record approvals: a person approves with their own sign-in","count":1}
]}`

// projectFiles reads every file under root, by path.
func projectFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files[rel] = string(data)
		return nil
	}))
	return files
}

// A checkout that pushed with an API token keeps every approval the venue
// could not carry. Given the venue's report for such a push, the project
// retires nothing, its decisions are the ones it sent, and every file of the
// project is unchanged byte for byte, the committed record among them.
func TestRetireRefusedVerdicts_KeepsWhatATokenCouldNotCarry(t *testing.T) {
	a := &host.App{}
	defer a.Shutdown()
	c, _ := committedProject(t, a, approvedUnit("greeting", "en"), approvedUnit("greeting", "nb"))

	var report venue.PushGovernance
	require.NoError(t, json.Unmarshal([]byte(tokenRefusalReport), &report))
	require.Equal(t, venue.RefusedTokenApproval, report.Refusals[0].Reason,
		"the report is written in the reason the venue sends")

	sent, err := c.projectDecisions(t.Context())
	require.NoError(t, err)
	before := projectFiles(t, c.project.Root)
	recorded := false
	for _, body := range before {
		if strings.Contains(body, "greeting") && strings.Contains(body, venue.ReviewStateApproved) {
			recorded = true
		}
	}
	require.True(t, recorded, "the committed record of the approvals is among the files compared")

	retired, err := c.retireRefusedVerdicts(t.Context(), &report)
	require.NoError(t, err)
	assert.Zero(t, retired, "no record is retired")

	after, err := c.projectDecisions(t.Context())
	require.NoError(t, err)
	assert.Equal(t, sent, after, "the next push sends the same approvals")
	assert.Equal(t, before, projectFiles(t, c.project.Root), "no file of the project changed")
}

// A reviewer declined the approval of a source that the project still holds
// approved. The venue names the unit in the report of the next push, and the
// project drops its approval record, so the source is unapproved here too and
// the approval is not sent again. The approval of the translation stays.
func TestRetireRefusedVerdicts_DropsADeclinedSourceApproval(t *testing.T) {
	a := &host.App{}
	defer a.Shutdown()
	source := approvedUnit("greeting", "en")
	source.Status = ""
	source.SourceStatus = model.SourceStatusEstablished
	c, _ := committedProject(t, a, source, approvedUnit("greeting", "fr"))

	retired, err := c.retireRefusedVerdicts(t.Context(), &venue.PushGovernance{
		Refusals: []venue.DecisionRefusal{
			{Locale: "en", Kind: venue.VerdictApproval, Reason: venue.RefusedSourceApprovalDeclined, Count: 1},
		},
		Units: []venue.RefusedUnit{
			{ItemName: "locales/en.json", Unit: "greeting", Variant: "en", Reason: venue.RefusedSourceApprovalDeclined},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, retired)

	after, err := c.projectDecisions(t.Context())
	require.NoError(t, err)
	var variants []string
	for _, d := range after {
		variants = append(variants, d.Variant)
	}
	assert.Equal(t, []string{"fr"}, variants, "the declined source approval is gone, and the translation's stays")
}

// The push sends a decision under the key the venue files its block by, and
// the venue's report names the unit by that key. The project's record names
// it by the reader's key, and the declined approval it holds is still the one
// dropped.
func TestRetireRefusedVerdicts_ReadsAUnitByTheKeyThePushSent(t *testing.T) {
	a := &host.App{}
	defer a.Shutdown()
	source := approvedUnit("greeting", "en")
	source.Status = ""
	source.SourceStatus = model.SourceStatusEstablished
	c, _ := committedProject(t, a, source)
	c.venueUnits = map[[2]string][]string{{"locales/en.json", "u-0123456789abcdef"}: {"greeting"}}

	retired, err := c.retireRefusedVerdicts(t.Context(), &venue.PushGovernance{
		Refusals: []venue.DecisionRefusal{
			{Locale: "en", Kind: venue.VerdictApproval, Reason: venue.RefusedSourceApprovalDeclined, Count: 1},
		},
		Units: []venue.RefusedUnit{{ItemName: "locales/en.json", Unit: "u-0123456789abcdef", Variant: "en",
			Reason: venue.RefusedSourceApprovalDeclined}},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, retired)
	after, err := c.projectDecisions(t.Context())
	require.NoError(t, err)
	assert.Empty(t, after)
}

// Two reader keys resolved to one venue key, so the push sent two records
// under it. A report naming that key cannot say which record it is about, and
// the project keeps both.
func TestRetireRefusedVerdicts_KeepsRecordsAnAmbiguousKeyNames(t *testing.T) {
	a := &host.App{}
	defer a.Shutdown()
	first := approvedUnit("greeting", "en")
	first.Status, first.SourceStatus = "", model.SourceStatusEstablished
	second := approvedUnit("welcome", "en")
	second.Status, second.SourceStatus = "", model.SourceStatusEstablished
	c, _ := committedProject(t, a, first, second)
	c.venueUnits = map[[2]string][]string{{"locales/en.json", "u-0123456789abcdef"}: {"greeting", "welcome"}}

	retired, err := c.retireRefusedVerdicts(t.Context(), &venue.PushGovernance{
		Refusals: []venue.DecisionRefusal{
			{Locale: "en", Kind: venue.VerdictApproval, Reason: venue.RefusedSourceApprovalDeclined, Count: 1},
		},
		Units: []venue.RefusedUnit{{ItemName: "locales/en.json", Unit: "u-0123456789abcdef", Variant: "en",
			Reason: venue.RefusedSourceApprovalDeclined}},
	})
	require.NoError(t, err)
	assert.Zero(t, retired)
	after, err := c.projectDecisions(t.Context())
	require.NoError(t, err)
	assert.Len(t, after, 2, "both approval records stay")
}

// One record's reader key is the venue key, and another record's reader key
// resolves to the same venue key. Both are noted under it, so a report that
// names the key is seen to be ambiguous.
func TestKeyDecisions_NotesARecordWhoseKeyIsUnchanged(t *testing.T) {
	same := &model.Block{ID: "b1", Name: "greeting", Key: "greeting"}
	moved := &model.Block{ID: "b2", Name: "welcome", Key: "greeting"}
	s := &pushedSources{items: map[string]blockIndex{}}
	s.index("locales/en.json", []*model.Block{same, moved}, map[*model.Block]string{same: "greeting", moved: "welcome"})

	local := s.keyDecisions(t.Context(), []venue.UnitDecision{
		{ItemName: "locales/en.json", Unit: "greeting", Variant: "en"},
		{ItemName: "locales/en.json", Unit: "welcome", Variant: "en"},
	})
	assert.ElementsMatch(t, []string{"greeting", "welcome"}, local[[2]string{"locales/en.json", "greeting"}])
}

// A verdict the venue refused because it has no such edition stays in the
// project's record: the checkout has the translation, and a later push that
// carries it sends the verdict again.
func TestRetireRefusedVerdicts_KeepsAVerdictOnAnEditionTheVenueLacks(t *testing.T) {
	a := &host.App{}
	defer a.Shutdown()
	c, _ := committedProject(t, a, approvedUnit("greeting", "fr"))

	retired, err := c.retireRefusedVerdicts(t.Context(), &venue.PushGovernance{
		Refusals: []venue.DecisionRefusal{{Locale: "fr", Kind: venue.VerdictApproval, Reason: venue.RefusedUnheldEdition, Count: 1}},
		Units:    []venue.RefusedUnit{{ItemName: "locales/en.json", Unit: "greeting", Variant: "fr", Reason: venue.RefusedUnheldEdition}},
	})
	require.NoError(t, err)
	assert.Zero(t, retired)
	after, err := c.projectDecisions(t.Context())
	require.NoError(t, err)
	require.Len(t, after, 1)
	assert.True(t, after[0].CarriesVerdict(), "the approval is still the project's to send")
}
