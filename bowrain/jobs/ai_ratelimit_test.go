package jobs

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neokapi/neokapi/bowrain/testutil/pgtest"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// slowProvider answers after a pause, counts the calls in flight, and
// refuses the first throttle calls with the given error.
type slowProvider struct {
	aiprovider.LLMProvider
	pause    time.Duration
	inflight atomic.Int32
	peak     atomic.Int32
	calls    atomic.Int32
	throttle atomic.Int32
	refusal  error
}

func (p *slowProvider) Name() aiprovider.ProviderID { return "slow" }

func (p *slowProvider) Chat(ctx context.Context, _ []aiprovider.Message) (*aiprovider.ChatResponse, error) {
	p.calls.Add(1)
	n := p.inflight.Add(1)
	defer p.inflight.Add(-1)
	for {
		peak := p.peak.Load()
		if n <= peak || p.peak.CompareAndSwap(peak, n) {
			break
		}
	}
	if p.throttle.Add(-1) >= 0 {
		return nil, p.refusal
	}
	select {
	case <-time.After(p.pause):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return &aiprovider.ChatResponse{Content: "ok", Usage: aiprovider.TokenUsage{InputTokens: 10, OutputTokens: 5}}, nil
}

func chatMsg() []aiprovider.Message {
	return []aiprovider.Message{aiprovider.TextMessage(aiprovider.RoleUser, "Translate this sentence.")}
}

// Two limiters over one database stand for two worker tasks: the cap on
// calls in flight holds across both.
func TestAIRateLimiter_ConcurrencyHoldsAcrossTasks(t *testing.T) {
	db := pgtest.NewTestDB(t)
	prov := &slowProvider{pause: 100 * time.Millisecond}
	limits := RateLimits{Concurrency: 3}
	taskA := NewAIRateLimiter(db, RateLimits{})
	taskB := NewAIRateLimiter(db, RateLimits{})

	var wg sync.WaitGroup
	for i := range 12 {
		l := taskA
		if i%2 == 1 {
			l = taskB
		}
		lp := &limitedProvider{LLMProvider: prov, l: l, key: "byo:conc", providerType: "slow", source: "byo", limits: limits}
		wg.Go(func() {
			_, err := lp.Chat(t.Context(), chatMsg())
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	assert.EqualValues(t, 12, prov.calls.Load())
	assert.LessOrEqual(t, prov.peak.Load(), int32(3), "never more calls in flight than the key allows")
	assert.GreaterOrEqual(t, prov.peak.Load(), int32(2), "the calls ran side by side")

	var leases int
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM ai_rate_leases`).Scan(&leases))
	assert.Zero(t, leases, "every slot is given back")
}

// The request pace holds across tasks: past the burst, calls are spaced at
// the key's interval, whichever task sends them.
func TestAIRateLimiter_RequestsArePaced(t *testing.T) {
	db := pgtest.NewTestDB(t)
	prov := &slowProvider{}
	limits := RateLimits{RPM: 600} // one call per 111 ms with the headroom
	tasks := []*AIRateLimiter{NewAIRateLimiter(db, RateLimits{}), NewAIRateLimiter(db, RateLimits{})}

	start := time.Now()
	var wg sync.WaitGroup
	for i := range 20 {
		lp := &limitedProvider{LLMProvider: prov, l: tasks[i%2], key: "byo:pace", providerType: "slow", source: "byo", limits: limits}
		wg.Go(func() {
			_, err := lp.Chat(t.Context(), chatMsg())
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	// The one-second burst admits about nine at once; the other eleven
	// follow at 111 ms each.
	assert.GreaterOrEqual(t, time.Since(start), time.Second, "calls past the burst wait for the pace")
}

// A key's own row overrides its defaults, which is how an operator gives one
// provider config the limits of its account.
func TestAIRateLimiter_RowOverridesTheDefault(t *testing.T) {
	db := pgtest.NewTestDB(t)
	_, err := db.ExecContext(t.Context(), `INSERT INTO ai_rate_limits (key, concurrency) VALUES ('byo:override', 1)`)
	require.NoError(t, err)
	prov := &slowProvider{pause: 50 * time.Millisecond}
	lp := &limitedProvider{LLMProvider: prov, l: NewAIRateLimiter(db, RateLimits{}), key: "byo:override",
		providerType: "slow", source: "byo", limits: RateLimits{Concurrency: 10}}

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			_, err := lp.Chat(t.Context(), chatMsg())
			assert.NoError(t, err)
		})
	}
	wg.Wait()
	assert.EqualValues(t, 1, prov.peak.Load())
}

// A rate-limit refusal is waited out and sent again, and the pause it opens
// holds the key for every caller.
func TestAIRateLimiter_ThrottleIsWaitedOut(t *testing.T) {
	db := pgtest.NewTestDB(t)
	prov := &slowProvider{refusal: &aiprovider.APIError{Provider: "openai", Status: 429,
		Body: `{"error":{"message":"Rate limit reached for requests. Please try again in 150ms.","code":"rate_limit_exceeded"}}`}}
	prov.throttle.Store(2)
	lp := &limitedProvider{LLMProvider: prov, l: NewAIRateLimiter(db, RateLimits{}), key: "byo:throttle",
		providerType: "slow", source: "byo", limits: RateLimits{RPM: 6000}}

	start := time.Now()
	resp, err := lp.Chat(t.Context(), chatMsg())
	require.NoError(t, err, "a rate limit is no failure")
	assert.Equal(t, "ok", resp.Content)
	assert.EqualValues(t, 3, prov.calls.Load(), "two refusals, then the answer")
	assert.GreaterOrEqual(t, time.Since(start), 300*time.Millisecond, "each refusal paused for the wait it named")

	var streak int
	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT throttle_streak FROM ai_rate_limits WHERE key = 'byo:throttle'`).Scan(&streak))
	assert.Zero(t, streak, "a success ends the run of refusals")
}

// With no wait named, the pause doubles with each refusal in a row.
func TestAIRateLimiter_ThrottleWithoutRetryAfterBacksOff(t *testing.T) {
	db := pgtest.NewTestDB(t)
	l := NewAIRateLimiter(db, RateLimits{})
	key := "byo:backoff"
	g, _, err := l.acquire(t.Context(), key, RateLimits{}, 10)
	require.NoError(t, err)
	l.release(t.Context(), key, RateLimits{}, g, 10, true, 0)
	g, _, err = l.acquire(t.Context(), key, RateLimits{}, 10)
	require.NoError(t, err)
	l.release(t.Context(), key, RateLimits{}, g, 10, true, 0)

	var pause time.Duration
	var secs float64
	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT EXTRACT(EPOCH FROM backoff_until - clock_timestamp()) FROM ai_rate_limits WHERE key = $1`, key).Scan(&secs))
	pause = time.Duration(secs * float64(time.Second))
	assert.Greater(t, pause, time.Second, "the second refusal in a row pauses two seconds")
	assert.LessOrEqual(t, pause, 2*time.Second)
}

// An exhausted quota is not a rate limit: it goes back to the job at once.
func TestAIRateLimiter_QuotaExhaustedIsNotRetried(t *testing.T) {
	db := pgtest.NewTestDB(t)
	prov := &slowProvider{refusal: &aiprovider.APIError{Provider: "openai", Status: 429,
		Body: `{"error":{"type":"insufficient_quota"}}`}}
	prov.throttle.Store(5)
	lp := &limitedProvider{LLMProvider: prov, l: NewAIRateLimiter(db, RateLimits{}), key: "byo:quota",
		providerType: "slow", source: "byo"}

	_, err := lp.Chat(t.Context(), chatMsg())
	var apiErr *aiprovider.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.EqualValues(t, 1, prov.calls.Load())
}

// A wait ends with the caller's context, so a draining job is not held.
func TestAIRateLimiter_WaitEndsWithTheContext(t *testing.T) {
	db := pgtest.NewTestDB(t)
	_, err := db.ExecContext(t.Context(),
		`INSERT INTO ai_rate_limits (key, backoff_until) VALUES ('byo:paused', clock_timestamp() + interval '1 hour')`)
	require.NoError(t, err)
	l := NewAIRateLimiter(db, RateLimits{})
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, _, err = l.acquire(ctx, "byo:paused", RateLimits{}, 1)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestThrottleOf(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		throttled bool
		wait      time.Duration
	}{
		{"nil", nil, false, 0},
		{"openai seconds", errors.New("openai: API error 429: Rate limit reached. Please try again in 1.5s."), true, 1500 * time.Millisecond},
		{"openai ms", errors.New("openai: API error 429: rate_limit_exceeded, try again in 20ms"), true, 20 * time.Millisecond},
		{"azure", errors.New("azureopenai: API error 429: Please retry after 7 seconds."), true, 7 * time.Second},
		{"capped", errors.New("error 429: rate limit, retry after 600 seconds"), true, maxThrottleBackoff},
		// The wait a provider's Retry-After header names, on its typed error.
		{"header wait", rateLimited(3 * time.Second), true, 3 * time.Second},
		{"header wait of an hour is capped", rateLimited(time.Hour), true, maxThrottleBackoff},
		// A date in the header arrives as the wait until it (aiprovider).
		{"header date tomorrow is capped", rateLimited(24 * time.Hour), true, maxThrottleBackoff},
		{"no wait named", errors.New("anthropic: API error 429: rate_limit_error"), true, 0},
		{"quota", errors.New("openai: API error 429: insufficient_quota"), false, 0},
		{"server error", errors.New("openai: API error 503: overloaded"), false, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			throttled, wait := throttleOf(c.err)
			assert.Equal(t, c.throttled, throttled)
			assert.Equal(t, c.wait, wait)
		})
	}
}

// rateLimited is a provider's 429 whose Retry-After header named wait.
func rateLimited(wait time.Duration) error {
	return fmt.Errorf("translate chunk: %w", &aiprovider.APIError{
		Provider: "anthropic", Status: 429,
		Body: `{"type":"error","error":{"type":"rate_limit_error"}}`, Wait: wait,
	})
}

func TestGCRA(t *testing.T) {
	now := time.Unix(1000, 0)
	tat, wait := gcra(now.Add(-time.Hour), now, 100*time.Millisecond, time.Second)
	assert.Zero(t, wait)
	assert.Equal(t, now.Add(100*time.Millisecond), tat, "a key idle for an hour starts from now")

	_, wait = gcra(now.Add(1500*time.Millisecond), now, 100*time.Millisecond, time.Second)
	assert.Equal(t, 500*time.Millisecond, wait, "past the burst, wait for the pace")

	tat, wait = gcra(now, now, 0, time.Second)
	assert.Zero(t, wait)
	assert.Equal(t, now, tat, "no bound charges nothing")
}

func TestPlatformRateLimitsFromEnv(t *testing.T) {
	t.Setenv(PlatformAIRPMEnv, "5000")
	t.Setenv(PlatformAITPMEnv, "")
	t.Setenv(PlatformAIConcurrencyEnv, "80")
	l, err := PlatformRateLimitsFromEnv()
	require.NoError(t, err)
	assert.Equal(t, RateLimits{RPM: 5000, Concurrency: 80}, l)

	lim := NewAIRateLimiter(nil, l)
	got := lim.limitsFor("openai", PlatformRateKey("openai", "gpt-4.1-mini"))
	assert.Equal(t, RateLimits{RPM: 5000, TPM: 200_000, Concurrency: 80}, got, "unset bounds keep the default")
	assert.Equal(t, DefaultRateLimits("openai"), lim.limitsFor("openai", BYORateKey("cfg")),
		"a workspace's own key never takes the platform's limits")

	t.Setenv(PlatformAIRPMEnv, "fast")
	_, err = PlatformRateLimitsFromEnv()
	require.Error(t, err)
}
