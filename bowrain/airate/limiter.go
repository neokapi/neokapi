package airate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/resilience"
	"github.com/neokapi/neokapi/bowrain/resilience/aiguard"
	"github.com/neokapi/neokapi/bowrain/storage"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// Limits bounds the calls sent to one provider key: requests per minute,
// tokens per minute and calls in flight at once. A zero field sets no bound on
// that axis.
type Limits struct {
	RPM         int
	TPM         int
	Concurrency int
}

// defaultLimits are the bounds a provider key gets when nothing overrides
// them. They follow the entry-level published limits of each hosted provider,
// so a new key is not refused; a platform deployment sets its own account's
// limits (PlatformLimitsFromEnv) and an operator raises a key's with a row
// in ai_rate_limits.
var defaultLimits = map[string]Limits{
	"openai":      {RPM: 500, TPM: 200_000, Concurrency: 50},
	"azureopenai": {RPM: 300, TPM: 50_000, Concurrency: 20},
	"anthropic":   {RPM: 50, TPM: 50_000, Concurrency: 10},
	"gemini":      {RPM: 300, TPM: 1_000_000, Concurrency: 20},
	"bedrock":     {RPM: 100, TPM: 200_000, Concurrency: 20},
	// Local models are bounded by the machine, not an account.
	"ollama": {Concurrency: 4},
	"demo":   {},
	// pseudo-ai simulates a hosted provider, so it is bounded like one.
	"pseudo-ai": {RPM: 500, TPM: 200_000, Concurrency: 50},
}

// fallbackLimits bound a provider type with no entry above.
var fallbackLimits = Limits{RPM: 60, TPM: 100_000, Concurrency: 10}

// DefaultLimits returns the bounds a provider type gets by default.
func DefaultLimits(providerType string) Limits {
	if l, ok := defaultLimits[providerType]; ok {
		return l
	}
	return fallbackLimits
}

// Environment variables that set the platform provider's limits, which hold
// across every worker task of the deployment.
const (
	PlatformAIRPMEnv         = "BOWRAIN_PLATFORM_AI_RPM"
	PlatformAITPMEnv         = "BOWRAIN_PLATFORM_AI_TPM"
	PlatformAIConcurrencyEnv = "BOWRAIN_PLATFORM_AI_CONCURRENCY"
)

// PlatformLimitsFromEnv reads the platform provider's limits. A variable
// that is unset or not a positive number leaves that bound at the provider
// type's default.
func PlatformLimitsFromEnv() (Limits, error) {
	var l Limits
	for _, v := range []struct {
		name string
		dst  *int
	}{{PlatformAIRPMEnv, &l.RPM}, {PlatformAITPMEnv, &l.TPM}, {PlatformAIConcurrencyEnv, &l.Concurrency}} {
		s := strings.TrimSpace(os.Getenv(v.name))
		if s == "" {
			continue
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			return Limits{}, fmt.Errorf("%s must be a non-negative number, not %q", v.name, s)
		}
		*v.dst = n
	}
	return l, nil
}

// over returns l with each bound o sets in its place.
func (l Limits) over(o Limits) Limits {
	if o.RPM > 0 {
		l.RPM = o.RPM
	}
	if o.TPM > 0 {
		l.TPM = o.TPM
	}
	if o.Concurrency > 0 {
		l.Concurrency = o.Concurrency
	}
	return l
}

// Limiter holds the calls of every server and worker task under one set of
// limits per provider key, whether a job or a person's request made them. The
// state lives in PostgreSQL (ai_rate_limits and ai_rate_leases, created by
// the jobs quota store's migrations), which every task shares, and every
// comparison reads the database's clock, so tasks on different hosts agree on
// what a minute is.
//
// A provider key is a platform provider and model ("platform:openai:gpt-4.1"),
// a workspace's saved config ("byo:<config id>"), or a key given without a
// saved config (CredentialKey): a workspace's own key gets its own limits and
// never waits on the platform's.
//
// The limiter alone waits out a provider's 429: the providers it builds
// return a 429 at once (aiprovider.Config.PacedByCaller). A call that is
// refused every time is sent maxThrottleRetries times, with at most
// maxThrottleBackoff between two sends. Alone on its key it ends within
// (maxThrottleRetries-1) × maxThrottleBackoff of waiting, seven minutes, plus
// the time of its calls. Refusals of other calls on the key can extend a
// pause it waits on; its context bounds that wait.
//
// Requests and tokens are paced with the generic cell rate algorithm: each key
// keeps the time its next request (and token) may go, and a call that would
// run ahead of it waits. The pace runs at rateHeadroom of the configured
// limit, so no sliding minute exceeds the limit. Concurrency is bounded by
// leases, which expire if a task dies holding one.
type Limiter struct {
	db *storage.PgDB
	// platform overrides the provider type's defaults for platform keys.
	platform Limits
	// gates admits one caller per key per process to the database at a time,
	// so a burst queues here rather than contending for the key's row.
	gates    sync.Map // key -> chan struct{}
	leaseTTL time.Duration
	// maxBackoff caps one pause a 429 opens (maxThrottleBackoff).
	maxBackoff time.Duration
}

const (
	// rateHeadroom paces calls below the configured limit, which absorbs the
	// burst tolerance and the error in token estimates.
	rateHeadroom = 0.9
	// requestBurst is how far ahead of its pace a key may send requests.
	requestBurst = time.Second
	// tokenBurst is how far ahead of its pace a key may spend tokens.
	tokenBurst = 3 * time.Second
	// maxRateWait caps one sleep between attempts to take a grant, so a wait
	// notices a lifted pause or an expired lease.
	maxRateWait = 5 * time.Second
	// concurrencyPoll is how often a call waiting for a free slot asks again.
	concurrencyPoll = 200 * time.Millisecond
	// defaultLeaseTTL bounds how long a slot stays taken when the task that
	// held it died: longer than any model call.
	defaultLeaseTTL = 15 * time.Minute
	// maxThrottleBackoff caps the pause a run of 429s without a Retry-After
	// opens.
	maxThrottleBackoff = 60 * time.Second
	// maxThrottleRetries is how many times one call is sent again after a
	// 429 before its error goes back to the job, which retries it as a
	// transient failure.
	maxThrottleRetries = 8
)

// NewLimiter returns a limiter over db. platform overrides the default
// limits of every platform provider key.
func NewLimiter(db *storage.PgDB, platform Limits) *Limiter {
	return &Limiter{db: db, platform: platform, leaseTTL: defaultLeaseTTL, maxBackoff: maxThrottleBackoff}
}

// shared is the limiter every provider this process builds is wrapped in.
// The server and the worker set it; a process that sets none (unit tests)
// sends calls unpaced.
var shared atomic.Pointer[Limiter]

// Use makes l the limiter of every provider built after the call.
func Use(l *Limiter) { shared.Store(l) }

// PlatformKey is the rate-limit key of a platform provider and model.
func PlatformKey(provider, model string) string {
	return "platform:" + provider + ":" + model
}

// BYOKey is the rate-limit key of a workspace's saved provider config.
func BYOKey(configID string) string { return "byo:" + configID }

// CredentialKey is the rate-limit key of a provider key given without a
// saved config: a key typed into a request, or one read from a credentials
// file. Calls with the same key at the same endpoint share their limits. The
// key itself is not stored, only a digest of it.
func CredentialKey(providerType, apiKey, baseURL string) string {
	sum := sha256.Sum256([]byte(providerType + "\x00" + baseURL + "\x00" + apiKey))
	return "key:" + providerType + ":" + hex.EncodeToString(sum[:8])
}

// NewProvider builds a provider with the process's rate limiter between
// the provider and its circuit breaker. Inside the breaker, a 429 the limiter
// waits out and sends again is not counted as a failure of the provider.
//
// With a limiter in place the provider returns a 429 at once, and the limiter
// alone waits it out.
func NewProvider(id aiprovider.ProviderID, cfg aiprovider.Config, key string) (aiprovider.LLMProvider, error) {
	l := shared.Load()
	cfg.PacedByCaller = l != nil
	prov, err := aiprovider.NewProvider(id, cfg)
	if err != nil {
		return nil, err
	}
	return aiguard.Wrap(l.wrap(prov, string(id), key)), nil
}

// limitsFor returns the bounds of key for a provider type, before any row
// override.
func (l *Limiter) limitsFor(providerType, key string) Limits {
	d := DefaultLimits(providerType)
	if strings.HasPrefix(key, "platform:") {
		d = d.over(l.platform)
	}
	return d
}

// wrap returns prov paced under key. A nil limiter returns prov unchanged.
func (l *Limiter) wrap(prov aiprovider.LLMProvider, providerType, key string) aiprovider.LLMProvider {
	if l == nil || prov == nil {
		return prov
	}
	source := "byo"
	if strings.HasPrefix(key, "platform:") {
		source = "platform"
	}
	lp := &limitedProvider{LLMProvider: prov, l: l, key: key, providerType: providerType, source: source,
		limits: l.limitsFor(providerType, key)}
	if s, ok := prov.(aiprovider.StreamingLLMProvider); ok {
		return &limitedStreamingProvider{limitedProvider: lp, stream: s}
	}
	return lp
}

// gate returns the per-process admission channel of key.
func (l *Limiter) gate(key string) chan struct{} {
	g, _ := l.gates.LoadOrStore(key, make(chan struct{}, 1))
	return g.(chan struct{})
}

// rateGrant is one call's admission: the lease that holds its slot and the
// tokens it was charged before it ran.
type rateGrant struct {
	lease  int64
	tokens int
	at     time.Time // the database time it was granted
}

// acquire waits until key admits a call of the estimated size, then charges
// it and takes a slot. It returns when ctx ends.
//
// A non-zero deadline is a person's wait budget (WithWaitBudget): when the key
// would hold the call past it, acquire returns a BusyError with the wait.
func (l *Limiter) acquire(ctx context.Context, key string, limits Limits, tokens int, deadline time.Time) (rateGrant, time.Duration, error) {
	start := time.Now()
	g := l.gate(key)
	var budget <-chan time.Time
	if !deadline.IsZero() {
		t := time.NewTimer(time.Until(deadline))
		defer t.Stop()
		budget = t.C
	}
	select {
	case g <- struct{}{}:
	case <-ctx.Done():
		return rateGrant{}, time.Since(start), ctx.Err()
	case <-budget:
		// Other calls in this process hold the key's turn.
		return rateGrant{}, time.Since(start), &BusyError{Key: key, Wait: time.Second}
	}
	defer func() { <-g }()

	for {
		grant, wait, err := l.tryAcquire(ctx, key, limits, tokens)
		if err != nil {
			return rateGrant{}, time.Since(start), err
		}
		if wait <= 0 {
			return grant, time.Since(start), nil
		}
		if !deadline.IsZero() && time.Now().Add(wait).After(deadline) {
			return rateGrant{}, time.Since(start), &BusyError{Key: key, Wait: wait}
		}
		// A little jitter, so the tasks waiting on one key do not all ask
		// again in the same millisecond.
		wait = min(wait, maxRateWait) + time.Duration(rand.Int64N(int64(20*time.Millisecond)))
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return rateGrant{}, time.Since(start), ctx.Err()
		case <-t.C:
		}
	}
}

// tryAcquire takes a grant when key admits the call now, or says how long to
// wait before asking again. The key's row is locked for the decision, so the
// tasks sharing it take grants one at a time.
func (l *Limiter) tryAcquire(ctx context.Context, key string, limits Limits, tokens int) (rateGrant, time.Duration, error) {
	tx, err := l.db.BeginTx(ctx, nil)
	if err != nil {
		return rateGrant{}, 0, fmt.Errorf("rate limit: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO ai_rate_limits (key) VALUES ($1) ON CONFLICT (key) DO NOTHING`, key); err != nil {
		return rateGrant{}, 0, fmt.Errorf("rate limit: create key: %w", err)
	}
	var (
		reqTAT, tokTAT, backoffUntil, now time.Time
		rpm, tpm, conc                    sql.NullInt64
	)
	if err := tx.QueryRowContext(ctx,
		`SELECT request_tat, token_tat, backoff_until, rpm, tpm, concurrency, clock_timestamp()
		 FROM ai_rate_limits WHERE key = $1 FOR UPDATE`, key).
		Scan(&reqTAT, &tokTAT, &backoffUntil, &rpm, &tpm, &conc, &now); err != nil {
		return rateGrant{}, 0, fmt.Errorf("rate limit: read key: %w", err)
	}
	limits = limits.over(Limits{RPM: int(rpm.Int64), TPM: int(tpm.Int64), Concurrency: int(conc.Int64)})

	if backoffUntil.After(now) {
		return rateGrant{}, backoffUntil.Sub(now), nil
	}
	inflight := 0 // counted only when the key bounds it
	if limits.Concurrency > 0 {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM ai_rate_leases WHERE key = $1 AND expires_at <= $2`, key, now); err != nil {
			return rateGrant{}, 0, fmt.Errorf("rate limit: expire leases: %w", err)
		}
		if err := tx.QueryRowContext(ctx,
			`SELECT count(*) FROM ai_rate_leases WHERE key = $1`, key).Scan(&inflight); err != nil {
			return rateGrant{}, 0, fmt.Errorf("rate limit: count leases: %w", err)
		}
		if inflight >= limits.Concurrency {
			return rateGrant{}, concurrencyPoll, nil
		}
	}

	newReqTAT, wait := gcra(reqTAT, now, requestInterval(limits.RPM), requestBurst)
	if wait > 0 {
		return rateGrant{}, wait, nil
	}
	newTokTAT, wait := gcra(tokTAT, now, tokenCost(limits.TPM, tokens), tokenBurst)
	if wait > 0 {
		return rateGrant{}, wait, nil
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE ai_rate_limits SET request_tat = $2, token_tat = $3 WHERE key = $1`,
		key, newReqTAT, newTokTAT); err != nil {
		return rateGrant{}, 0, fmt.Errorf("rate limit: charge: %w", err)
	}
	grant := rateGrant{tokens: tokens, at: now}
	if err := tx.QueryRowContext(ctx,
		`INSERT INTO ai_rate_leases (key, expires_at) VALUES ($1, $2) RETURNING id`,
		key, now.Add(l.leaseTTL)).Scan(&grant.lease); err != nil {
		return rateGrant{}, 0, fmt.Errorf("rate limit: take slot: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return rateGrant{}, 0, fmt.Errorf("rate limit: commit: %w", err)
	}
	slog.DebugContext(ctx, "ai rate grant", "key", key, "tokens", tokens, "in_flight", inflight+1,
		"granted_at", now.UTC().Format(time.RFC3339Nano))
	return grant, 0, nil
}

// gcra applies one charge of cost to a key whose next call may go at tat. It
// returns the new tat, or how long to wait when the charge would run more
// than burst ahead of the pace. A zero cost (no bound) never waits.
func gcra(tat, now time.Time, cost, burst time.Duration) (time.Time, time.Duration) {
	if cost <= 0 {
		return tat, 0
	}
	if tat.Before(now) {
		tat = now
	}
	if ahead := tat.Sub(now); ahead > burst {
		return tat, ahead - burst
	}
	return tat.Add(cost), 0
}

// requestInterval is the spacing between requests that keeps rpm, with the
// headroom. Zero rpm is no bound.
func requestInterval(rpm int) time.Duration {
	if rpm <= 0 {
		return 0
	}
	return time.Duration(float64(time.Minute) / (float64(rpm) * rateHeadroom))
}

// tokenCost is the pace a call of tokens uses up under tpm. A call larger
// than a whole minute's budget is charged one minute, so it can still go.
func tokenCost(tpm, tokens int) time.Duration {
	if tpm <= 0 || tokens <= 0 {
		return 0
	}
	c := time.Duration(float64(time.Minute) * float64(tokens) / (float64(tpm) * rateHeadroom))
	return min(c, time.Minute)
}

// release returns a grant's slot, corrects the tokens it was charged to what
// the call used, and, when the provider refused it with a rate limit, pauses
// the key: for the provider's own Retry-After when it named one, else for a
// time that doubles with each refusal in a row.
func (l *Limiter) release(ctx context.Context, key string, limits Limits, g rateGrant, used int, throttled bool, retryAfter time.Duration) {
	ctx = context.WithoutCancel(ctx)
	slog.DebugContext(ctx, "ai rate settle", "key", key, "estimated", g.tokens, "used", used,
		"throttled", throttled, "granted_at", g.at.UTC().Format(time.RFC3339Nano))
	if _, err := l.db.ExecContext(ctx, `DELETE FROM ai_rate_leases WHERE id = $1`, g.lease); err != nil {
		slog.WarnContext(ctx, "rate limit: release slot failed; it expires", "key", key, "error", err)
	}
	delta := tokenCost(limits.TPM, used) - tokenCost(limits.TPM, g.tokens)
	if !throttled {
		if _, err := l.db.ExecContext(ctx,
			`UPDATE ai_rate_limits SET
			   token_tat = GREATEST(GREATEST(token_tat, clock_timestamp()) + make_interval(secs => $2), clock_timestamp()),
			   throttle_streak = 0
			 WHERE key = $1`, key, delta.Seconds()); err != nil {
			slog.WarnContext(ctx, "rate limit: settle tokens failed", "key", key, "error", err)
		}
		return
	}
	if _, err := l.db.ExecContext(ctx,
		`UPDATE ai_rate_limits SET
		   backoff_until = GREATEST(backoff_until, clock_timestamp() + make_interval(secs =>
		     CASE WHEN $2 > 0 THEN $2 ELSE LEAST(power(2, throttle_streak), $3) END)),
		   throttle_streak = throttle_streak + 1
		 WHERE key = $1`, key, retryAfter.Seconds(), l.maxBackoff.Seconds()); err != nil {
		slog.WarnContext(ctx, "rate limit: record throttle failed", "key", key, "error", err)
	}
}

// retryAfterPattern finds the wait a provider names in a rate-limit refusal:
// "Please try again in 1.234s", "in 20ms", "retry after 7 seconds".
var retryAfterPattern = regexp.MustCompile(`(?i)(?:try again in|retry after)\s+([0-9]+(?:\.[0-9]+)?)\s*(ms|s|sec|secs|second|seconds)\b`)

// retryAfterError is a refusal that names how long to wait before asking again.
type retryAfterError interface {
	error
	RetryAfter() time.Duration
}

// throttleOf reports whether err is a provider's rate-limit refusal, and the
// wait it named. An exhausted quota is no rate limit: waiting a minute does
// not bring it back, so it goes to the job as it is.
func throttleOf(err error) (bool, time.Duration) {
	if err == nil {
		return false, 0
	}
	if resilience.ClassifyProviderLimit(err.Error()) != resilience.ProviderThrottled {
		return false, 0
	}
	if ra, ok := errors.AsType[retryAfterError](err); ok {
		if d := ra.RetryAfter(); d > 0 {
			return true, min(d, maxThrottleBackoff)
		}
	}
	if m := retryAfterPattern.FindStringSubmatch(err.Error()); m != nil {
		f, _ := strconv.ParseFloat(m[1], 64)
		unit := time.Second
		if strings.EqualFold(m[2], "ms") {
			unit = time.Millisecond
		}
		return true, min(time.Duration(f*float64(unit)), maxThrottleBackoff)
	}
	return true, 0
}

// limitedProvider paces every call of an LLMProvider under one key.
type limitedProvider struct {
	aiprovider.LLMProvider
	l            *Limiter
	key          string
	providerType string
	source       string
	limits       Limits
}

// Unwrap exposes the provider underneath, so the decorators above it (the
// circuit breaker's lookup) see through it.
func (p *limitedProvider) Unwrap() aiprovider.LLMProvider { return p.LLMProvider }

func (p *limitedProvider) Translate(ctx context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
	est := estimateCallTokens(len(req.Source)+len(req.Directives())+len(req.Instruction), len(req.Source))
	return limitedCall(ctx, p, est, func(ctx context.Context) (*aiprovider.TranslateResponse, error) {
		return p.LLMProvider.Translate(ctx, req)
	}, func(r *aiprovider.TranslateResponse) int { return r.Usage.TotalTokens() })
}

func (p *limitedProvider) Chat(ctx context.Context, messages []aiprovider.Message) (*aiprovider.ChatResponse, error) {
	return limitedCall(ctx, p, estimateMessageTokens(messages), func(ctx context.Context) (*aiprovider.ChatResponse, error) {
		return p.LLMProvider.Chat(ctx, messages)
	}, chatUsage)
}

func (p *limitedProvider) ChatStructured(ctx context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	return limitedCall(ctx, p, estimateMessageTokens(messages), func(ctx context.Context) (*aiprovider.ChatResponse, error) {
		return p.LLMProvider.ChatStructured(ctx, messages, schema)
	}, chatUsage)
}

// limitedStreamingProvider keeps the StreamingLLMProvider interface the
// translate tool asserts for.
type limitedStreamingProvider struct {
	*limitedProvider
	stream aiprovider.StreamingLLMProvider
}

func (p *limitedStreamingProvider) ChatStream(ctx context.Context, messages []aiprovider.Message, onEvent func(aiprovider.ChatStreamEvent)) (*aiprovider.ChatResponse, error) {
	return limitedCall(ctx, p.limitedProvider, estimateMessageTokens(messages), func(ctx context.Context) (*aiprovider.ChatResponse, error) {
		return p.stream.ChatStream(ctx, messages, onEvent)
	}, chatUsage)
}

func (p *limitedStreamingProvider) ChatStructuredStream(ctx context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema, onEvent func(aiprovider.ChatStreamEvent)) (*aiprovider.ChatResponse, error) {
	return limitedCall(ctx, p.limitedProvider, estimateMessageTokens(messages), func(ctx context.Context) (*aiprovider.ChatResponse, error) {
		return p.stream.ChatStructuredStream(ctx, messages, schema, onEvent)
	}, chatUsage)
}

func chatUsage(r *aiprovider.ChatResponse) int { return r.Usage.TotalTokens() }

// limitedCall sends one call under the key's limits. A rate-limit refusal
// pauses the key for every task and sends the call again once the pause is
// over, up to maxThrottleRetries times. A call with a wait budget
// (WithWaitBudget) ends with a BusyError instead once a wait would pass it.
func limitedCall[T any](ctx context.Context, p *limitedProvider, est int, call func(context.Context) (T, error), usage func(T) int) (T, error) {
	var deadline time.Time
	if budget, ok := waitBudget(ctx); ok {
		deadline = time.Now().Add(budget)
	}
	for attempt := 0; ; attempt++ {
		g, waited, err := p.l.acquire(ctx, p.key, p.limits, est, deadline)
		observe.AIRateWaitSeconds.WithLabelValues(p.providerType, p.source).Observe(waited.Seconds())
		if err != nil {
			var zero T
			if _, busy := AsBusy(err); busy {
				// A busy key says nothing about the provider's health.
				err = resilience.CallerFault(err)
			}
			return zero, err
		}
		var resp T
		var throttled bool
		var retryAfter time.Duration
		func() {
			used := est
			// Deferred, so a call that panics gives its place back too.
			defer func() {
				throttled, retryAfter = throttleOf(err)
				retryAfter = min(retryAfter, p.l.maxBackoff)
				p.l.release(ctx, p.key, p.limits, g, used, throttled, retryAfter)
			}()
			if resp, err = call(ctx); err == nil {
				if u := usage(resp); u > 0 {
					used = u
				}
			}
		}()
		if !throttled {
			return resp, err
		}
		observe.AIRateThrottledTotal.WithLabelValues(p.providerType, p.source).Inc()
		if attempt+1 >= maxThrottleRetries || ctx.Err() != nil {
			return resp, err
		}
		slog.InfoContext(ctx, "provider rate limit reached; pausing the key and sending the call again",
			"key", p.key, "attempt", attempt+1, "retry_after", retryAfter.String())
	}
}

// estimateMessageTokens estimates a chat call's tokens before it is sent: the
// prompt's characters, and an answer about as long as the user turns.
func estimateMessageTokens(messages []aiprovider.Message) int {
	in, user := 0, 0
	for _, m := range messages {
		n := len(m.Text())
		in += n
		if m.Role == aiprovider.RoleUser {
			user += n
		}
	}
	return estimateCallTokens(in, user)
}

// estimateCallTokens converts prompt and expected-answer characters to tokens
// at three characters a token, which overcounts most text. The estimate is
// charged before the call and corrected to the provider's count after it.
func estimateCallTokens(promptChars, answerChars int) int {
	return (promptChars+answerChars)/3 + 1
}

var (
	_ aiprovider.LLMProvider          = (*limitedProvider)(nil)
	_ aiprovider.StreamingLLMProvider = (*limitedStreamingProvider)(nil)
)
