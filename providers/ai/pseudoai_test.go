package aiprovider

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/ai/prompt"
	"github.com/neokapi/neokapi/core/pseudo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func init() { SetPseudoAINoticeWriter(io.Discard) }

func quietPseudo(t *testing.T, opts PseudoAIOptions) *PseudoAIProvider {
	t.Helper()
	if opts.Latency == "" {
		opts.Latency = PseudoLatencyNone
	}
	if opts.Seed == 0 {
		opts.Seed = 7
	}
	return NewPseudoAIProviderWithOptions(Config{}, opts)
}

func TestPseudoAIIsRegistered(t *testing.T) {
	info, ok := ProviderInfoFor(PseudoAI)
	require.True(t, ok)
	assert.True(t, info.Local, "no content leaves the machine")
	assert.False(t, info.NeedsKey())
	p, err := NewProvider(PseudoAI, Config{})
	require.NoError(t, err)
	assert.Equal(t, PseudoAI, p.Name())
}

// Translate renders the real prompt and answers with the qpa transform of the
// source, inline codes and kept spans intact.
func TestPseudoAITranslateKeepsCodes(t *testing.T) {
	p := quietPseudo(t, PseudoAIOptions{})
	resp, err := p.Translate(t.Context(), TranslateRequest{
		Source:         `Save <b1>{count}</b1> files with [[kapi]] at %d%%`,
		SourceLanguage: "en",
		TargetLocale:   "qpa",
		PreserveTags:   true,
	})
	require.NoError(t, err)
	assert.Equal(t, PseudoAIModelName, resp.Model)
	got := resp.Translation
	assert.Equal(t, "Ṣạṿẹ <b1>{count}</b1> f̣ịḷẹṣ ẉịṭḥ [[kapi]] ạṭ %d%%", got, "no markers, no padding")
	for _, kept := range []string{"<b1>", "</b1>", "{count}", "[[kapi]]", "%d", "%%"} {
		assert.Contains(t, got, kept)
	}
	assert.Contains(t, got, "Ṣạṿẹ")
	assert.Contains(t, got, "f̣ịḷẹṣ", "combining dot below on f")
	assert.Positive(t, resp.Usage.InputTokens)
	assert.Positive(t, resp.Usage.OutputTokens)
}

func TestPseudoAIBatchSchema(t *testing.T) {
	p := quietPseudo(t, PseudoAIOptions{})
	payload := `{"segments":[{"id":"a","text":"Open file"},{"id":"b","text":"Close"}]}`
	resp, err := p.ChatStructured(t.Context(), []Message{TextMessage("user", payload)}, JSONSchema{Name: "batch_translations"})
	require.NoError(t, err)
	var out struct {
		Translations []struct{ ID, Text string } `json:"translations"`
	}
	require.NoError(t, json.Unmarshal([]byte(resp.Content), &out))
	require.Len(t, out.Translations, 2)
	assert.Equal(t, "a", out.Translations[0].ID)
	assert.Equal(t, PseudoAITranslate("Open file"), out.Translations[0].Text)
	assert.Equal(t, "Open file", pseudo.Unaccent(out.Translations[0].Text))
}

// A check or voice schema gets a neutral result: the run shows the check path
// working and invents no finding.
func TestPseudoAINeutralForChecks(t *testing.T) {
	p := quietPseudo(t, PseudoAIOptions{})
	schema := JSONSchema{Name: "voice_findings", Schema: map[string]any{
		"type": "object",
		"properties": map[string]any{
			"findings": map[string]any{"type": "array"},
			"score":    map[string]any{"type": "number"},
		},
	}}
	resp, err := p.ChatStructured(t.Context(), []Message{TextMessage("user", "check this")}, schema)
	require.NoError(t, err)
	assert.JSONEq(t, `{"findings":[],"score":0}`, resp.Content)
}

func TestPseudoAISingleChatUsesMeta(t *testing.T) {
	p := quietPseudo(t, PseudoAIOptions{})
	ctx := prompt.WithMeta(t.Context(), prompt.Meta{ID: prompt.IDTranslateSingle})
	resp, err := p.Chat(ctx, []Message{TextMessage("user", "Hello")})
	require.NoError(t, err)
	assert.Equal(t, PseudoAITranslate("Hello"), resp.Content)

	resp, err = p.Chat(t.Context(), []Message{TextMessage("user", "Hello")})
	require.NoError(t, err)
	assert.Contains(t, resp.Content, "no language model ran")
}

// A term the prompt names as do-not-translate stays as the source writes it,
// in every reply shape, as a model given the prompt is asked to keep it. The
// match is a whole word in any casing, so "Kapi" in a title and "kapi.yaml"
// keep the name and a longer word that starts with it is accented.
func TestPseudoAIKeepsDoNotTranslateTerms(t *testing.T) {
	p := quietPseudo(t, PseudoAIOptions{})
	keep := []string{"kapi", "Kapi Desktop"}
	source := "Open Kapi Desktop, run kapi up, edit kapi.yaml; kapitan"

	ctx := prompt.WithMeta(t.Context(), prompt.Meta{ID: prompt.IDTranslateSingle, DoNotTranslate: keep})
	resp, err := p.Chat(ctx, []Message{TextMessage("user", source)})
	require.NoError(t, err)
	single := resp.Content
	assert.Contains(t, single, "Kapi Desktop")
	assert.Contains(t, single, "kapi "+pseudo.Accent("up", pseudo.Below))
	assert.Contains(t, single, "kapi."+pseudo.Accent("yaml", pseudo.Below))
	assert.Contains(t, single, pseudo.Accent("kapitan", pseudo.Below), "a longer word is prose")
	assert.Equal(t, source, pseudo.Unaccent(single))

	resp, err = p.ChatStructured(ctx, []Message{TextMessage("user", source)}, JSONSchema{Name: "translation"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"translation":`+strconvQuote(single)+`}`, resp.Content)

	batchCtx := prompt.WithMeta(t.Context(), prompt.Meta{ID: prompt.IDTranslateBatch, DoNotTranslate: keep})
	payload, err := json.Marshal(map[string]any{"segments": []map[string]string{{"id": "a", "text": source}}})
	require.NoError(t, err)
	resp, err = p.ChatStructured(batchCtx, []Message{TextMessage("user", string(payload))}, JSONSchema{Name: "batch_translations"})
	require.NoError(t, err)
	var out struct {
		Translations []struct{ ID, Text string } `json:"translations"`
	}
	require.NoError(t, json.Unmarshal([]byte(resp.Content), &out))
	require.Len(t, out.Translations, 1)
	assert.Equal(t, single, out.Translations[0].Text)

	assert.Equal(t, PseudoAITranslate(source), pseudoAITranslate(source, nil), "no terms: everything is accented")
	assert.NotContains(t, PseudoAITranslate(source), "kapi ")
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// The spend-limit refusal is the error class a real provider returns, so the
// classifiers that pause runs on an exhausted account read it the same way.
func TestPseudoAIQuotaExhausted(t *testing.T) {
	p := quietPseudo(t, PseudoAIOptions{QuotaExhausted: true})
	_, err := p.Translate(t.Context(), TranslateRequest{Source: "Hello", TargetLocale: "qpa"})
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, 429, apiErr.Status)
	msg := strings.ToLower(err.Error())
	assert.Contains(t, msg, "insufficient_quota")
	assert.Contains(t, msg, "error 429")
}

func TestPseudoAIInjectedFailureRates(t *testing.T) {
	p := quietPseudo(t, PseudoAIOptions{RateLimitRate: 0.2, ServerErrorRate: 0.1, Seed: 42})
	counts := map[int]int{}
	const n = 5000
	for range n {
		_, err := p.Chat(t.Context(), []Message{TextMessage("user", "x")})
		if apiErr, ok := errors.AsType[*APIError](err); ok {
			counts[apiErr.Status]++
		} else {
			require.NoError(t, err)
			counts[200]++
		}
	}
	assert.InDelta(t, 0.2, float64(counts[429])/n, 0.03)
	assert.InDelta(t, 0.1, float64(counts[503])/n, 0.03)
}

func TestPseudoAISeedIsReproducible(t *testing.T) {
	a := quietPseudo(t, PseudoAIOptions{Latency: PseudoLatencyRealistic, Seed: 9})
	b := quietPseudo(t, PseudoAIOptions{Latency: PseudoLatencyRealistic, Seed: 9})
	for range 20 {
		ta, ra := a.timing()
		tb, rb := b.timing()
		assert.Equal(t, ta, tb)
		assert.Equal(t, ra, rb)
	}
}

func TestPseudoAIRPMLimit(t *testing.T) {
	p := quietPseudo(t, PseudoAIOptions{RPM: 3})
	for range 3 {
		_, err := p.Chat(t.Context(), []Message{TextMessage("user", "x")})
		require.NoError(t, err)
	}
	_, err := p.Chat(t.Context(), []Message{TextMessage("user", "x")})
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, 429, apiErr.Status)
	assert.Contains(t, err.Error(), "rate_limit_exceeded")
}

// Six calls against two slots: two run at once, and the semaphore admits no
// third while both are held.
func TestPseudoAIConcurrencyLimit(t *testing.T) {
	p := quietPseudo(t, PseudoAIOptions{Concurrency: 2})
	entered := make(chan struct{})
	release := make(chan struct{})
	var inFlight, peak atomic.Int32
	p.sleep = func(ctx context.Context, _ time.Duration) error {
		n := inFlight.Add(1)
		for {
			old := peak.Load()
			if n <= old || peak.CompareAndSwap(old, n) {
				break
			}
		}
		entered <- struct{}{}
		<-release
		inFlight.Add(-1)
		return nil
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			_, _ = p.Chat(context.Background(), []Message{TextMessage("user", "x")})
		})
	}
	<-entered
	<-entered
	assert.Equal(t, int32(2), inFlight.Load(), "two calls hold both slots")
	assert.Len(t, p.slots, 2)

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	for {
		select {
		case <-entered:
		case release <- struct{}{}:
		case <-done:
			assert.Equal(t, int32(2), peak.Load())
			return
		}
	}
}

func TestPseudoAIStreamEmitsChunks(t *testing.T) {
	p := quietPseudo(t, PseudoAIOptions{})
	ctx := prompt.WithMeta(t.Context(), prompt.Meta{ID: prompt.IDTranslateSingle})
	var chunks []string
	var done ChatStreamEvent
	resp, err := p.ChatStream(ctx, []Message{TextMessage("user", "Save all changes now")}, func(e ChatStreamEvent) {
		if e.Type == StreamEventContent {
			chunks = append(chunks, e.Content)
		} else {
			done = e
		}
	})
	require.NoError(t, err)
	assert.Greater(t, len(chunks), 1)
	assert.Equal(t, resp.Content, strings.Join(chunks, ""))
	assert.Equal(t, PseudoAIModelName, done.Model)
}

func TestPseudoAICancelStopsTheWait(t *testing.T) {
	p := quietPseudo(t, PseudoAIOptions{Latency: PseudoLatencyRealistic})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := p.Chat(ctx, []Message{TextMessage("user", "x")})
	assert.ErrorIs(t, err, context.Canceled)
}

func TestParsePseudoAIOptions(t *testing.T) {
	o, err := ParsePseudoAIOptions("pseudo-ai://?latency=fast&seed=3&concurrency=4&rpm=60&rate_limit=0.05&server_error=0.01&quota_exhausted=true")
	require.NoError(t, err)
	assert.Equal(t, PseudoAIOptions{
		Latency: PseudoLatencyFast, Seed: 3, Concurrency: 4, RPM: 60,
		RateLimitRate: 0.05, ServerErrorRate: 0.01, QuotaExhausted: true,
	}, o)

	_, err = ParsePseudoAIOptions("latency=slow")
	require.ErrorContains(t, err, "latency")
	_, err = ParsePseudoAIOptions("rate_limit=2")
	require.ErrorContains(t, err, "between 0 and 1")
	_, err = ParsePseudoAIOptions("colour=blue")
	require.ErrorContains(t, err, "unknown option")
}

// A config option string that does not parse fails every call, rather than
// running with settings nobody asked for.
func TestPseudoAIBadOptionsFailCalls(t *testing.T) {
	t.Setenv(PseudoAIOptionsEnv, "")
	p := NewPseudoAIProvider(Config{BaseURL: "latency=slow"})
	_, err := p.Chat(t.Context(), []Message{TextMessage("user", "x")})
	assert.ErrorContains(t, err, "latency")
}

func TestPseudoAIEnvOverridesConfig(t *testing.T) {
	t.Setenv(PseudoAIOptionsEnv, "latency=none")
	p := NewPseudoAIProvider(Config{BaseURL: "latency=fast&seed=5"})
	assert.Equal(t, PseudoLatencyNone, p.Options().Latency)
	assert.Equal(t, uint64(5), p.Options().Seed)
}

// The realistic model reproduces the production percentiles it was fitted to
// (pseudoai_calibration.go), within the error of the fit.
func TestPseudoAILatencyMatchesCalibration(t *testing.T) {
	p := quietPseudo(t, PseudoAIOptions{Latency: PseudoLatencyRealistic, Seed: 11})
	sample := func(tokens int) (p50, p95 float64) {
		const n = 20000
		d := make([]float64, n)
		for i := range d {
			ttft, per := p.timing()
			d[i] = (ttft + time.Duration(tokens)*per).Seconds()
		}
		sort.Float64s(d)
		return d[n/2], d[n*95/100]
	}
	p50, p95 := sample(60)
	assert.InDelta(t, 3.34, p50, 0.3, "single block p50")
	assert.InDelta(t, 9.38, p95, 0.8, "single block p95")
	p50, p95 = sample(1200)
	assert.InDelta(t, 23.2, p50, 1.5, "batch p50")
	assert.InDelta(t, 50.6, p95, 3.0, "batch p95")
}
