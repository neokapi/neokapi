package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/platformconfig"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// costlyDemo is a metered offline provider whose requests use far more tokens than
// their text suggests.
const costlyDemo aiprovider.ProviderID = "costly-demo"

const costlyCallTokens = 40_000

func init() {
	aiprovider.RegisterProvider(aiprovider.ProviderInfo{Name: costlyDemo, Label: "Costly demo (tests)", Keyless: true},
		func(cfg aiprovider.Config) aiprovider.LLMProvider {
			return costlyProvider{aiprovider.NewDemoProvider(cfg)}
		})
}

type costlyProvider struct{ *aiprovider.DemoProvider }

func (costlyProvider) Name() aiprovider.ProviderID { return costlyDemo }

func (p costlyProvider) ChatStructured(ctx context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	resp, err := p.DemoProvider.ChatStructured(ctx, messages, schema)
	if err == nil {
		resp.Usage = aiprovider.TokenUsage{InputTokens: costlyCallTokens}
	}
	return resp, err
}

// The direct translation of a file starts when its estimate fits the credits that are
// left, and stops when it has used 50,000 more than that.
func TestAITranslate_StaysNearTheBalance(t *testing.T) {
	const count = 100
	call := func(t *testing.T, provider aiprovider.ProviderID, words int, credits int64) (code int, message string, translated int, balance int64) {
		t.Helper()
		s, cs, pid := seedTwoDocuments(t)
		s.PlatformConfig = platformconfig.NewInMemoryService(platformconfig.Defaults{AIProvider: string(provider)}, nil)
		s.latestProviderConfig = noKey
		blocks := make([]*model.Block, 0, count)
		for i := range count {
			blocks = append(blocks, model.NewBlock(fmt.Sprintf("long-%d", i), fmt.Sprintf("Sentence %d %s", i, strings.Repeat("harbour ", words))))
		}
		require.NoError(t, cs.StoreBlocksForItem(t.Context(), pid, "main", "docs/long.md", blocks))
		ledger, err := billing.NewPgBillingStore(pgtest.NewTestDB(t))
		require.NoError(t, err)
		require.NoError(t, ledger.GrantCredits(t.Context(), "ws-1", credits, billing.SourcePurchased))
		s.BillingStore, s.BillingHooks = ledger, &billing.UsageHooks{Store: ledger}

		rec, err := editorCall(t, s, http.MethodPost, pid, "/", `{"item":"docs/long.md","target_locale":"fr","batch_size":10,"concurrency":1}`, onPlanTeam(s.HandleAITranslate))
		require.NoError(t, err)
		balance, err = ledger.CheckCredits(t.Context(), "ws-1")
		require.NoError(t, err)
		_, left, _, err := ledger.ReserveWithin(t.Context(), "ws-1", "next", 1, billing.MaxPastBalance)
		require.NoError(t, err)
		assert.Equal(t, balance, left, "credits stay reserved")
		if rec.Code != http.StatusOK {
			message = decodeJSON[ErrorResponse](t, rec).Error
		}
		return rec.Code, message, translatedInFrench(t, cs, pid), balance
	}

	t.Run("a file that fits", func(t *testing.T) {
		code, _, translated, balance := call(t, costlyDemo, 1, 1_000_000)
		assert.Equal(t, http.StatusOK, code)
		assert.Equal(t, count, translated)
		assert.EqualValues(t, 1_000_000-count/10*costlyCallTokens, balance)
	})
	t.Run("a file that is too large", func(t *testing.T) {
		code, message, translated, balance := call(t, costlyDemo, 100, 10_000)
		assert.Equal(t, http.StatusTooManyRequests, code)
		assert.Equal(t, "this needs about 93,000 AI credits, and the workspace has 10,000 left", message)
		assert.Zero(t, translated)
		assert.EqualValues(t, 10_000, balance)
	})
	t.Run("a file that uses more than its estimate", func(t *testing.T) {
		code, message, translated, balance := call(t, costlyDemo, 1, 10_000)
		assert.Equal(t, http.StatusTooManyRequests, code)
		assert.Equal(t, "the workspace is out of AI credits, and 20 of 100 blocks have a translation now", message)
		assert.Equal(t, 20, translated, "the finished blocks are kept")
		assert.EqualValues(t, 10_000-2*costlyCallTokens, balance)
	})
}

// translatedInFrench counts the blocks of docs/long.md that have a translation.
func translatedInFrench(t *testing.T, cs *bstore.PostgresStore, pid string) int {
	t.Helper()
	n := 0
	for source, sb := range storedTexts(t, cs, pid) {
		if strings.HasPrefix(source, "Sentence") && sb.Block.TargetText("fr") != "" {
			n++
		}
	}
	return n
}
