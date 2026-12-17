package aiprovider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/ai/prompt"
	"github.com/neokapi/neokapi/core/pseudo"
)

// PseudoAIModelName is the model every pseudo-ai response names, so spans,
// metering and the run view never imply a real model.
const PseudoAIModelName = "pseudo-ai"

// PseudoAINotice is printed to stderr the first time the provider runs in a
// process.
const PseudoAINotice = "pseudo-ai: pseudo-translations with simulated model latency, at no cost. No language model ran."

// PseudoAIOptionsEnv names the environment variable that configures the
// provider, in the same form as Config.BaseURL (ParsePseudoAIOptions). It is
// read after the config, so it overrides it.
const PseudoAIOptionsEnv = "KAPI_PSEUDO_AI"

// PseudoLatency selects how long a pseudo-ai call takes.
type PseudoLatency string

const (
	// PseudoLatencyRealistic draws each call's duration from the calibrated
	// model (pseudoai_calibration.go).
	PseudoLatencyRealistic PseudoLatency = "realistic"
	// PseudoLatencyFast divides the realistic duration by 10, for CI and
	// end-to-end tests.
	PseudoLatencyFast PseudoLatency = "fast"
	// PseudoLatencyNone answers at once, for unit tests.
	PseudoLatencyNone PseudoLatency = "none"
)

// PseudoAIOptions configures the latency model, the account limits and the
// failures the provider injects. The zero value is realistic latency with no
// limits and no failures, seeded from the clock.
type PseudoAIOptions struct {
	Latency PseudoLatency
	// Seed fixes the random draws, for reproducible tests. Zero seeds from the
	// clock.
	Seed uint64
	// Concurrency caps the calls in flight; further calls wait for a slot.
	// Zero is no cap.
	Concurrency int
	// RPM caps the calls started in any minute; a call over the cap is
	// answered 429, as an account's request limit is. Zero is no cap.
	RPM int
	// RateLimitRate is the share of calls, 0 to 1, answered 429.
	RateLimitRate float64
	// ServerErrorRate is the share of calls, 0 to 1, answered 503.
	ServerErrorRate float64
	// QuotaExhausted answers every call with the spend-limit refusal a real
	// provider returns when the account's quota is used up.
	QuotaExhausted bool
}

// ParsePseudoAIOptions reads options written as a query string, with an
// optional "pseudo-ai:" or "pseudo-ai://" prefix and an optional "?":
//
//	latency=fast&seed=7&concurrency=8&rpm=500&rate_limit=0.02&server_error=0.01&quota_exhausted=true
func ParsePseudoAIOptions(s string) (PseudoAIOptions, error) {
	var o PseudoAIOptions
	return o, o.apply(s)
}

func (o *PseudoAIOptions) apply(s string) error {
	s = strings.TrimSpace(s)
	for _, prefix := range []string{"pseudo-ai://", "pseudo-ai:"} {
		s = strings.TrimPrefix(s, prefix)
	}
	s = strings.TrimPrefix(s, "?")
	if s == "" {
		return nil
	}
	vals, err := url.ParseQuery(s)
	if err != nil {
		return fmt.Errorf("pseudo-ai options: %w", err)
	}
	for key, vs := range vals {
		v := vs[len(vs)-1]
		var perr error
		switch key {
		case "latency":
			switch PseudoLatency(v) {
			case PseudoLatencyRealistic, PseudoLatencyFast, PseudoLatencyNone:
				o.Latency = PseudoLatency(v)
			default:
				perr = fmt.Errorf("latency must be realistic, fast or none, not %q", v)
			}
		case "seed":
			o.Seed, perr = strconv.ParseUint(v, 10, 64)
		case "concurrency":
			o.Concurrency, perr = strconv.Atoi(v)
		case "rpm":
			o.RPM, perr = strconv.Atoi(v)
		case "rate_limit":
			o.RateLimitRate, perr = parseRate(v)
		case "server_error":
			o.ServerErrorRate, perr = parseRate(v)
		case "quota_exhausted":
			o.QuotaExhausted, perr = strconv.ParseBool(v)
		default:
			perr = fmt.Errorf("unknown option %q", key)
		}
		if perr != nil {
			return fmt.Errorf("pseudo-ai options: %s: %w", key, perr)
		}
	}
	return nil
}

func parseRate(v string) (float64, error) {
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, err
	}
	if f < 0 || f > 1 {
		return 0, fmt.Errorf("a rate is between 0 and 1, not %s", v)
	}
	return f, nil
}

// PseudoAIProvider is the pseudo-ai LLMProvider. Translate goes through
// StandardTranslate, so the real prompt is rendered, recorded and visible with
// --explain-prompts; the reply is the qpa pseudo-translation of the source the
// prompt carries. Check, voice and inference schemas get neutral results and
// never invented findings.
type PseudoAIProvider struct {
	config Config
	opts   PseudoAIOptions
	err    error // an option string that did not parse, reported on every call

	mu      sync.Mutex
	rng     *rand.Rand
	started []time.Time // call start times within the last minute, for RPM
	slots   chan struct{}
	sleep   func(ctx context.Context, d time.Duration) error
}

// NewPseudoAIProvider creates the provider. Options come from cfg.BaseURL,
// then from $KAPI_PSEUDO_AI.
func NewPseudoAIProvider(cfg Config) *PseudoAIProvider {
	p := &PseudoAIProvider{config: cfg, sleep: sleepCtx}
	if err := p.opts.apply(cfg.BaseURL); err != nil {
		p.err = err
	}
	if err := p.opts.apply(os.Getenv(PseudoAIOptionsEnv)); err != nil && p.err == nil {
		p.err = err
	}
	p.init()
	return p
}

// NewPseudoAIProviderWithOptions creates the provider with explicit options,
// ignoring the environment.
func NewPseudoAIProviderWithOptions(cfg Config, opts PseudoAIOptions) *PseudoAIProvider {
	p := &PseudoAIProvider{config: cfg, opts: opts, sleep: sleepCtx}
	p.init()
	return p
}

func (p *PseudoAIProvider) init() {
	if p.opts.Latency == "" {
		p.opts.Latency = PseudoLatencyRealistic
	}
	seed := p.opts.Seed
	if seed == 0 {
		seed = uint64(time.Now().UnixNano())
	}
	p.rng = rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	if p.opts.Concurrency > 0 {
		p.slots = make(chan struct{}, p.opts.Concurrency)
	}
}

// Options returns the options the provider runs with.
func (p *PseudoAIProvider) Options() PseudoAIOptions { return p.opts }

var _ StreamingLLMProvider = (*PseudoAIProvider)(nil)

func (p *PseudoAIProvider) Name() ProviderID { return PseudoAI }

// InputModalities returns nil: the provider is text-only.
func (p *PseudoAIProvider) InputModalities() []Modality { return nil }

func (p *PseudoAIProvider) Close() error { return nil }

func (p *PseudoAIProvider) modelName() string {
	if p.config.Model != "" {
		return p.config.Model
	}
	return PseudoAIModelName
}

// Translate renders the real translate prompt and answers it through Chat.
func (p *PseudoAIProvider) Translate(ctx context.Context, req TranslateRequest) (*TranslateResponse, error) {
	pseudoAINoticeOnce()
	return StandardTranslate(ctx, p.Name(), p.Chat, req, 0)
}

// Chat answers a translate prompt, recognised by its prompt.Meta, with the
// qpa pseudo-translation of the user turn, and anything else with a short
// labelled reply.
func (p *PseudoAIProvider) Chat(ctx context.Context, messages []Message) (*ChatResponse, error) {
	return p.answer(ctx, messages, nil, nil)
}

// ChatStructured answers with JSON for the requested schema: the batch and
// single translation schemas carry pseudo-translations, the term translation
// schema carries each term pseudo-translated, and every other schema gets a
// neutral, schema-valid result.
func (p *PseudoAIProvider) ChatStructured(ctx context.Context, messages []Message, schema JSONSchema) (*ChatResponse, error) {
	return p.answer(ctx, messages, &schema, nil)
}

// ChatStream is Chat with the reply emitted in chunks at the sampled token
// rate.
func (p *PseudoAIProvider) ChatStream(ctx context.Context, messages []Message, onEvent func(ChatStreamEvent)) (*ChatResponse, error) {
	return p.answer(ctx, messages, nil, onEvent)
}

// ChatStructuredStream is ChatStructured with the reply emitted in chunks.
func (p *PseudoAIProvider) ChatStructuredStream(ctx context.Context, messages []Message, schema JSONSchema, onEvent func(ChatStreamEvent)) (*ChatResponse, error) {
	return p.answer(ctx, messages, &schema, onEvent)
}

// answer is every call: the account limits and injected failures first, then
// the reply, then the time a model would have taken to produce it.
func (p *PseudoAIProvider) answer(ctx context.Context, messages []Message, schema *JSONSchema, onEvent func(ChatStreamEvent)) (*ChatResponse, error) {
	pseudoAINoticeOnce()
	if p.err != nil {
		return nil, p.err
	}
	if p.slots != nil {
		select {
		case p.slots <- struct{}{}:
			defer func() { <-p.slots }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err := p.refusal(); err != nil {
		return nil, err
	}

	userTurn := lastUserMessage(messages)
	content := p.reply(ctx, userTurn, schema)
	usage := TokenUsage{
		InputTokens:  estimateTokens(messagesText(messages)),
		OutputTokens: estimateTokens(content),
	}
	resp := &ChatResponse{Content: content, Model: p.modelName(), Usage: usage}

	ttft, perToken := p.timing()
	if err := p.sleep(ctx, ttft); err != nil {
		return nil, err
	}
	if onEvent == nil {
		if err := p.sleep(ctx, time.Duration(usage.OutputTokens)*perToken); err != nil {
			return nil, err
		}
		return resp, nil
	}
	for _, chunk := range streamChunks(content) {
		if err := p.sleep(ctx, time.Duration(estimateTokens(chunk))*perToken); err != nil {
			return nil, err
		}
		onEvent(ChatStreamEvent{Type: StreamEventContent, Content: chunk})
	}
	onEvent(ChatStreamEvent{Type: StreamEventDone, Usage: resp.Usage, Model: resp.Model})
	return resp, nil
}

// refusal is the injected failure for this call, if any: the spend limit, an
// RPM over the cap, a drawn 429 or a drawn 503. Each is the APIError a hosted
// provider returns, so the classifiers that read real failures read these.
func (p *PseudoAIProvider) refusal() error {
	if p.opts.QuotaExhausted {
		return &APIError{Provider: string(PseudoAI), Status: 429, Body: pseudoQuotaBody}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.opts.RPM > 0 {
		now := time.Now()
		cutoff := now.Add(-time.Minute)
		kept := p.started[:0]
		for _, t := range p.started {
			if t.After(cutoff) {
				kept = append(kept, t)
			}
		}
		p.started = kept
		if len(p.started) >= p.opts.RPM {
			return &APIError{Provider: string(PseudoAI), Status: 429, Body: pseudoRPMBody}
		}
		p.started = append(p.started, now)
	}
	draw := p.rng.Float64()
	switch {
	case draw < p.opts.RateLimitRate:
		return &APIError{Provider: string(PseudoAI), Status: 429, Body: pseudoRateLimitBody}
	case draw < p.opts.RateLimitRate+p.opts.ServerErrorRate:
		return &APIError{Provider: string(PseudoAI), Status: 503, Body: pseudoServerErrorBody}
	}
	return nil
}

// The refusal bodies follow the shape and wording of the hosted provider's own,
// with the provider named, so the classifiers in bowrain/resilience read them
// the way they read a real refusal: the quota body carries
// "insufficient_quota", the rate-limit bodies "rate_limit".
const (
	pseudoQuotaBody = `{"error":{"message":"Your organization has reached its configured enforced spend limit (simulated by pseudo-ai).",` +
		`"type":"insufficient_quota","param":null,"code":"organization_spend_limit_exceeded"}}`
	pseudoRPMBody = `{"error":{"message":"Rate limit reached for pseudo-ai on requests per min (RPM) (simulated by pseudo-ai).",` +
		`"type":"requests","param":null,"code":"rate_limit_exceeded"}}`
	pseudoRateLimitBody = `{"error":{"message":"Rate limit reached for pseudo-ai (simulated by pseudo-ai).",` +
		`"type":"requests","param":null,"code":"rate_limit_exceeded"}}`
	pseudoServerErrorBody = `{"error":{"message":"The server is overloaded (simulated by pseudo-ai).",` +
		`"type":"server_error","param":null,"code":null}}`
)

// timing draws the time to first token and the time per output token.
func (p *PseudoAIProvider) timing() (ttft, perToken time.Duration) {
	if p.opts.Latency == PseudoLatencyNone {
		return 0, 0
	}
	p.mu.Lock()
	ttftSec := lognormal(p.rng, pseudoTTFTMedian.Seconds(), pseudoTTFTSigma)
	rate := lognormal(p.rng, pseudoTokenRateMedian, pseudoTokenRateSigma)
	p.mu.Unlock()
	scale := 1.0
	if p.opts.Latency == PseudoLatencyFast {
		scale = 0.1
	}
	ttft = time.Duration(ttftSec * scale * float64(time.Second))
	perToken = time.Duration(scale / rate * float64(time.Second))
	return ttft, perToken
}

// lognormal draws from a lognormal distribution with the given median and
// shape (the standard deviation of its logarithm).
func lognormal(r *rand.Rand, median, sigma float64) float64 {
	return median * math.Exp(sigma*r.NormFloat64())
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// streamChunks splits a reply into the pieces a stream delivers: words with
// their trailing space, so a reader sees the reply grow.
func streamChunks(s string) []string {
	var out []string
	start := 0
	for i := range len(s) {
		if s[i] == ' ' {
			out = append(out, s[start:i+1])
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

// estimateTokens approximates a token count as characters/4, rounded up: the
// same rule as tool.EstimateTokens, the basis of every job estimate.
func estimateTokens(s string) int {
	n := len([]rune(s))
	if n == 0 {
		return 0
	}
	return (n + 3) / 4
}

func messagesText(messages []Message) string {
	var b strings.Builder
	for _, m := range messages {
		b.WriteString(m.Text())
		b.WriteByte('\n')
	}
	return b.String()
}

// reply builds the content for one call.
func (p *PseudoAIProvider) reply(ctx context.Context, userTurn string, schema *JSONSchema) string {
	meta, hasMeta := prompt.MetaFrom(ctx)
	keep := keptTerms(meta.DoNotTranslate)
	if schema == nil {
		if hasMeta && meta.ID == prompt.IDTranslateSingle {
			return demoAvoidRejected(pseudoAITranslate(strings.TrimSpace(userTurn), keep), meta.RejectedDrafts)
		}
		return "pseudo-ai: simulated reply; no language model ran"
	}
	switch schema.Name {
	case "batch_translations":
		return pseudoBatchTranslations(userTurn, keep)
	case "translation":
		var rejected []string
		if hasMeta {
			rejected = meta.RejectedDrafts
		}
		b, _ := json.Marshal(map[string]string{
			"translation": demoAvoidRejected(pseudoAITranslate(strings.TrimSpace(userTurn), keep), rejected),
		})
		return string(b)
	case "term_translations":
		return pseudoTermTranslations(userTurn)
	default:
		return neutralSchemaJSON(*schema)
	}
}

// keptSpan matches the `[[…]]` sentinels the translate tool masks
// do-not-translate spans with, and tag syntax the source holds as text, which
// the translate tool shows escaped (model.EscapeLiteralTags). A model passes
// both through, and so does this provider.
var keptSpan = regexp.MustCompile(`\[\[[^\[\]]*\]\]|&(?:amp;)*lt;x\s[^<>]*>`)

// PseudoAITranslate is the reply to a translate prompt: the qpa
// pseudo-translation of the source. Inline-code tags, escaped tag syntax,
// `{…}` arguments, printf conversions and `[[…]]` sentinels pass through; the
// text around them is accented below the letter. qpa has no markers and no padding, so the reply
// keeps the length of the source.
func PseudoAITranslate(source string) string {
	return pseudoAITranslate(source, nil)
}

// pseudoAITranslate is PseudoAITranslate that also keeps each of the terms
// the prompt names as do-not-translate, matched as kapi's pseudo-translation
// matches them (pseudo.ProtectTerms): a whole word, in any casing, written as
// the source writes it. keep is longest first.
func pseudoAITranslate(source string, keep []string) string {
	var b strings.Builder
	accent := func(text string) {
		for _, r := range pseudo.ProtectTerms(text, keep) {
			if r.Text.NoTranslate {
				b.WriteString(r.Text.Text)
			} else {
				b.WriteString(pseudo.Accent(r.Text.Text, pseudo.Below))
			}
		}
	}
	last := 0
	for _, loc := range keptSpan.FindAllStringIndex(source, -1) {
		accent(source[last:loc[0]])
		b.WriteString(source[loc[0]:loc[1]])
		last = loc[1]
	}
	accent(source[last:])
	return b.String()
}

// keptTerms is the prompt's do-not-translate terms, longest first, as
// pseudo.ProtectTerms takes them: a longer term is tried before a shorter one
// it starts with.
func keptTerms(terms []string) []string {
	out := slices.Clone(terms)
	slices.SortStableFunc(out, func(a, b string) int { return len(b) - len(a) })
	return out
}

// pseudoBatchTranslations answers the batch_translations schema: each
// segment of the payload pseudo-translated, under its own id, keeping the
// prompt's do-not-translate terms.
func pseudoBatchTranslations(userTurn string, keep []string) string {
	var payload struct {
		Segments []struct {
			ID             string `json:"id"`
			Text           string `json:"text"`
			RejectedDrafts []struct {
				Text string `json:"rejected"`
			} `json:"rejected_drafts"`
		} `json:"segments"`
	}
	type entry struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	}
	out := struct {
		Translations []entry `json:"translations"`
	}{Translations: []entry{}}
	if err := json.Unmarshal([]byte(userTurn), &payload); err == nil {
		for _, seg := range payload.Segments {
			var rejected []string
			for _, r := range seg.RejectedDrafts {
				rejected = append(rejected, r.Text)
			}
			out.Translations = append(out.Translations, entry{
				ID:   seg.ID,
				Text: demoAvoidRejected(pseudoAITranslate(strings.TrimSpace(seg.Text), keep), rejected),
			})
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return `{"translations":[]}`
	}
	return string(b)
}

// pseudoTermTranslations answers a term-translate prompt with each concept's
// term pseudo-translated.
func pseudoTermTranslations(userTurn string) string {
	var concepts []struct {
		ID   string `json:"id"`
		Term string `json:"term"`
	}
	type entry struct {
		ID   string `json:"id"`
		Term string `json:"term"`
		Note string `json:"note"`
	}
	out := struct {
		Terms []entry `json:"terms"`
	}{Terms: []entry{}}
	if err := json.Unmarshal([]byte(strings.TrimSpace(userTurn)), &concepts); err == nil {
		for _, c := range concepts {
			out.Terms = append(out.Terms, entry{ID: c.ID, Term: PseudoAITranslate(c.Term), Note: "pseudo-ai"})
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return `{"terms":[]}`
	}
	return string(b)
}

// pseudoAINoticeWriter is where the one-time notice goes; tests swap it.
var pseudoAINoticeWriter io.Writer = os.Stderr

var pseudoAINoticeOnce = sync.OnceFunc(func() {
	_, _ = io.WriteString(pseudoAINoticeWriter, PseudoAINotice+"\n")
})

// SetPseudoAINoticeWriter overrides where the one-time notice is written.
// Pass io.Discard to suppress it.
func SetPseudoAINoticeWriter(w io.Writer) {
	if w != nil {
		pseudoAINoticeWriter = w
	}
}
