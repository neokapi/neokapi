//go:build onnx

package parse

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"sync"

	"github.com/daulet/tokenizers"
	ort "github.com/yalue/onnxruntime_go"

	"github.com/neokapi/neokapi/plugins/check/checkproto"
	"github.com/neokapi/neokapi/plugins/check/internal/model"
	"github.com/neokapi/neokapi/plugins/check/internal/ortenv"
)

// maxTokens is the longest input of the model in tokens (max_subwords in its
// onnx_meta.json). A byte is at most one token, so maxBytes keeps a window below
// it, unless the tokenizer replaces a character with a longer one.
const maxTokens = 1024

type onnxEngine struct {
	mu     sync.Mutex
	models map[string]*parser
}

// parser is one loaded model: a graph for the tags, the lemmas and the heads,
// and a graph for the relation of each word to its head.
type parser struct {
	tokens *tokenizers.Tokenizer
	words  *ort.DynamicAdvancedSession
	deps   *ort.DynamicAdvancedSession
	labels labels
}

type labels struct {
	Pos, Lemma, Dep []string
}

// NewEngine returns the ONNX engine. It loads the model on the first text, so a
// host that only compares texts does not pay for it.
func NewEngine() Engine {
	return &onnxEngine{models: map[string]*parser{}}
}

func (e *onnxEngine) Loaded(name string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.models[name] != nil
}

func (e *onnxEngine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	var errs []error
	for _, p := range e.models {
		errs = append(errs, p.words.Destroy(), p.deps.Destroy())
		p.tokens.Close()
	}
	e.models = map[string]*parser{}
	return errors.Join(errs...)
}

func (e *onnxEngine) get(name string) (*parser, error) {
	if p := e.models[name]; p != nil {
		return p, nil
	}
	if err := ortenv.Init(); err != nil {
		return nil, err
	}
	root, err := model.ModelsRoot()
	if err != nil {
		return nil, err
	}
	dir, err := model.Dir(name, root)
	if err != nil {
		return nil, err
	}
	p, err := load(dir)
	if err != nil {
		return nil, fmt.Errorf("check: load %s: %w", name, err)
	}
	e.models[name] = p
	return p, nil
}

func load(dir string) (*parser, error) {
	raw, err := os.ReadFile(dir + "/onnx_meta.json")
	if err != nil {
		return nil, err
	}
	var meta struct {
		Labels labels `json:"labels"`
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, fmt.Errorf("onnx_meta.json: %w", err)
	}
	options, err := ort.NewSessionOptions()
	if err != nil {
		return nil, err
	}
	defer func() { _ = options.Destroy() }()
	// More threads use four to five times the processor time for almost no
	// gain, because a text is short.
	if err := options.SetIntraOpNumThreads(1); err != nil {
		return nil, err
	}
	tokens, err := tokenizers.FromFile(dir + "/tokenizer.json")
	if err != nil {
		return nil, fmt.Errorf("tokenizer.json: %w", err)
	}
	words, err := ort.NewDynamicAdvancedSession(dir+"/plain-q8e.onnx",
		[]string{"input_ids", "attention_mask", "first_subword", "word_mask", "sent_of_word", "sent_ids"},
		[]string{"pos", "lemma", "arc", "rel_dep", "rel_head"}, options)
	if err != nil {
		tokens.Close()
		return nil, err
	}
	deps, err := ort.NewDynamicAdvancedSession(dir+"/dep_rel-int8.onnx",
		[]string{"rel_dep", "rel_head", "head"}, []string{"dep_rel"}, options)
	if err != nil {
		tokens.Close()
		return nil, errors.Join(err, words.Destroy())
	}
	return &parser{tokens: tokens, words: words, deps: deps, labels: meta.Labels}, nil
}

// Parse implements [Engine].
func (e *onnxEngine) Parse(text, name string) ([]checkproto.Word, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p, err := e.get(name)
	if err != nil {
		return nil, err
	}
	var out []checkproto.Word
	for _, w := range windows(text) {
		words, err := p.parse(text, w)
		if err != nil {
			return nil, fmt.Errorf("check: parse: %w", err)
		}
		out = join(out, words)
	}
	return out, nil
}

// tensors are the values of one run, freed together.
type tensors []ort.Value

func (ts tensors) free() {
	for _, t := range ts {
		if t != nil {
			_ = t.Destroy()
		}
	}
}

func add[T ort.TensorData](ts *tensors, data []T) (ort.Value, error) {
	t, err := ort.NewTensor(ort.NewShape(1, int64(len(data))), data)
	if err != nil {
		return nil, err
	}
	*ts = append(*ts, t)
	return t, nil
}

// row returns row i of the last two dimensions of an output.
func row(v ort.Value, i int) []float32 {
	t := v.(*ort.Tensor[float32])
	shape := t.GetShape()
	n := int(shape[len(shape)-1])
	return t.GetData()[i*n : (i+1)*n]
}

func best(scores []float32) int {
	at := 0
	for i, v := range scores {
		if v > scores[at] {
			at = i
		}
	}
	return at
}

// parse runs the model over the sentences of one window. The heads it returns
// count from the first word of the window. A window with too many tokens for the
// model has no words.
func (p *parser) parse(text string, window [][]span) ([]checkproto.Word, error) {
	var spans []span
	var sentenceOf []int64
	sentenceIDs := make([]int64, len(window))
	for i, s := range window {
		sentenceIDs[i] = int64(i)
		spans = append(spans, s...)
		for range s {
			sentenceOf = append(sentenceOf, int64(i))
		}
	}
	// The model reads the words with one space between them. The tokenizer
	// returns byte offsets into that text.
	forms, starts := make([]string, len(spans)), make([]int, len(spans))
	at := 0
	for i, s := range spans {
		forms[i], starts[i] = text[s.start:s.end], at
		at += len(forms[i]) + 1
	}
	enc := p.tokens.EncodeWithOptions(strings.Join(forms, " "), true, tokenizers.WithReturnOffsets())
	if len(enc.IDs) > maxTokens {
		return nil, nil
	}
	ids, attention := make([]int64, len(enc.IDs)), make([]int64, len(enc.IDs))
	first, mask := make([]int64, len(spans)), make([]bool, len(spans))
	for i, id := range enc.IDs {
		ids[i], attention[i] = int64(id), 1
		if o := enc.Offsets[i]; o[1] > o[0] {
			if w := sort.SearchInts(starts, int(o[1])) - 1; !mask[w] {
				first[w], mask[w] = int64(i), true
			}
		}
	}

	var ts tensors
	defer func() { ts.free() }()
	in := make([]ort.Value, 0, 6)
	for _, data := range [][]int64{ids, attention, first} {
		t, err := add(&ts, data)
		if err != nil {
			return nil, err
		}
		in = append(in, t)
	}
	t, err := add(&ts, mask)
	if err != nil {
		return nil, err
	}
	in = append(in, t)
	for _, data := range [][]int64{sentenceOf, sentenceIDs} {
		t, err := add(&ts, data)
		if err != nil {
			return nil, err
		}
		in = append(in, t)
	}
	out := make([]ort.Value, 5)
	err = p.words.Run(in, out)
	ts = append(ts, out...)
	if err != nil {
		return nil, err
	}
	pos, lemmas, arcs := out[0], out[1], out[2]

	heads := make([]int64, 0, len(spans)) // 0 is the root, else the word + 1
	for _, s := range window {
		base := len(heads)
		for i, h := range tree(arcScores(arcs, base, len(s))) {
			switch {
			case i == 0:
			case h == 0:
				heads = append(heads, 0)
			default:
				heads = append(heads, int64(base+h))
			}
		}
	}
	ht, err := add(&ts, heads)
	if err != nil {
		return nil, err
	}
	rel := make([]ort.Value, 1)
	err = p.deps.Run([]ort.Value{out[3], out[4], ht}, rel)
	ts = append(ts, rel...)
	if err != nil {
		return nil, err
	}

	words := make([]checkproto.Word, len(spans))
	for i, s := range spans {
		words[i] = checkproto.Word{
			Start: s.start, End: s.end,
			Lemma:    lemma(forms[i], p.labels.Lemma[best(row(lemmas, i))]),
			Tag:      p.labels.Pos[best(row(pos, i))],
			Head:     int(heads[i]) - 1,
			Relation: p.labels.Dep[best(row(rel[0], i))],
		}
	}
	return words, nil
}

// arcScores returns the scores of the heads within one sentence of n words, the
// first of which is word base of the window.
func arcScores(arcs ort.Value, base, n int) [][]float64 {
	scores := make([][]float64, n+1)
	for i := range scores {
		scores[i] = make([]float64, n+1)
		for j := range scores[i] {
			scores[i][j] = math.Inf(-1)
		}
		if i == 0 {
			continue
		}
		r := row(arcs, base+i-1)
		scores[i][0] = float64(r[0])
		for j := 1; j <= n; j++ {
			if j != i {
				scores[i][j] = float64(r[base+j])
			}
		}
	}
	return scores
}
