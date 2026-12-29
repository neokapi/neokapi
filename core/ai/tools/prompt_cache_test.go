package tools

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// cacheProbe counts the calls with and without the mark that turns caching off.
type cacheProbe struct {
	*aiprovider.DemoProvider
	off, on atomic.Int32
}

func (p *cacheProbe) count(ctx context.Context) {
	if aiprovider.PromptCacheOff(ctx) {
		p.off.Add(1)
	} else {
		p.on.Add(1)
	}
}

func (p *cacheProbe) Translate(ctx context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
	p.count(ctx)
	return p.DemoProvider.Translate(ctx, req)
}

func (p *cacheProbe) ChatStructured(ctx context.Context, messages []aiprovider.Message, schema aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	p.count(ctx)
	return p.DemoProvider.ChatStructured(ctx, messages, schema)
}

// No translation request is stored in a provider's prompt cache.
func TestTranslateRequestsAreNotCached(t *testing.T) {
	for name, batchSize := range map[string]int{"several blocks": 0, "one block": 1} {
		t.Run(name, func(t *testing.T) {
			p := &cacheProbe{DemoProvider: aiprovider.NewDemoProvider(aiprovider.Config{})}
			tl := NewAITranslateTool(p, AITranslateConfig{SourceLocale: "en", TargetLocale: "fr", BatchSize: batchSize})
			in := make(chan *model.Part, 2)
			in <- &model.Part{Type: model.PartBlock, Resource: model.NewBlock("a", "Open the file")}
			in <- &model.Part{Type: model.PartBlock, Resource: model.NewBlock("b", "Close the file")}
			close(in)
			out := make(chan *model.Part, 2)
			require.NoError(t, tl.Process(t.Context(), in, out))
			assert.Positive(t, p.off.Load())
			assert.Zero(t, p.on.Load())
		})
	}
}
