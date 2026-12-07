package jobs

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// leakyTestProvider names a stand-in for the platform AI that answers every
// segment with its reasoning written beside the translation: the reply that
// was stored for ListCapRow.
const leakyTestProvider aiprovider.ProviderID = "leaky-test"

const leakyReply = "Sélecteur de couleur\n\nWait, let me re-check the wording.\n\nSélecteur de couleurs"

var registerLeakyProvider sync.Once

func useLeakyProvider() string {
	registerLeakyProvider.Do(func() {
		aiprovider.RegisterProvider(aiprovider.ProviderInfo{Name: leakyTestProvider, Label: "Leaky test", Local: true},
			func(aiprovider.Config) aiprovider.LLMProvider {
				mock := aiprovider.NewMockProvider()
				mock.TranslateFunc = func(context.Context, aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
					return &aiprovider.TranslateResponse{Translation: leakyReply}, nil
				}
				mock.ChatStructuredFunc = func(_ context.Context, messages []aiprovider.Message, _ aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
					var in struct {
						Segments []struct {
							ID string `json:"id"`
						} `json:"segments"`
					}
					if err := json.Unmarshal([]byte(messages[len(messages)-1].Text()), &in); err != nil {
						return nil, err
					}
					type entry struct {
						ID   string `json:"id"`
						Text string `json:"text"`
					}
					var out struct {
						Translations []entry `json:"translations"`
					}
					for _, s := range in.Segments {
						out.Translations = append(out.Translations, entry{ID: s.ID, Text: leakyReply})
					}
					b, err := json.Marshal(out)
					if err != nil {
						return nil, err
					}
					return &aiprovider.ChatResponse{Content: string(b)}, nil
				}
				return mock
			})
	})
	return string(leakyTestProvider)
}

// A model that writes its reasoning beside the translation gets no draft
// stored: the job finishes, the owed units keep what they held, none of them
// is marked as drafted, and the next job owes them again.
func TestWorker_LeakedReasoningIsNeverStored(t *testing.T) {
	f := newBasisFixture(t)
	leaky := useLeakyProvider()

	first := f.runTranslation(t, f.projectID, "job-leak-1", leaky)
	require.Positive(t, first.TotalBlocks)

	for src, sb := range f.storedFor(t) {
		got := sb.Block.TargetText("fr")
		assert.False(t, strings.Contains(got, "Wait"), "%s: leaked reasoning stored as %q", src, got)
	}
	_, mark := draftMark(t, f, "stale")
	assert.Empty(t, mark, "a refused draft is no draft, so the unit is not marked as drafted")

	second := f.runTranslation(t, f.projectID, "job-leak-2", leaky)
	assert.Equal(t, first.TotalBlocks, second.TotalBlocks, "the units stay owed")
}
