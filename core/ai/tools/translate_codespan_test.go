package tools_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/format/spec"
	"github.com/neokapi/neokapi/core/formats/mdx"
	"github.com/neokapi/neokapi/core/model"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// rewritingProvider stands for a model that translates everything it is shown,
// the inside of a code included: it upper-cases every letter outside the tags
// and leaves the tags as they came. A batch is answered per segment id.
type rewritingProvider struct {
	recordingProvider
}

func upperOutsideTags(s string) string {
	var b strings.Builder
	inTag := false
	for _, r := range s {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
		case !inTag:
			r = unicode.ToUpper(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (p *rewritingProvider) Translate(_ context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
	return &aiprovider.TranslateResponse{Translation: upperOutsideTags(req.Source), Confidence: 1}, nil
}

func (p *rewritingProvider) ChatStructured(_ context.Context, msgs []aiprovider.Message, _ aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
	var payload struct {
		Segments []struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		} `json:"segments"`
	}
	for _, m := range msgs {
		if json.Unmarshal([]byte(m.Text()), &payload) == nil && len(payload.Segments) > 0 {
			break
		}
	}
	var reply struct {
		Translations []map[string]string `json:"translations"`
	}
	for _, seg := range payload.Segments {
		reply.Translations = append(reply.Translations, map[string]string{"id": seg.ID, "text": upperOutsideTags(seg.Text)})
	}
	out, err := json.Marshal(reply)
	if err != nil {
		return nil, err
	}
	return &aiprovider.ChatResponse{Content: string(out)}, nil
}

// protectedTexts lists, in order, the text a run sequence marks NoTranslate
// and the link targets its codes carry.
func protectedTexts(runs []model.Run) []string {
	var out []string
	for _, r := range runs {
		switch {
		case r.Text != nil && r.Text.NoTranslate:
			out = append(out, r.Text.Text)
		case r.PcOpen != nil && r.PcOpen.Attrs["href"] != "":
			out = append(out, r.PcOpen.Attrs["href"])
		}
	}
	return out
}

// A code span, a link target and the other text a reader marks NoTranslate
// come back byte for byte from every provider, on the batched path and the
// single-block one. The page is real MDX from the install guide, read and
// written by the MDX format: its commands, file names and the
// "(no build for windows/arm64)" label are what the batched path rewrote.
func TestTranslateKeepsCodeSpansOfRealMDX(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile(filepath.Join("testdata", "install-page.mdx"))
	require.NoError(t, err)

	providers := map[string]func() aiprovider.LLMProvider{
		"pseudo-ai": func() aiprovider.LLMProvider {
			return aiprovider.NewPseudoAIProviderWithOptions(aiprovider.Config{}, aiprovider.PseudoAIOptions{Latency: aiprovider.PseudoLatencyNone, Seed: 1})
		},
		"rewriting": func() aiprovider.LLMProvider { return &rewritingProvider{} },
	}
	for name, newProvider := range providers {
		for _, batch := range []int{100, 1} {
			t.Run(name+"/batch="+strconv.Itoa(batch), func(t *testing.T) {
				t.Parallel()
				reader, writer := mdx.NewReader(), mdx.NewWriter()
				store, err := format.NewWiredSkeleton(reader, writer)
				require.NoError(t, err)
				t.Cleanup(func() { _ = store.Close() })
				writer.Locale = "qpa"

				parts, err := spec.ReadParts(reader, doc)
				require.NoError(t, err)
				var blocks []*model.Block
				for _, p := range parts {
					if b, ok := p.Resource.(*model.Block); ok && b.Translatable {
						blocks = append(blocks, b)
					}
				}
				require.NotEmpty(t, blocks)

				cfg := aitools.AITranslateConfig{SourceLocale: "en", TargetLocale: "qpa", BatchSize: batch}
				runTranslate(t, cfg, newProvider(), blocks...)

				protected := 0
				for _, b := range blocks {
					require.True(t, b.HasTarget("qpa"), "block %q has a translation", b.SourceText())
					want := protectedTexts(b.SourceRuns())
					protected += len(want)
					assert.Equal(t, want, protectedTexts(b.TargetRuns("qpa")), "block %q", b.SourceText())
					assert.NotEqual(t, b.SourceText(), model.RunsText(b.TargetRuns("qpa")), "the prose of %q is translated", b.SourceText())
				}
				require.GreaterOrEqual(t, protected, 8, "the fixture holds the spans under test")

				out, err := spec.WriteParts(writer, parts, doc)
				require.NoError(t, err)
				for _, span := range []string{
					"`kapi version`",
					"`kapi plugin install`",
					"[`kapi-cli_1.4.0_darwin_arm64.tar.gz`](https://github.com/neokapi/neokapi/releases/download/v1.4.0/kapi-cli_1.4.0_darwin_arm64.tar.gz)",
					"[`kapi-cli_1.4.0_linux_amd64.tar.gz`](https://github.com/neokapi/neokapi/releases/download/v1.4.0/kapi-cli_1.4.0_linux_amd64.tar.gz)",
					"- [x] ",
					"`kapi doctor`",
				} {
					assert.Contains(t, string(out), span)
				}
				assert.Equal(t, 2, strings.Count(string(out), "`(no build for windows/arm64)`"), "in the prose and in the JSX text:\n%s", out)
			})
		}
	}
}
