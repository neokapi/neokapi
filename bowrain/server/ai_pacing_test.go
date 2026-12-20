package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v5"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/airate"
	"github.com/neokapi/neokapi/bowrain/credentials"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// A person's translations in the editor are paced under the platform key's
// limits, the same limiter a job's chunks wait on. Past the key's requests
// per minute, a translation waits for its turn and then succeeds.
func TestEditorAITranslate_IsPacedUnderTheKeysLimits(t *testing.T) {
	ctx := t.Context()
	cs, voiceCtx, _ := editorVoiceContextFixture(t)
	t.Setenv("KAPI_PSEUDO_AI", "latency=none")

	// 30 requests a minute: one every 2.2 s at the limiter's headroom, after
	// a burst of one second.
	db := pgtest.NewTestDB(t)
	s := &Server{wsStores: &workspaceStores{pgDB: db}}
	s.PaceAICalls(airate.Limits{RPM: 30})
	t.Cleanup(func() { airate.Use(nil) })
	platform := jobs.PlatformProviderConfig{Provider: "pseudo-ai", Model: "pseudo"}

	start := time.Now()
	for _, locale := range []string{"fr", "de", "es"} {
		stats, err := editorAITranslate(ctx, cs, commitFor(t, cs, "p1"), nil, nil, "p1", "main", "hello.txt",
			TranslateRequest{TargetLocale: locale}, nil, "ws-1", "acme", platform, voiceCtx, jobs.PseudoAIAccess{})
		require.NoError(t, err, locale)
		assert.Equal(t, 1, stats.TranslatedBlocks, locale)
	}
	elapsed := time.Since(start)

	var key string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT key FROM ai_rate_limits`).Scan(&key))
	assert.Equal(t, airate.PlatformKey("pseudo-ai", "pseudo"), key, "the editor's calls are paced under the platform key")
	assert.GreaterOrEqual(t, elapsed, 3*time.Second, "the third translation waited for the key's pace")
}

// A provider built from a key without a saved config (a key in the request,
// or one from a credentials file) is paced under that key. A check of a key
// is not paced, so its answer comes back at once.
func TestCredentialProviders_ArePacedUnderTheirKey(t *testing.T) {
	ctx := t.Context()
	t.Setenv("KAPI_PSEUDO_AI", "latency=none")
	db := pgtest.NewTestDB(t)
	s := &Server{wsStores: &workspaceStores{pgDB: db}}
	s.PaceAICalls(airate.Limits{})
	t.Cleanup(func() { airate.Use(nil) })
	cfg := credentials.ProviderConfig{ProviderType: "pseudo-ai", Model: "pseudo", BaseURL: "latency=none"}
	keys := func() []string {
		rows, err := db.QueryContext(ctx, `SELECT key FROM ai_rate_limits ORDER BY key`)
		require.NoError(t, err)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var k string
			require.NoError(t, rows.Scan(&k))
			out = append(out, k)
		}
		require.NoError(t, rows.Err())
		return out
	}
	msg := []aiprovider.Message{aiprovider.TextMessage(aiprovider.RoleUser, "Hello")}

	probe, err := credentials.NewProbeFromConfig(cfg, "sk-one")
	require.NoError(t, err)
	_, err = probe.Chat(ctx, msg)
	require.NoError(t, err)
	assert.Empty(t, keys(), "a check of a key is not paced")

	for _, apiKey := range []string{"sk-one", "sk-one", "sk-two"} {
		prov, err := credentials.NewProviderFromConfig(cfg, apiKey)
		require.NoError(t, err)
		_, err = prov.Chat(ctx, msg)
		require.NoError(t, err)
	}
	assert.ElementsMatch(t, []string{
		airate.CredentialKey("pseudo-ai", "sk-one", "latency=none"),
		airate.CredentialKey("pseudo-ai", "sk-two", "latency=none"),
	}, keys(), "each key is paced under a key of its own")
	for _, k := range keys() {
		assert.NotContains(t, k, "sk-", "the key itself is not stored")
	}
}

// A person's translation in the editor on a key paused past the request's
// wait budget is answered 429 with the pause as Retry-After, at once, and
// nothing is translated. The same translation run as a job waits the pause
// out (TestEditorAITranslate_IsPacedUnderTheKeysLimits waits without a budget).
func TestEditorAITranslate_OnABusyKeyIsAnswered429(t *testing.T) {
	ctx := t.Context()
	cs, voiceCtx, _ := editorVoiceContextFixture(t)
	t.Setenv("KAPI_PSEUDO_AI", "latency=none")
	db := pgtest.NewTestDB(t)
	s := &Server{wsStores: &workspaceStores{pgDB: db}}
	s.PaceAICalls(airate.Limits{})
	t.Cleanup(func() { airate.Use(nil) })
	platform := jobs.PlatformProviderConfig{Provider: "pseudo-ai", Model: "pseudo"}
	_, err := db.ExecContext(ctx,
		`INSERT INTO ai_rate_limits (key, backoff_until) VALUES ($1, clock_timestamp() + interval '40 seconds')`,
		airate.PlatformKey("pseudo-ai", "pseudo"))
	require.NoError(t, err)

	e := echo.New()
	e.Use(aiWaitBudget())
	e.POST("/translate", func(c *echo.Context) error {
		stats, err := editorAITranslate(c.Request().Context(), cs, commitFor(t, cs, "p1"), nil, nil, "p1", "main",
			"hello.txt", TranslateRequest{TargetLocale: "fr"}, nil, "ws-1", "acme", platform, voiceCtx, jobs.PseudoAIAccess{})
		if err != nil {
			return serverErr(c, err)
		}
		return c.JSON(http.StatusOK, stats)
	})

	start := time.Now()
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodPost, "/translate", nil))
	elapsed := time.Since(start)

	require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
	assert.Contains(t, []string{"39", "40"}, rec.Header().Get("Retry-After"), "the wait is the key's pause")
	assert.Contains(t, rec.Body.String(), `"error":"rate_limited"`)
	assert.Less(t, elapsed, interactiveAIWait, "the request did not wait for a pause it cannot outlast")
}
