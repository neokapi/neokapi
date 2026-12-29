package aiprovider

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/ai/prompt"
	"github.com/neokapi/neokapi/core/redaction"
)

func egressCtx(t *testing.T) (context.Context, *redaction.SecretAnnotation) {
	t.Helper()
	det, err := redaction.NewRuleDetector([]redaction.Rule{{Term: "Ada Lovelace", Category: "person"}})
	require.NoError(t, err)
	entry := &redaction.SecretAnnotation{
		Policy: &redaction.Policy{Detector: det, Locale: "en"},
		Values: map[string]redaction.RedactedValue{
			"rdx1": {Token: "rdx1", Category: "person", Disp: "[REDACTED:Person]", Original: "Ada Lovelace", Locale: "en"},
		},
	}
	return entry.BindContext(context.Background()), entry
}

// Every text part and section of a chat goes out redacted, and the recorder
// sees the request as it is sent.
func TestRedacting_RedactsEveryMessageOfAChat(t *testing.T) {
	var recorded []Exchange
	remove := AddRecorder(func(_ context.Context, ex Exchange) { recorded = append(recorded, ex) })
	defer remove()

	mock := NewMockProvider()
	p := Redacting(Recording(mock))
	ctx, _ := egressCtx(t)
	turns := []prompt.Turn{
		prompt.System(prompt.Section{Kind: prompt.KindVoice, Origin: "voice profile", Text: "Address Ada Lovelace formally."}),
		prompt.User(prompt.Section{Kind: prompt.KindContent, Origin: "text", Text: "Write to [REDACTED:Person] today."}),
	}
	_, err := p.Chat(ctx, MessagesFromTurns(turns))
	require.NoError(t, err)

	require.Len(t, mock.ChatCalls, 1)
	raw, err := json.Marshal(mock.ChatCalls[0])
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "Lovelace")
	assert.Equal(t, "Address [REDACTED:Person] formally.", mock.ChatCalls[0][0].Text())
	require.Len(t, recorded, 1)
	raw, err = json.Marshal(recorded[0])
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "Lovelace", "the recorder sees what was sent")
}

// A translate request is redacted field by field: the prompt the provider
// renders from it holds no withheld value.
func TestRedacting_RedactsEveryFieldOfATranslateRequest(t *testing.T) {
	mock := NewMockProvider()
	p := Redacting(mock)
	ctx, _ := egressCtx(t)
	req := TranslateRequest{
		Source:         `Write to <x id="rdx1/"/> today.`,
		SourceLanguage: "en",
		TargetLocale:   "fr",
		PreferredTerms: map[string]string{"Ada Lovelace": "Ada Lovelace"},
		DoNotTranslate: []string{"Ada Lovelace"},
		VoiceGuide:     "Ada Lovelace is addressed formally.",
		Instruction:    "Keep Ada Lovelace in English.",
		BlockContext: prompt.Context{
			Key:    "ada_lovelace",
			Note:   "Ada Lovelace reads this",
			Before: []prompt.Nearby{{Text: "Dear Ada Lovelace,", Translation: "Chère Ada Lovelace,"}, {Text: "Hello"}},
			After:  []prompt.Nearby{{Text: "Regards, Ada Lovelace"}},
			Prior:  &prompt.PriorVersion{Source: "Write to Ada Lovelace now.", Target: "Écrivez à Ada Lovelace maintenant."},
		},
	}
	_, err := p.Translate(ctx, req)
	require.NoError(t, err)
	require.Len(t, mock.TranslateCalls, 1)
	sent := mock.TranslateCalls[0]
	raw, err := json.Marshal(sent)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "Lovelace")
	assert.Equal(t, `Write to <x id="rdx1/"/> now.`, sent.BlockContext.Prior.Source,
		"the prior version shows the value as the source does")
	assert.Equal(t, []prompt.Nearby{{Text: `Dear <x id="rdx1/"/>,`, Translation: `Chère <x id="rdx1/"/>,`}, {Text: "Hello"}},
		sent.BlockContext.Before)
	assert.Equal(t, `<x id="rdx1/"/> reads this`, sent.BlockContext.Note)
	assert.Equal(t, []prompt.Nearby{{Text: `Regards, <x id="rdx1/"/>`}}, sent.BlockContext.After)
	assert.Equal(t, "Regards, Ada Lovelace", req.BlockContext.After[0].Text, "the caller's request is left as it was")
	assert.Equal(t, map[string]string{`<x id="rdx1/"/>`: `<x id="rdx1/"/>`}, sent.PreferredTerms)
}

// A rejected draft and the reviewer's note go out under the policy that
// redacted the block: a withheld value in either never reaches the model.
func TestRedacting_RedactsTheReviewFeedbackOfATranslateRequest(t *testing.T) {
	mock := NewMockProvider()
	p := Redacting(mock)
	ctx, _ := egressCtx(t)
	req := TranslateRequest{
		Source:         `Write to <x id="rdx1/"/> today.`,
		SourceLanguage: "en",
		TargetLocale:   "fr",
		BlockContext: prompt.Context{
			Rejections: []prompt.Rejection{
				{Text: "Écrivez à Ada Lovelace aujourd'hui.", Reasons: []string{"the tone does not fit"}, Note: "Ada Lovelace prefers tu."},
				{Reasons: []string{"the meaning is wrong"}, Note: "Say who Ada Lovelace is."},
			},
		},
	}
	_, err := p.Translate(ctx, req)
	require.NoError(t, err)
	require.Len(t, mock.TranslateCalls, 1)
	sent := mock.TranslateCalls[0]
	raw, err := json.Marshal(sent)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "Lovelace")
	require.Len(t, sent.BlockContext.Rejections, 2)
	assert.Equal(t, `Écrivez à <x id="rdx1/"/> aujourd'hui.`, sent.BlockContext.Rejections[0].Text)
	assert.Equal(t, `<x id="rdx1/"/> prefers tu.`, sent.BlockContext.Rejections[0].Note)
	assert.Equal(t, []string{"the tone does not fit"}, sent.BlockContext.Rejections[0].Reasons)
	assert.Empty(t, sent.BlockContext.Rejections[1].Text, "a rejection whose wording is gone stays without it")
	assert.Equal(t, "Ada Lovelace prefers tu.", req.BlockContext.Rejections[0].Note, "the caller's request is left as it was")
}

// With no Egress on the context, a request goes out as it was given.
func TestRedacting_LeavesARequestWithNoPolicyAsItIs(t *testing.T) {
	mock := NewMockProvider()
	_, err := Redacting(mock).Chat(context.Background(), []Message{TextMessage(RoleUser, "Write to Ada Lovelace.")})
	require.NoError(t, err)
	assert.Equal(t, "Write to Ada Lovelace.", mock.ChatCalls[0][0].Text())
}

// A caller that sizes a batch by the model's output limit reads the same
// limit through the wrapper, streaming or not.
func TestRedacting_KeepsTheProvidersLimits(t *testing.T) {
	for id, model := range map[ProviderID]string{Anthropic: "claude-sonnet-4-5", Gemini: "gemini-2.5-pro"} {
		t.Run(string(id), func(t *testing.T) {
			p, err := NewProvider(id, Config{Model: model, APIKey: "k"})
			require.NoError(t, err)
			_, streams := Redacting(p).(StreamingLLMProvider)
			_, inner := p.(StreamingLLMProvider)
			require.Equal(t, inner, streams, "gemini streams and covers the streaming wrapper")
			want := LimitsOf(p)
			require.Greater(t, want.MaxOutputTokens, ConservativeMaxOutputTokens, "the model declares its own limit")
			assert.Equal(t, want, LimitsOf(Redacting(p)))
		})
	}
}

func TestRedacting_WrapsOnceAndKeepsStreaming(t *testing.T) {
	p := Redacting(NewMockProvider())
	assert.Same(t, p, Redacting(p))
	_, ok := p.(StreamingLLMProvider)
	assert.True(t, ok, "the mock streams, so the wrapper does")
	assert.IsType(t, &MockProvider{}, WithoutRedaction(p))
}

// A provider draws the prompt from the fields of a request, so the messages it
// drew are redacted and checked before they go out, whichever renderer drew
// them.
func TestRedacting_ChecksThePromptAProviderDraws(t *testing.T) {
	ctx, entry := egressCtx(t)
	entry.Place = redaction.Place{Doc: "docs/page.json", Number: 2}
	missed := TranslateRequest{
		Source: "Go.", SourceLanguage: "en", TargetLocale: "fr",
		BlockContext: prompt.Context{Key: "letters.Ada **Lovelace**"},
	}
	renderers := map[string]func(context.Context, *[]Message) error{
		"plain": func(ctx context.Context, sent *[]Message) error {
			_, err := StandardTranslate(ctx, "p", func(_ context.Context, m []Message) (*ChatResponse, error) {
				*sent = m
				return &ChatResponse{Content: "Va."}, nil
			}, missed, 1)
			return err
		},
		"structured": func(ctx context.Context, sent *[]Message) error {
			_, err := StructuredTranslate(ctx, "p", func(_ context.Context, m []Message, _ JSONSchema) (*ChatResponse, error) {
				*sent = m
				return &ChatResponse{Content: `{"translation":"Va."}`}, nil
			}, missed, 1)
			return err
		},
	}
	for name, render := range renderers {
		t.Run(name, func(t *testing.T) {
			finishing := redaction.WithFinish(ctx, redaction.EgressFrom(ctx))
			assert.Nil(t, redaction.EgressFrom(finishing), "a wrapper inside does not redact again")
			var sent []Message
			require.NoError(t, render(finishing, &sent))
			raw, err := json.Marshal(sent)
			require.NoError(t, err)
			assert.NotContains(t, string(raw), "Lovelace")

			require.NoError(t, render(context.Background(), &sent))
			raw, err = json.Marshal(sent)
			require.NoError(t, err)
			assert.Contains(t, string(raw), "Lovelace", "with no policy the prompt goes out as drawn")
		})
	}
}

// A request that still holds a value goes to no provider, and the error says
// where the text is and not what it holds.
func TestRedacting_RefusesARequestThatStillHoldsAValue(t *testing.T) {
	det, err := redaction.NewRuleDetector([]redaction.Rule{
		{Term: "Ada", Category: "person"},
		// Reaches from the token into the text after it, so no token of its own
		// can stand for it.
		{Pattern: `Person\] Lovelace`, Category: "other"},
	})
	require.NoError(t, err)
	entry := &redaction.SecretAnnotation{
		Policy: &redaction.Policy{Detector: det, Locale: "en"},
		Place:  redaction.Place{Doc: "docs/page.json", Number: 2},
	}
	ctx := entry.BindContext(context.Background())
	mock := NewMockProvider()
	p := Redacting(mock)
	msgs := []Message{TextMessage(RoleUser, "Write to Ada Lovelace.")}

	var held *redaction.HeldError
	_, err = p.Chat(ctx, msgs)
	require.ErrorAs(t, err, &held)
	assert.Contains(t, err.Error(), "docs/page.json, block 2")
	assert.NotContains(t, err.Error(), "Lovelace")
	_, err = p.ChatStructured(ctx, msgs, JSONSchema{})
	require.ErrorAs(t, err, &held)
	_, err = p.Translate(ctx, TranslateRequest{Source: "Write to Ada Lovelace."})
	require.ErrorAs(t, err, &held)
	assert.Empty(t, mock.ChatCalls)
	assert.Empty(t, mock.ChatStructuredCalls)
	assert.Empty(t, mock.TranslateCalls)
}
