package server

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// An approved translation into a region that lacks a word of the language is
// withheld and listed with the finding, and nothing about it changes. The ship
// check applies the same words as `kapi check` where two concepts have the same
// source word, and where both sides are the same language.
func TestShipCheck_WordsOfARegion(t *testing.T) {
	term := func(locale model.LocaleID, text string) termtypes.Term {
		return termtypes.Term{Locale: locale, Text: text, Status: model.TermPreferred}
	}
	store := termtypes.Concept{ID: "store", Terms: []termtypes.Term{term("en", "basket"), term("fr", "panier")}}
	quebec := termtypes.Concept{ID: "quebec", Terms: []termtypes.Term{term("en", "basket"), term("fr-CA", "chariot")}}
	british := termtypes.Concept{ID: "british", Terms: []termtypes.Term{term("en", "basket"), term("en-US", "cart")}}
	script := termtypes.Concept{ID: "script", Terms: []termtypes.Term{term("en", "basket"), {Locale: "zh-Hant", Text: "籃子", Status: model.TermForbidden}}}
	for _, tt := range []struct {
		name           string
		concepts       []termtypes.Concept
		source, target model.LocaleID
		text           string
		// missed is the title of the term mark on the text and found the message
		// of the finding on its wording, empty for none.
		missed, found string
	}{
		{"a word of the language is missing", []termtypes.Concept{store}, "en", "fr-CA", "Votre chariot est vide", "basket: panier", ""},
		{"a word of the language is there", []termtypes.Concept{store}, "en", "fr-CA", "Votre panier est vide", "", ""},
		{"a source text of a region", []termtypes.Concept{store}, "en-US", "fr", "Votre chariot est vide", "basket: panier", ""},

		{"two concepts for one source word, with the word of the region", []termtypes.Concept{store, quebec}, "en", "fr-CA", "Votre chariot est vide", "", ""},
		{"two concepts for one source word, with the word of the language", []termtypes.Concept{store, quebec}, "en", "fr-CA", "Votre panier est vide", "basket: chariot", ""},
		{"two concepts for one source word, in the language", []termtypes.Concept{store, quebec}, "en", "fr", "Votre panier est vide", "", ""},

		{"from en into en-US, a word of en-US is missing", []termtypes.Concept{british}, "en", "en-US", "Your basket has nothing in it", "basket: cart", ""},
		{"from en into en-US, a word of en-US is there", []termtypes.Concept{british}, "en", "en-US", "Your cart is empty", "", ""},
		{"from en into en-GB, a word of en is not required", []termtypes.Concept{british}, "en", "en-GB", "Your trolley is empty", "", ""},
		{"from en-US into en-GB, a word of en is not required", []termtypes.Concept{store}, "en-US", "en-GB", "Your trolley is empty", "", ""},

		{"a word of the script to avoid", []termtypes.Concept{script}, "en", "zh-Hant-TW", "您的籃子是空的", "", `"籃子"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s, wsID, _ := newRecheckHarness(t)
			tb, err := s.wsStores.termsOf(t.Context(), wsID)
			require.NoError(t, err)
			for _, c := range tt.concepts {
				require.NoError(t, tb.AddConcept(t.Context(), c))
			}
			b := &model.Block{ID: "b1", Translatable: true}
			b.SetSourceText("Your basket is empty")
			b.SetTargetText(tt.target, tt.text)
			b.StampTargetProvenance(tt.target, model.TargetStatusEstablished, model.Origin{Kind: model.OriginAI})
			proj := &platstore.Project{
				Name: "regions", WorkspaceID: wsID, DefaultSourceLanguage: tt.source,
				TargetLanguages: []model.LocaleID{tt.target}, Properties: map[string]string{},
			}
			require.NoError(t, s.ContentStore.CreateProject(t.Context(), proj))
			require.NoError(t, s.ContentStore.StoreItem(t.Context(), proj.ID, "main", &platstore.Item{Name: "app.txt", Format: "txt", ItemType: "file"}))
			require.NoError(t, s.ContentStore.StoreBlocksForItem(t.Context(), proj.ID, "main", "app.txt", []*model.Block{b}))

			stats, err := s.shipStats(t.Context(), proj, "main", wsID)
			require.NoError(t, err)
			language := localeByCode(t, stats.LocaleStats, string(tt.target))
			listed := readPassage(t, s, wsID, proj.ID, passage.Request{
				Ref: addressOf("app.txt", "", string(tt.target)), Extent: passage.ExtentDocument,
				Marks: []passage.MarkKind{passage.MarkTerm}, Only: &passage.Only{Standing: passage.StandingFailing},
			})
			if tt.missed == "" && tt.found == "" {
				assert.Zero(t, language.FailingChecks)
				assert.Equal(t, platstore.ShipStateEstablished, language.ShipState)
				assert.Equal(t, convergence.ShipStateEstablished, shipManifestFromStats(stats)[string(tt.target)].State)
				assert.Empty(t, listed.Units)
			} else {
				assert.Equal(t, 1, language.FailingChecks)
				assert.Equal(t, platstore.ShipStatePending, language.ShipState)
				assert.Equal(t, convergence.ShipStateWithheld, shipManifestFromStats(stats)[string(tt.target)].State)
				require.Len(t, listed.Units, 1)
				var missed, found string
				for _, m := range marksOf(listed, passage.MarkTerm) {
					switch {
					case !m.Fails:
					case m.State == string(passage.TermMissed):
						missed = m.Title
					default:
						found += m.Title
					}
				}
				assert.Equal(t, tt.missed, missed)
				if tt.found == "" {
					assert.Empty(t, found)
				} else {
					assert.Contains(t, found, tt.found)
				}
			}

			stored, err := s.ContentStore.GetBlocks(t.Context(), platstore.BlockQuery{ProjectID: proj.ID, Stream: "main"})
			require.NoError(t, err)
			require.Len(t, stored, 1)
			assert.Equal(t, tt.text, stored[0].Block.TargetText(tt.target))
			assert.Equal(t, model.TargetStatusEstablished, targetStatusOf(t, stored[0].Block, tt.target), "the approval stays")
		})
	}
}
