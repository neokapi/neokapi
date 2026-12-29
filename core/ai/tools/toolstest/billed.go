package toolstest

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sync/atomic"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/ai/prompt"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// Translation is a text of this repository with its Norwegian translation and
// the tokens the o200k tokenizer counts in both.
type Translation struct {
	Source            string `json:"source"`
	Translation       string `json:"translation"`
	SourceTokens      int    `json:"source_tokens"`
	TranslationTokens int    `json:"translation_tokens"`
}

//go:embed translations.json
var recorded []byte

// Translations returns recorded translations: sentences of the documentation,
// and the short texts of an interface.
func Translations() (document, ui []Translation) {
	var file struct {
		Document  []Translation `json:"document"`
		Interface []Translation `json:"interface"`
	}
	if err := json.Unmarshal(recorded, &file); err != nil {
		panic(fmt.Sprintf("toolstest: translations.json: %v", err))
	}
	return file.Document, file.Interface
}

// The characters the o200k tokenizer counts as a token in a request, measured
// over the requests of the translate tool.
const (
	instructionChars = 4.6 // the instructions and the reply schema
	framingChars     = 2.9 // the JSON around the texts
)

// BilledProvider replies with the recorded translations (Translations) and
// reports the tokens a provider bills for each request. It returns an error for
// a text without a recorded translation.
type BilledProvider struct {
	*aiprovider.MockProvider
	texts    map[string]Translation
	requests atomic.Int64
}

// NewBilledProvider returns a provider with every recorded translation.
func NewBilledProvider() *BilledProvider {
	p := &BilledProvider{MockProvider: aiprovider.NewMockProvider(), texts: map[string]Translation{}}
	document, ui := Translations()
	for _, list := range [][]Translation{document, ui} {
		for _, text := range list {
			p.texts[text.Source] = text
		}
	}
	p.TranslateFunc, p.ChatStructuredFunc = p.translateOne, p.translateBatch
	return p
}

// Requests is how many requests the provider has had.
func (p *BilledProvider) Requests() int { return int(p.requests.Load()) }

func (p *BilledProvider) recorded(source string) (Translation, error) {
	text, ok := p.texts[source]
	if !ok {
		return text, fmt.Errorf("no recorded translation of %q", source)
	}
	return text, nil
}

// beside returns the tokens and the characters of the blocks a request shows
// beside its own, with their translations.
func (p *BilledProvider) beside(sides ...[]prompt.Nearby) (tokens, chars int, err error) {
	for _, n := range slices.Concat(sides...) {
		text, err := p.recorded(n.Text)
		if err != nil {
			return 0, 0, err
		}
		tokens += text.SourceTokens
		chars += utf8.RuneCountInString(n.Text)
		if n.Translation != "" {
			tokens += text.TranslationTokens
			chars += utf8.RuneCountInString(n.Translation)
		}
	}
	return tokens, chars, nil
}

func (p *BilledProvider) translateOne(_ context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
	messages := aiprovider.MessagesFromTurns(req.PromptTurns())
	text, err := p.recorded(messages[len(messages)-1].Text())
	if err != nil {
		return nil, err
	}
	beside, chars, err := p.beside(req.BlockContext.Before, req.BlockContext.After)
	if err != nil {
		return nil, err
	}
	p.requests.Add(1)
	return &aiprovider.TranslateResponse{Translation: text.Translation, Usage: aiprovider.TokenUsage{
		InputTokens:  tokensOf(utf8.RuneCountInString(messages[0].Text())-chars, instructionChars) + beside + text.SourceTokens,
		OutputTokens: text.TranslationTokens,
	}}, nil
}

func (p *BilledProvider) translateBatch(_ context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	payload := messages[len(messages)-1].Text()
	var asked struct {
		Segments []prompt.BatchSegment `json:"segments"`
	}
	if err := json.Unmarshal([]byte(payload), &asked); err != nil {
		return nil, fmt.Errorf("read the texts of a request: %w", err)
	}
	rules, err := json.Marshal(schema)
	if err != nil {
		return nil, err
	}
	type translation struct {
		ID   string `json:"id"`
		Text string `json:"text"`
	}
	reply := struct {
		Translations []translation `json:"translations"`
	}{}
	var usage aiprovider.TokenUsage
	sources, translations := 0, 0
	for _, segment := range asked.Segments {
		text, err := p.recorded(segment.Text)
		if err != nil {
			return nil, err
		}
		reply.Translations = append(reply.Translations, translation{ID: segment.ID, Text: text.Translation})
		usage.InputTokens += text.SourceTokens
		usage.OutputTokens += text.TranslationTokens
		sources += utf8.RuneCountInString(text.Source)
		beside, chars, err := p.beside(segment.Before, segment.After)
		if err != nil {
			return nil, err
		}
		usage.InputTokens += beside
		sources += chars
		translations += utf8.RuneCountInString(text.Translation)
	}
	content, err := json.Marshal(reply)
	if err != nil {
		return nil, err
	}
	usage.InputTokens += tokensOf(utf8.RuneCountInString(messages[0].Text()+string(rules)), instructionChars) +
		int(float64(utf8.RuneCountInString(payload)-sources)/framingChars)
	usage.OutputTokens += int(float64(utf8.RuneCount(content)-translations) / framingChars)
	p.requests.Add(1)
	return &aiprovider.ChatResponse{Content: string(content), Usage: usage}, nil
}

func tokensOf(n int, chars float64) int {
	return int(math.Round(float64(n) / chars))
}
