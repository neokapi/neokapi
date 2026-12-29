package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/neokapi/neokapi/core/ai/prompt"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/redaction"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sharedWait = 2 * time.Second

// sharedMock records the segments of every request for several blocks and
// translates each text to "[fr] " and the text. A request for one block is
// recorded as a request with that text. refuse, when set, can reject a request.
type sharedMock struct {
	*aiprovider.MockProvider
	mu       sync.Mutex
	requests [][]prompt.BatchSegment
	systems  []string
	refuse   func(ctx context.Context, segments []prompt.BatchSegment) (*aiprovider.ChatResponse, error)
}

func newSharedMock(t *testing.T) *sharedMock {
	m := &sharedMock{MockProvider: aiprovider.NewMockProvider()}
	m.ChatStructuredFunc = func(ctx context.Context, messages []aiprovider.Message, _ aiprovider.JSONSchema) (*aiprovider.ChatResponse, error) {
		var payload struct {
			Segments []prompt.BatchSegment `json:"segments"`
		}
		if err := json.Unmarshal([]byte(messages[len(messages)-1].Text()), &payload); err != nil {
			return nil, err
		}
		assert.True(t, aiprovider.PromptCacheOff(ctx), "no translation request is stored in a prompt cache")
		m.record(messages[0].Text(), payload.Segments)
		if m.refuse != nil {
			if resp, err := m.refuse(ctx, payload.Segments); resp != nil || err != nil {
				return resp, err
			}
		}
		return &aiprovider.ChatResponse{Content: groupReply(t, messages, func(s string) string { return "[fr] " + s }), Model: "test-model",
			Usage: aiprovider.TokenUsage{InputTokens: 1000, OutputTokens: 101, ReasoningTokens: 7}}, nil
	}
	m.TranslateFunc = func(ctx context.Context, req aiprovider.TranslateRequest) (*aiprovider.TranslateResponse, error) {
		segments := []prompt.BatchSegment{{Text: req.Source}}
		m.record("", segments)
		if m.refuse != nil {
			if _, err := m.refuse(ctx, segments); err != nil {
				return nil, err
			}
		}
		return &aiprovider.TranslateResponse{Translation: "[fr] " + req.Source, Confidence: 0.9, Model: "test-model",
			Usage: aiprovider.TokenUsage{InputTokens: 100, OutputTokens: 10}}, nil
	}
	return m
}

func (m *sharedMock) record(system string, segments []prompt.BatchSegment) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.systems = append(m.systems, system)
	m.requests = append(m.requests, segments)
}

// sizes is how many blocks each request has, in ascending order.
func (m *sharedMock) sizes() []int {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n []int
	for _, r := range m.requests {
		n = append(n, len(r))
	}
	slices.Sort(n)
	return n
}

// sharedFile is one file of a run.
type sharedFile struct {
	name   string
	blocks []*model.Block
	cfg    tools.AITranslateConfig
	place  tools.SharedPlace
	ctx    context.Context // that of the test when nil

	tool *tools.AITranslateTool
	err  error
}

func fileOf(name string, n int) *sharedFile {
	cfg := singleBlockConfig()
	cfg.BatchSize, cfg.MaxBlocks, cfg.BatchConcurrency = 0, 50, 5
	f := &sharedFile{name: name, cfg: cfg, place: tools.SharedPlace{Project: "project"}}
	for i := range n {
		f.blocks = append(f.blocks, model.NewBlock(fmt.Sprintf("%s.%d", name, i), fmt.Sprintf("%s text %d", name, i)))
	}
	return f
}

// translateShared translates the files at the same time, each with a tool of its
// own. Every file joins before the first one is translated.
func translateShared(t *testing.T, shared *tools.SharedRequests, p aiprovider.LLMProvider, files ...*sharedFile) {
	t.Helper()
	var wg sync.WaitGroup
	for _, f := range files {
		if f.ctx == nil {
			f.ctx = t.Context()
		}
		f.cfg.Shared = shared.Join(f.place)
		f.tool = tools.NewAITranslateTool(p, f.cfg)
	}
	for _, f := range files {
		wg.Go(func() {
			defer f.cfg.Shared.Leave()
			f.err = processBlocks(f.ctx, f.tool, f.blocks)
		})
	}
	wg.Wait()
}

func processBlocks(ctx context.Context, tl *tools.AITranslateTool, blocks []*model.Block) error {
	in, out := make(chan *model.Part, len(blocks)), make(chan *model.Part, len(blocks))
	for _, b := range blocks {
		in <- &model.Part{Type: model.PartBlock, Resource: b}
	}
	close(in)
	return tl.Process(ctx, in, out)
}

func (f *sharedFile) requireTranslated(t *testing.T) {
	t.Helper()
	require.NoError(t, f.err, f.name)
	for _, b := range f.blocks {
		require.Equal(t, "[fr] "+b.SourceText(), b.TargetText("fr"), "each block has its own translation")
	}
}

func TestSharedRequests_SmallFilesShareARequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newSharedMock(t)
		files := []*sharedFile{fileOf("a", 3), fileOf("b", 1), fileOf("c", 5)}
		start := time.Now()
		translateShared(t, tools.NewSharedRequests(sharedWait), m, files...)

		assert.Zero(t, time.Since(start), "the request is sent when every file has offered its blocks")
		require.Equal(t, []int{9}, m.sizes())
		assert.Contains(t, m.systems[0], "The segments are from several files")
		numbers := map[string]int{}
		for i, s := range m.requests[0] {
			assert.Equal(t, fmt.Sprintf("s%d", i+1), s.ID)
			name := s.Text[:1]
			if n, ok := numbers[name]; ok {
				assert.Equal(t, n, s.File, "the blocks of a file have one number")
			}
			numbers[name] = s.File
		}
		assert.ElementsMatch(t, []int{1, 2, 3}, []int{numbers["a"], numbers["b"], numbers["c"]})

		var sum aiprovider.TokenUsage
		for _, f := range files {
			f.requireTranslated(t)
			used := f.tool.TotalUsage()
			assert.Positive(t, used.InputTokens)
			sum = sum.Add(used)
		}
		assert.Equal(t, aiprovider.TokenUsage{InputTokens: 1000, OutputTokens: 101, ReasoningTokens: 7}, sum, "the shares have the sum of the request")
		assert.Greater(t, files[2].tool.TotalUsage().InputTokens, files[0].tool.TotalUsage().InputTokens, "a file pays for what it adds")
	})
}

func TestSharedRequests_ABlockIsShownBesideItsOwnFileAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newSharedMock(t)
		files := []*sharedFile{fileOf("a", 6), fileOf("b", 6)}
		for _, f := range files {
			for _, b := range f.blocks {
				f.cfg.Document = append(f.cfg.Document, tools.DocumentBlock{Block: b})
			}
			f.blocks = f.blocks[2:4]
		}
		translateShared(t, tools.NewSharedRequests(sharedWait), m, files...)

		require.Equal(t, []int{4}, m.sizes())
		for _, s := range m.requests[0] {
			beside := slices.Concat(s.Before, s.After)
			require.Len(t, beside, 2)
			for _, n := range beside {
				assert.Equal(t, s.Text[:1], n.Text[:1])
			}
		}
	})
}

func TestSharedRequests_OnlyTheSameInstructions(t *testing.T) {
	voice := func(name string) *coreprofile.VoiceProfile {
		return &coreprofile.VoiceProfile{ID: name, Name: name, Tone: coreprofile.ToneProfile{Guidelines: "Write like " + name + "."}}
	}
	for name, differ := range map[string]func(f *sharedFile){
		"another voice":    func(f *sharedFile) { f.cfg.Profile = voice("somebody") },
		"another term":     func(f *sharedFile) { f.cfg.TermRules = []coreprofile.TermRule{{Term: "text", Replacement: "texte"}} },
		"another language": func(f *sharedFile) { f.cfg.TargetLocale = "de" },
		"another place":    func(f *sharedFile) { f.place.Project = "another project" },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := newSharedMock(t)
				files := []*sharedFile{fileOf("a", 2), fileOf("b", 2), fileOf("c", 2)}
				differ(files[2])
				translateShared(t, tools.NewSharedRequests(sharedWait), m, files...)
				for _, f := range files {
					require.NoError(t, f.err)
				}
				assert.Equal(t, []int{2, 4}, m.sizes())
			})
		})
	}
}

// A request is as large as one of a single file can be.
func TestSharedRequests_AFullRequestIsSent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newSharedMock(t)
		var files []*sharedFile
		for i := range 8 {
			files = append(files, fileOf(strconv.Itoa(i), 20))
		}
		translateShared(t, tools.NewSharedRequests(sharedWait), m, files...)
		for _, f := range files {
			f.requireTranslated(t)
		}
		assert.Equal(t, []int{40, 40, 40, 40}, m.sizes())
	})
}

func TestSharedRequests_AFileWithManyBlocksWaitsForNobody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newSharedMock(t)
		shared := tools.NewSharedRequests(sharedWait)
		shared.Join(tools.SharedPlace{Project: "project"}) // a file that is never ready
		large := fileOf("large", 30)
		start := time.Now()
		translateShared(t, shared, m, large)
		large.requireTranslated(t)
		assert.Zero(t, time.Since(start))
	})
}

func TestSharedRequests_WaitsForALateFileAndNoLonger(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newSharedMock(t)
		shared := tools.NewSharedRequests(sharedWait)
		late := shared.Join(tools.SharedPlace{Project: "project"})
		defer late.Leave()
		files := []*sharedFile{fileOf("a", 2), fileOf("b", 2)}
		start := time.Now()
		translateShared(t, shared, m, files...)
		for _, f := range files {
			f.requireTranslated(t)
		}
		assert.Equal(t, sharedWait, time.Since(start))
		assert.Equal(t, []int{4}, m.sizes())

		// Nobody waits for a file that has left.
		late.Leave()
		start = time.Now()
		alone := fileOf("c", 2)
		translateShared(t, shared, m, alone)
		alone.requireTranslated(t)
		assert.Zero(t, time.Since(start))
	})
}

// The blocks of the other files are translated when the model rejects a request
// for a block of one file.
func TestSharedRequests_AFailedRequestIsSentAgainForEachFile(t *testing.T) {
	refused := errors.New("the content is not allowed")
	synctest.Test(t, func(t *testing.T) {
		m := newSharedMock(t)
		m.refuse = func(_ context.Context, segments []prompt.BatchSegment) (*aiprovider.ChatResponse, error) {
			if slices.ContainsFunc(segments, func(s prompt.BatchSegment) bool { return s.Text == "b text 1" }) {
				return nil, refused
			}
			return nil, nil
		}
		files := []*sharedFile{fileOf("a", 2), fileOf("b", 2), fileOf("c", 1)}
		translateShared(t, tools.NewSharedRequests(sharedWait), m, files...)
		files[0].requireTranslated(t)
		files[2].requireTranslated(t)
		require.ErrorIs(t, files[1].err, refused)
		assert.Equal(t, []int{1, 2, 2, 5}, m.sizes())
	})
}

func TestSharedRequests_AnIncompleteReplyIsPaidAndAskedAgain(t *testing.T) {
	for name, incomplete := range map[string]*aiprovider.ChatResponse{
		"cut off":  {Content: `{"translations":[{"id":"s1","te`, Truncated: true},
		"not JSON": {Content: "Here are your translations."},
	} {
		t.Run(name, func(t *testing.T) {
			incomplete.Usage = aiprovider.TokenUsage{InputTokens: 500, OutputTokens: 50}
			synctest.Test(t, func(t *testing.T) {
				m := newSharedMock(t)
				m.refuse = func(_ context.Context, segments []prompt.BatchSegment) (*aiprovider.ChatResponse, error) {
					if len(segments) > 2 {
						return incomplete, nil
					}
					return nil, nil
				}
				files := []*sharedFile{fileOf("a", 2), fileOf("b", 2)}
				translateShared(t, tools.NewSharedRequests(sharedWait), m, files...)
				var sum aiprovider.TokenUsage
				for _, f := range files {
					f.requireTranslated(t)
					sum = sum.Add(f.tool.TotalUsage())
				}
				assert.Equal(t, []int{2, 2, 4}, m.sizes())
				assert.Equal(t, 500+2*1000, sum.InputTokens)
				assert.Equal(t, 50+2*101, sum.OutputTokens)
			})
		})
	}
}

// A translation that is missing in the reply is asked for again on its own, as in
// a request of one file.
func TestSharedRequests_AMissingTranslationIsAskedForAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newSharedMock(t)
		m.refuse = func(_ context.Context, segments []prompt.BatchSegment) (*aiprovider.ChatResponse, error) {
			if len(segments) < 2 {
				return nil, nil
			}
			reply := map[string]any{}
			var translations []map[string]string
			for _, s := range segments {
				if s.Text != "b text 0" {
					translations = append(translations, map[string]string{"id": s.ID, "text": "[fr] " + s.Text})
				}
			}
			reply["translations"] = translations
			content, err := json.Marshal(reply)
			return &aiprovider.ChatResponse{Content: string(content), Model: "test-model"}, err
		}
		files := []*sharedFile{fileOf("a", 2), fileOf("b", 2)}
		translateShared(t, tools.NewSharedRequests(sharedWait), m, files...)
		for _, f := range files {
			f.requireTranslated(t)
		}
		assert.Equal(t, []int{1, 4}, m.sizes())
	})
}

// A file that is stopped takes nothing from the others, whether the request has
// begun or not.
func TestSharedRequests_AStoppedFileLeavesTheOthers(t *testing.T) {
	for name, stopDuringRequest := range map[string]bool{"while it waits": false, "during the request": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := newSharedMock(t)
				shared := tools.NewSharedRequests(sharedWait)
				ctx, stop := context.WithCancel(t.Context())
				defer stop()
				if stopDuringRequest {
					m.refuse = func(ctx context.Context, _ []prompt.BatchSegment) (*aiprovider.ChatResponse, error) {
						stop()
						synctest.Wait()
						return nil, ctx.Err()
					}
				} else {
					late := shared.Join(tools.SharedPlace{Project: "project"})
					defer late.Leave()
					go func() {
						time.Sleep(sharedWait / 2)
						stop()
					}()
				}
				files := []*sharedFile{fileOf("a", 2), fileOf("b", 2), fileOf("c", 2)}
				files[0].ctx = ctx
				translateShared(t, shared, m, files...)
				require.ErrorIs(t, files[0].err, context.Canceled)
				files[1].requireTranslated(t)
				files[2].requireTranslated(t)
				want := 4
				if stopDuringRequest {
					want = 6
				}
				assert.Equal(t, []int{want}, m.sizes())
			})
		})
	}
}

func TestSharedRequests_EveryFileStoppedStopsTheRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newSharedMock(t)
		ctx, stop := context.WithCancel(t.Context())
		m.refuse = func(ctx context.Context, _ []prompt.BatchSegment) (*aiprovider.ChatResponse, error) {
			stop()
			<-ctx.Done()
			return nil, ctx.Err()
		}
		files := []*sharedFile{fileOf("a", 2), fileOf("b", 2)}
		for _, f := range files {
			f.ctx = ctx
		}
		translateShared(t, tools.NewSharedRequests(sharedWait), m, files...)
		for _, f := range files {
			require.ErrorIs(t, f.err, context.Canceled)
		}
		assert.Equal(t, []int{4}, m.sizes())
	})
}

// A file with a length limit, and one with a redacted block, send requests of
// their own.
func TestSharedRequests_LimitsAndRedactedBlocksStayWithTheirFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newSharedMock(t)
		files := []*sharedFile{fileOf("a", 2), fileOf("b", 2), fileOf("c", 3), fileOf("d", 4)}
		files[2].blocks[1].DisplayHint = &model.DisplayHint{MaxLength: 30}
		files[3].blocks[2].SetAnno(redaction.SecretAnnotationKey, &redaction.SecretAnnotation{Policy: &redaction.Policy{}})
		translateShared(t, tools.NewSharedRequests(sharedWait), m, files...)
		for _, f := range files {
			f.requireTranslated(t)
		}
		assert.Equal(t, []int{3, 4, 4}, m.sizes())
		for _, r := range m.requests {
			names := map[string]bool{}
			for _, s := range r {
				names[s.Text[:1]] = true
			}
			assert.True(t, len(names) == 1 || names["a"] && names["b"] && len(names) == 2, "%v", names)
		}
	})
}

// The nil set and the nil file share nothing.
func TestSharedRequests_None(t *testing.T) {
	m := newSharedMock(t)
	files := []*sharedFile{fileOf("a", 2), fileOf("b", 1)}
	translateShared(t, nil, m, files...)
	for _, f := range files {
		f.requireTranslated(t)
	}
	assert.Equal(t, []int{1, 2}, m.sizes())
	assert.NotContains(t, m.systems[0]+m.systems[1], "several files")
}
