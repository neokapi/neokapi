package rulesview

import (
	"iter"
	"reflect"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Source is the text of a project's source as far as some questions want it.
// Each block is read once, as it is added, and kept only when the questions may
// read it, under the wordings it may write. Counting a question then touches
// the blocks that may write its own wordings and no others, however many
// questions and blocks there are.
type Source struct {
	blocks []Block
	// files are the blocks of each file in Wanted.Files, and holds the blocks
	// that may write each wording in Wanted.Words, by its caseless spelling.
	files, holds map[string][]int
	// starts are the wordings by the word they begin with, and others those
	// that begin with no letter, digit or underscore.
	starts map[string][]string
	// first are the bytes those words begin with.
	first  [256]bool
	others []string
}

// NewSource is a Source with no block, for questions that read wanted.
func NewSource(wanted Wanted) *Source {
	s := &Source{files: map[string][]int{}, holds: map[string][]int{}, starts: map[string][]string{}}
	for _, path := range wanted.Files {
		s.files[path] = nil
	}
	for _, w := range wanted.Words {
		w = wordingKey(w)
		if _, known := s.holds[w]; known || w == "" {
			continue
		}
		s.holds[w] = nil
		if first, begins, ok := nextWord(w, 0); ok && begins == 0 {
			s.starts[first] = append(s.starts[first], w)
			s.first[w[0]] = true
		} else {
			s.others = append(s.others, w)
		}
	}
	return s
}

// SourceOf is a Source over blocks a caller holds, in reading order.
func SourceOf(wanted Wanted, blocks []Block) *Source {
	s := NewSource(wanted)
	for _, b := range blocks {
		s.Add(b)
	}
	return s
}

// Add reads the next block of the project, in reading order.
//
// A FormMatcher finds a wording only where a word of the text begins, so a
// wording is looked for at the words that equal its first one. What is kept
// holds the wording in some case, and may hold it as part of a longer word: a
// FormMatcher decides.
func (s *Source) Add(b Block) {
	at := len(s.blocks)
	_, kept := s.files[b.Path]
	if kept {
		s.files[b.Path] = append(s.files[b.Path], at)
	}
	hold := func(w string) {
		if on := s.holds[w]; len(on) == 0 || on[len(on)-1] != at {
			s.holds[w] = append(on, at)
		}
		kept = true
	}
	if len(s.holds) > 0 {
		text := caseless(b.Text)
		for _, w := range s.others {
			if strings.Contains(text, w) {
				hold(w)
			}
		}
		if strings.ContainsRune(b.Text, iotaSubscript) {
			for w := range s.holds {
				if strings.Contains(text, w) {
					hold(w)
				}
			}
		}
		for word, from, ok := nextWord(text, 0); ok; word, from, ok = nextWord(text, from+len(word)) {
			if !s.first[word[0]] {
				continue
			}
			for _, w := range s.starts[word] {
				if strings.HasPrefix(text[from:], w) {
					hold(w)
				}
			}
		}
	}
	if kept {
		s.blocks = append(s.blocks, b)
	}
}

// Len is how many blocks are kept.
func (s *Source) Len() int { return len(s.blocks) }

// Size is about how many bytes the kept blocks take.
func (s *Source) Size() int {
	size := cap(s.blocks) * int(reflect.TypeFor[Block]().Size())
	for _, b := range s.blocks {
		size += len(b.Text) + len(b.Doc) + len(b.Key) + len(b.Name)
	}
	for _, places := range []map[string][]int{s.files, s.holds} {
		for name, at := range places {
			size += len(name) + cap(at)*int(reflect.TypeFor[int]().Size())
		}
	}
	return size
}

// inFile yields the blocks of a file in Wanted.Files, in reading order.
func (s *Source) inFile(path string) iter.Seq[Block] { return s.at(s.files[path]) }

// holding yields the blocks that may write any of forms, in reading order. The
// forms are among Wanted.Words.
func (s *Source) holding(forms []string) iter.Seq[Block] {
	var at []int
	for _, f := range forms {
		at = append(at, s.holds[wordingKey(f)]...)
	}
	slices.Sort(at)
	return s.at(slices.Compact(at))
}

func (s *Source) at(places []int) iter.Seq[Block] {
	return func(yield func(Block) bool) {
		for _, i := range places {
			if !yield(s.blocks[i]) {
				return
			}
		}
	}
}

// wordingKey is a wording as a Source looks for it. A FormMatcher drops the
// space around one too.
func wordingKey(wording string) string { return caseless(strings.TrimSpace(wording)) }

// nextWord is the first run of word characters of a caseless text that begins
// at from or after it, and where it begins.
func nextWord(text string, from int) (word string, begins int, ok bool) {
	begins = from
	for begins < len(text) {
		in, size := wordRuneAt(text, begins)
		if in {
			break
		}
		begins += size
	}
	end := begins
	for end < len(text) {
		in, size := wordRuneAt(text, end)
		if !in {
			break
		}
		end += size
	}
	return text[begins:end], begins, end > begins
}

// wordRuneAt reports whether the character at i is a word's, and its length.
func wordRuneAt(text string, i int) (in bool, size int) {
	if c := text[i]; c < utf8.RuneSelf {
		return 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '_', 1
	}
	r, size := utf8.DecodeRuneInString(text[i:])
	return isWordRune(r), size
}

// iotaSubscript is the one mark that is a letter in another case. A FormMatcher
// takes it for part of a word when case does not matter, and for the end of one
// when it does.
const iotaSubscript = '\u0345'

// isWordRune reports whether a FormMatcher that ignores case takes r for part
// of a word.
func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' || r == iotaSubscript
}

// caseless is s with each letter as the first of the letters a regular
// expression takes for it in any case ((?i) goes by unicode.SimpleFold), so two
// texts that differ in case alone are equal.
func caseless(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case 'a' <= r && r <= 'z':
			return r - 'a' + 'A'
		case r < utf8.RuneSelf:
			return r
		}
		first := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			first = min(first, next)
		}
		return first
	}, s)
}
