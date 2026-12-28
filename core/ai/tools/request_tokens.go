package tools

import (
	"encoding/json"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/ai/prompt"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/tool"
)

// translationPercent is the tokens of a translation for every hundred tokens
// tool.EstimateTokens counts in its source. Measured with the o200k tokenizer
// over the translations in this repository, it is between 100 and 135 for
// Arabic, Dutch, French, German, Japanese and Norwegian, with the highest value
// for Norwegian documentation.
const translationPercent = 135

// RequestTokens counts the tokens that a translate tool's requests bill,
// without making a request.
//
// A provider bills a request for everything in it: the instructions, the voice
// and the reply schema once, and for each text the text, the JSON around it and
// its translation. So RequestTokens groups the texts of a document into requests
// as the tool does (batchFill), and takes the size of the instructions from the
// prompt that the tool renders.
//
// It leaves out what only the finished request shows: the terms its texts use,
// the texts around it, an earlier version of a text, and a draft made a second
// time. The four characters tool.EstimateTokens counts as a token are fewer than
// the instructions have, which makes up for a part of that.
//
// It also leaves out the reasoning tokens that some models bill as output. How
// many there are depends on the model and has to be measured on billed requests,
// so a run with such a model bills more than the count.
//
// TestRequestTokens_MatchTheRequests compares the count with the requests of the
// tool.
type RequestTokens struct {
	t       *AITranslateTool
	handout int

	batch       int // the instructions and the schema of a request for several texts
	single      int // the instructions of a request for one text
	singleCoded int // the same for a text with inline codes
	item        int // the JSON around one text in the payload

	done hundredths // the requests that are complete
	open map[string]*openRequest
}

// hundredths of a token. A sum of them is exact in any order.
type hundredths int

// openRequest is the request that the next text of a document can join.
type openRequest struct {
	fill   batchFill
	given  int        // the texts of the current handout
	texts  int        // the texts in the request
	size   hundredths // what the texts add to the request and the reply
	single int        // the instructions, should the request stay at one text
}

// CountRequests returns a counter for the requests of the tool. handout is how
// many texts of a document the caller gives the tool at a time. 0 gives it the
// whole document.
func (t *AITranslateTool) CountRequests(handout int) *RequestTokens {
	p := prompt.Translate{SourceLocale: t.sourceLocale, TargetLocale: t.targetLocale,
		VoiceGuide: t.voiceGuide, Instruction: t.instruction}
	var key string
	if t.contextPolicy != ContextNone {
		key = "k"
	}
	segment := prompt.BatchSegment{ID: "s1", Key: key}
	chars := func(turns []prompt.Turn) (n int) {
		for _, turn := range turns {
			n += utf8.RuneCountInString(turn.Text)
		}
		return n
	}
	// Marshalling a schema of maps and strings cannot fail.
	schema, _ := json.Marshal(batchTranslationSchema())
	one := chars(p.Batch([]prompt.BatchSegment{segment}))
	item := chars(p.Batch([]prompt.BatchSegment{segment, segment})) - one
	return &RequestTokens{t: t, handout: handout, open: map[string]*openRequest{},
		batch:       tokensOf(one-item) + tokensOf(utf8.RuneCount(schema)),
		single:      tokensOf(chars(p.SingleWithContext("", false, prompt.Context{Key: key}))),
		singleCoded: tokensOf(chars(p.SingleWithContext("", true, prompt.Context{Key: key}))),
		item:        tokensOf(item),
	}
}

// tokensOf is tool.EstimateTokens for a number of characters.
func tokensOf(chars int) int { return (chars + 3) / 4 }

// Add counts the block as the next text of the document that the tool drafts.
// The blocks of several documents can come in any order.
func (r *RequestTokens) Add(document string, b *model.Block) {
	if b == nil || NothingToDraft(b.SourceRuns()) {
		return
	}
	key := 0
	if r.t.contextPolicy != ContextNone {
		key = tool.EstimateTokens(blockKey(b))
	}
	if model.HasStructuredRuns(b.SourceRuns()) {
		// Each form of a plural or select is a request of its own.
		_, _ = tool.TranslateStructures(b.SourceRuns(), func(seq []model.Run) ([]model.Run, error) {
			text := modelTextOf(seq)
			r.done += 100*hundredths(r.instructions(text)+key) + translated(text)
			return seq, nil
		})
		return
	}
	text := modelTextOf(b.SourceRuns())
	if r.t.draftsAlone(b) {
		r.done += 100*hundredths(r.instructions(text)+key) + translated(text)
		return
	}
	doc := r.open[document]
	if doc == nil {
		doc = &openRequest{fill: r.t.batchFill()}
		r.open[document] = doc
	}
	if r.handout > 0 && doc.given == r.handout {
		doc.given, doc.fill = 0, r.t.batchFill()
	}
	doc.given++
	if doc.fill.opens(text.text) {
		r.done += r.sizeOf(doc)
		doc.texts, doc.size, doc.single = 0, 0, r.instructions(text)
	}
	doc.texts++
	doc.size += 100*hundredths(key) + translated(text)
}

// Total returns the tokens of all texts so far, 0 without one.
func (r *RequestTokens) Total() int {
	total := r.done
	for _, doc := range r.open {
		total += r.sizeOf(doc)
	}
	return int(total+50) / 100
}

// sizeOf is the tokens of a request with the texts it has now.
func (r *RequestTokens) sizeOf(q *openRequest) hundredths {
	switch q.texts {
	case 0:
		return 0
	case 1:
		return 100*hundredths(q.single) + q.size
	default:
		return 100*hundredths(r.batch+q.texts*(r.item+ReplyItemOverheadTokens)) + q.size
	}
}

func (r *RequestTokens) instructions(text modelText) int {
	if text.coded {
		return r.singleCoded
	}
	return r.single
}

// translated is the tokens of a text and of its translation.
func translated(text modelText) hundredths {
	return hundredths(tool.EstimateTokens(text.text) * (100 + translationPercent))
}
