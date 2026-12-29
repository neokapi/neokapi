package aiprovider

import (
	"context"
	"maps"
	"slices"

	"github.com/neokapi/neokapi/core/ai/prompt"
	"github.com/neokapi/neokapi/core/redaction"
)

// redactingProvider redacts every request whose context carries a
// redaction.Egress before the provider it wraps sends it: each text part and
// section of a chat's messages, and every field of a translate request. A
// redact step puts the Egress on the context of the tool that reads the block
// (redaction.SecretAnnotation.BindContext), so the term rules, voice profile,
// prior version and neighbouring blocks a request carries beside the block
// are redacted under the policy that redacted the block.
//
// The provider it wraps reads a context with the Egress cleared, so a call
// is redacted once however many wrappers it passes through, and the
// recording wrapper inside records the request as it is sent. A provider
// draws the messages of a translate request itself, from the redacted fields;
// finishMessages redacts and checks those messages before they are sent.
//
// A request that still holds a withheld value is not sent: the call returns a
// redaction.HeldError.
type redactingProvider struct {
	LLMProvider
}

// Unwrap returns the provider this one wraps.
func (w *redactingProvider) Unwrap() LLMProvider { return w.LLMProvider }

// Limits reports the limits of the provider this one wraps, so a caller
// sizing a batch by LimitsOf reads the model's limits and not the
// conservative fallback.
func (w *redactingProvider) Limits() Limits { return LimitsOf(w.LLMProvider) }

func (w *redactingProvider) Translate(ctx context.Context, req TranslateRequest) (*TranslateResponse, error) {
	ctx, req, err := redactTranslate(ctx, req)
	if err != nil {
		return nil, err
	}
	return w.LLMProvider.Translate(ctx, req)
}

func (w *redactingProvider) Chat(ctx context.Context, messages []Message) (*ChatResponse, error) {
	ctx, messages, err := redactMessages(ctx, messages)
	if err != nil {
		return nil, err
	}
	return w.LLMProvider.Chat(ctx, messages)
}

func (w *redactingProvider) ChatStructured(ctx context.Context, messages []Message, schema JSONSchema) (*ChatResponse, error) {
	ctx, messages, err := redactMessages(ctx, messages)
	if err != nil {
		return nil, err
	}
	return w.LLMProvider.ChatStructured(ctx, messages, schema)
}

// redactingStreamingProvider keeps the StreamingLLMProvider interface the
// translate tool type-asserts for.
type redactingStreamingProvider struct {
	*redactingProvider
	streaming StreamingLLMProvider
}

func (w *redactingStreamingProvider) ChatStream(ctx context.Context, messages []Message, onEvent func(ChatStreamEvent)) (*ChatResponse, error) {
	ctx, messages, err := redactMessages(ctx, messages)
	if err != nil {
		return nil, err
	}
	return w.streaming.ChatStream(ctx, messages, onEvent)
}

func (w *redactingStreamingProvider) ChatStructuredStream(ctx context.Context, messages []Message, schema JSONSchema, onEvent func(ChatStreamEvent)) (*ChatResponse, error) {
	ctx, messages, err := redactMessages(ctx, messages)
	if err != nil {
		return nil, err
	}
	return w.streaming.ChatStructuredStream(ctx, messages, schema, onEvent)
}

// Redacting wraps p so a request whose context carries a redaction.Egress is
// redacted before p sends it. Each exported AI tool constructor and prompt
// function in core/ai/tools wraps the provider it is given, whoever built it.
// The wrapper does nothing for a context with no Egress. A provider already
// wrapped is returned as it is.
func Redacting(p LLMProvider) LLMProvider {
	switch p.(type) {
	case nil:
		return nil
	case *redactingProvider, *redactingStreamingProvider:
		return p
	}
	base := &redactingProvider{LLMProvider: p}
	if s, ok := p.(StreamingLLMProvider); ok {
		return &redactingStreamingProvider{redactingProvider: base, streaming: s}
	}
	return base
}

// WithoutRedaction returns the provider a Redacting wrapper holds, or p when
// p is not one.
func WithoutRedaction(p LLMProvider) LLMProvider {
	switch w := p.(type) {
	case *redactingProvider:
		return w.LLMProvider
	case *redactingStreamingProvider:
		return w.LLMProvider
	}
	return p
}

// redactMessages returns messages with every text part and section redacted
// under the Egress ctx carries, and ctx with the Egress cleared. With none it
// returns both as they are.
func redactMessages(ctx context.Context, messages []Message) (context.Context, []Message, error) {
	e := redaction.EgressFrom(ctx)
	if e == nil {
		return ctx, messages, nil
	}
	out, err := redactParts(ctx, e, messages)
	if err != nil {
		return ctx, nil, err
	}
	return redaction.WithEgress(ctx, nil), out, nil
}

// finishMessages redacts the messages a provider drew from a translate request
// the wrapper redacted. They hold what the prompt adds to the request's fields,
// so this is the text the model reads.
func finishMessages(ctx context.Context, messages []Message) ([]Message, error) {
	e := redaction.FinishFrom(ctx)
	if e == nil {
		return messages, nil
	}
	return redactParts(ctx, e, messages)
}

// redactParts returns messages with every text part and section redacted
// under e.
func redactParts(ctx context.Context, e *redaction.Egress, messages []Message) ([]Message, error) {
	var texts []string
	for _, m := range messages {
		for _, p := range m.Parts {
			if p.Kind == ContentText {
				texts = append(texts, p.Text)
			}
		}
		for _, s := range m.Sections {
			texts = append(texts, s.Text)
		}
	}
	red, err := e.Redact(ctx, texts)
	if err != nil {
		return nil, err
	}
	out := make([]Message, len(messages))
	i := 0
	for k, m := range messages {
		m.Parts = slices.Clone(m.Parts)
		for j := range m.Parts {
			if m.Parts[j].Kind == ContentText {
				m.Parts[j].Text = red[i]
				i++
			}
		}
		m.Sections = slices.Clone(m.Sections)
		for j := range m.Sections {
			m.Sections[j].Text = red[i]
			i++
		}
		out[k] = m
	}
	return out, nil
}

// redactTranslate returns req with every field the prompt renders redacted
// under the Egress ctx carries: the source, the term renderings, the
// do-not-translate terms, the voice guide, the instruction and the block's
// context (its key, the developer's note, its neighbours, its prior version and
// its rejected drafts).
func redactTranslate(ctx context.Context, req TranslateRequest) (context.Context, TranslateRequest, error) {
	e := redaction.EgressFrom(ctx)
	if e == nil {
		return ctx, req, nil
	}
	terms := slices.Sorted(maps.Keys(req.PreferredTerms))
	bc := req.BlockContext
	texts := []string{req.Source, req.VoiceGuide, req.Instruction, bc.Key, bc.Note}
	for _, k := range terms {
		texts = append(texts, k, req.PreferredTerms[k])
	}
	texts = append(texts, req.DoNotTranslate...)
	for _, n := range slices.Concat(bc.Before, bc.After) {
		texts = append(texts, n.Text, n.Translation)
	}
	if bc.Prior != nil {
		texts = append(texts, bc.Prior.Source, bc.Prior.Target)
	}
	// A rejected draft and the reviewer's note are text about the block. The
	// reasons are phrases kapi writes (tool.RejectionReasonPhrase) and go as
	// they are.
	for _, r := range bc.Rejections {
		texts = append(texts, r.Text, r.Note)
	}
	red, err := e.Redact(ctx, texts)
	if err != nil {
		return ctx, req, err
	}
	next := func() string { s := red[0]; red = red[1:]; return s }
	req.Source, req.VoiceGuide, req.Instruction = next(), next(), next()
	bc.Key, bc.Note = next(), next()
	if len(terms) > 0 {
		pt := make(map[string]string, len(terms))
		for range terms {
			k := next()
			pt[k] = next()
		}
		req.PreferredTerms = pt
	}
	if n := len(req.DoNotTranslate); n > 0 {
		dnt := make([]string, n)
		for i := range dnt {
			dnt[i] = next()
		}
		req.DoNotTranslate = dnt
	}
	bc.Before, bc.After = slices.Clone(bc.Before), slices.Clone(bc.After)
	for _, side := range [][]prompt.Nearby{bc.Before, bc.After} {
		for i := range side {
			side[i] = prompt.Nearby{Text: next(), Translation: next()}
		}
	}
	if bc.Prior != nil {
		bc.Prior = &prompt.PriorVersion{Source: next(), Target: next()}
	}
	if n := len(bc.Rejections); n > 0 {
		rejections := make([]prompt.Rejection, n)
		for i, r := range bc.Rejections {
			r.Text, r.Note = next(), next()
			rejections[i] = r
		}
		bc.Rejections = rejections
	}
	req.BlockContext = bc
	return redaction.WithFinish(ctx, e), req, nil
}
