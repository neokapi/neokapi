// Package parse gives the words of an English text with their part of speech,
// their base form and the word that each depends on. It uses a small ONNX model
// (kniv-v8-small-en), which is not the default model of the plugin.
//
// The real engine has the build tag `onnx` (engine_onnx.go). The default build
// (engine_stub.go) links no native library and returns ErrNoONNX. The division
// into sentences and words and the search for the best tree are plain Go.
package parse

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/neokapi/neokapi/plugins/check/checkproto"
)

// ModelName is the model that the engine uses when a request has none.
const ModelName = "kniv-v8-small-en"

// Engine parses texts.
type Engine interface {
	// Parse returns the words of one English text. A sentence that is too long
	// for the model is left out.
	Parse(text, model string) ([]checkproto.Word, error)
	// Loaded reports whether the named model is in memory.
	Loaded(model string) bool
	// Close releases the model.
	Close() error
}

// ErrNoONNX is the error of the stub engine.
var ErrNoONNX = errors.New("check: built without ONNX support (rebuild with -tags onnx and the onnxruntime + tokenizer native libraries)")

const (
	// maxSentence is the longest sentence, in words, that the engine parses. A
	// longer one is a list or a dump and no sentence.
	maxSentence = 100
	// maxWindow is the most words that go to the model at once, unless one
	// sentence has more. The memory that the model needs depends on the longest
	// window, and the time depends on the number of words.
	maxWindow = 64
	// maxBytes limits a sentence, and the sentences that go to the model at
	// once, in bytes, with one space between the words. A long text without
	// spaces, such as an encoded value, is one word and many tokens.
	maxBytes = 1000
)

var (
	cliticRE = regexp.MustCompile(`(?i)^(.+?)(n['’]t|['’](?:s|re|ve|ll|d|m))$`)
	wordRE   = regexp.MustCompile(`(?:[A-Za-z]\.){2,}|(?:e\.g|i\.e|etc|vs|No)\.|\d+(?:[.,]\d+)*(?:%|st|nd|rd|th)?|[\p{L}\p{N}_]+(?:'[\p{L}\p{N}_]+|’[\p{L}\p{N}_]+)*(?:-[\p{L}\p{N}_]+(?:['’][\p{L}\p{N}_]+)*)*|\.\.\.|[^\p{L}\p{N}_\s]`)
	endRE    = regexp.MustCompile(`[.!?]["')\]”’]*\s+["'(\[“A-Z0-9]`)
	abbrRE   = regexp.MustCompile(`\b(?:e\.g|i\.e|vs|No|cf|Dr|Mr|Mrs)\.$`)
)

// abbrBytes is the length of the longest abbreviation, "Mrs.", with the byte
// before it.
const abbrBytes = 5

// span is a part of a text, in bytes.
type span struct{ start, end int }

// sentences divides a text into sentences.
func sentences(text string) (out []span) {
	open, from := 0, 0
	for from < len(text) {
		m := endRE.FindStringIndex(text[from:])
		if m == nil {
			break
		}
		cut := from + m[0] + 1 // after the full stop
		_, size := utf8.DecodeLastRuneInString(text[:from+m[1]])
		next := from + m[1] - size
		from = next
		if abbrRE.MatchString(text[max(open, cut-abbrBytes):cut]) {
			continue
		}
		out = append(out, span{open, len(strings.TrimRight(text[:next], " \t\r\n"))})
		open = next
	}
	if strings.TrimSpace(text[open:]) != "" {
		out = append(out, span{open, len(text)})
	}
	return out
}

// words divides a sentence into words. "don't" and "file's" are two words each,
// as in the texts that the model was trained on.
func words(text string, sentence span) (out []span) {
	for _, m := range wordRE.FindAllStringIndex(text[sentence.start:sentence.end], -1) {
		start, end := sentence.start+m[0], sentence.start+m[1]
		if c := cliticRE.FindStringSubmatchIndex(text[start:end]); c != nil {
			out = append(out, span{start, start + c[3]}, span{start + c[3], end})
			continue
		}
		out = append(out, span{start, end})
	}
	return out
}

// windows groups the sentences of a text into the parts that go to the model,
// without the sentences that are too long for it.
func windows(text string) (out [][][]span) {
	size, bytes := 0, 0
	for _, s := range sentences(text) {
		w := words(text, s)
		length := len(w) // the words with a space after each
		for _, word := range w {
			length += word.end - word.start
		}
		if len(w) == 0 || len(w) > maxSentence || length > maxBytes {
			continue
		}
		if len(out) == 0 || size+len(w) > maxWindow || bytes+length > maxBytes {
			out = append(out, nil)
			size, bytes = 0, 0
		}
		out[len(out)-1] = append(out[len(out)-1], w)
		size, bytes = size+len(w), bytes+length
	}
	return out
}

// join appends the words of one window, whose heads count from its first word.
func join(text, window []checkproto.Word) []checkproto.Word {
	base := len(text)
	for _, w := range window {
		if w.Head >= 0 {
			w.Head += base
		}
		text = append(text, w)
	}
	return text
}

// lemma applies a rule of the model, "<l or nothing>|<letters to cut>|<letters
// to add>", to a word.
func lemma(word, rule string) string {
	p := strings.SplitN(rule, "|", 3)
	if len(p) != 3 {
		return word
	}
	if p[0] != "" {
		word = strings.ToLower(word)
	}
	cut, _ := strconv.Atoi(p[1])
	r := []rune(word)
	return string(r[:max(0, len(r)-cut)]) + p[2]
}
