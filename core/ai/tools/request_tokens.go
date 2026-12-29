package tools

import (
	"encoding/json"
	"maps"
	"slices"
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
// prompt that the tool renders. It adds the blocks that a request shows beside
// its own (nearTexts). Add gives it the blocks to draft, and Pass or PassTokens the
// others.
//
// It leaves out what only the finished request shows: the terms its texts use,
// an earlier version of a block, and a draft made a second time. The four
// characters tool.EstimateTokens counts as a token are fewer than the instructions
// have, which makes up for a part of that.
//
// It also leaves out the reasoning tokens that some models bill as output. How
// many there are depends on the model and has to be measured on billed requests,
// so a run with such a model bills more than the count.
//
// TestRequestTokens_MatchTheRequests compares the count with the requests of the
// tool.
type RequestTokens struct {
	// Redacted is set for texts that a redact step reads before the tool does.
	// The tool then sends each of them alone (draftsAlone), and the blocks given
	// to Add do not show it.
	Redacted bool

	// Together is how many documents are translated at the same time, at the least.
	// Small ones then share requests (SharedRequests).
	Together int

	t       *AITranslateTool
	handout int

	batch       int // the instructions and the schema of a request for several texts
	single      int // the instructions of a request for one text
	singleCoded int // the same for a text with inline codes
	item        int // the JSON around one text in the payload

	window       int // how many blocks on each side a request shows beside a block
	budget       int // the most tokens of a request for the blocks beside its own
	batchNearby  int // the rule about them in a request for several blocks
	singleNearby int // the same in a request for one block
	batchNote    int // the rule about a developer's note in a request for several blocks
	singleNote   int // the same in a request for one block
	batchFile    int // the rule about the numbers of the files in a shared request
	itemFile     int // the number of the file of one text in it

	done      hundredths // the requests that are complete
	documents map[string]*countedDocument
}

// hundredths of a token. A sum of them is exact in any order.
type hundredths int

// countedDocument is a document whose texts are being counted.
type countedDocument struct {
	fill  batchFill
	given int             // the blocks of the current handout
	open  *countedRequest // the request that the next text can join
	// closed is the requests that are full and still show blocks after theirs.
	closed []*countedRequest
	// small is a complete request that shares one if the document has no other.
	small  *countedRequest
	begun  int           // the requests of the document
	number int           // the number of the next text
	recent []countedText // the blocks before it, at most window
}

// countedText is a block that a request can show beside its own.
type countedText struct {
	text        int  // tokens
	translation int  // tokens of its translation, which it can get in this run
	translated  bool // it has the translation before the run
	own         bool // the tool drafts it
	drafted     bool // and a request before gives it the translation
}

type countedRequest struct {
	cost  int  // the output tokens of its texts, as batchFill counts them
	stays bool // it has a text that shares no request (staysWithItsFile)
	parts int  // the documents that have texts in it

	texts  int        // the texts in the request
	size   hundredths // what the texts add to the request and the reply
	single int        // the instructions, should the request stay at one text

	last   int // the number of its last text
	shown  int // the last number that is in the request or shown beside it
	beside int // the tokens of the blocks beside its own
	forms  int // how many requests show them: one for each form of a plural
	note   int // the tokens of the developer's notes about its texts
	noted  int // how many of the texts of a grouped request have one
}

// CountRequests returns a counter for the requests of the tool. handout is how
// many of the blocks to draft the caller gives the tool at a time, together with
// the document they are from (AITranslateConfig.Document). 0 gives it the whole
// document.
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
	beside := prompt.Context{Key: key, Before: []prompt.Nearby{{}}}
	withNearby := segment
	withNearby.Before = beside.Before
	withNote := segment
	withNote.Note = "n"
	withFile := segment
	withFile.File = 1
	oneOfFile := chars(p.Batch([]prompt.BatchSegment{withFile})) - one
	itemFile := chars(p.Batch([]prompt.BatchSegment{withFile, withFile})) - one - item - oneOfFile
	window := 0
	if t.contextPolicy == ContextNeighbours {
		window = t.contextWindow
	}
	return &RequestTokens{t: t, handout: handout, documents: map[string]*countedDocument{},
		window: window, budget: nearbyBudget(t.provider),
		batchNearby:  tokensOf(chars(p.Batch([]prompt.BatchSegment{withNearby})) - one),
		singleNearby: tokensOf(chars(p.SingleWithContext("", false, beside)) - chars(p.SingleWithContext("", false, prompt.Context{Key: key}))),
		batch:        tokensOf(one-item) + tokensOf(utf8.RuneCount(schema)),
		single:       tokensOf(chars(p.SingleWithContext("", false, prompt.Context{Key: key}))),
		singleCoded:  tokensOf(chars(p.SingleWithContext("", true, prompt.Context{Key: key}))),
		item:         tokensOf(item),
		batchNote:    tokensOf(chars(p.Batch([]prompt.BatchSegment{withNote})) - one),
		singleNote:   tokensOf(chars(p.SingleWithContext("", false, prompt.Context{Key: key, Note: withNote.Note})) - chars(p.SingleWithContext("", false, prompt.Context{Key: key}))),
		batchFile:    tokensOf(oneOfFile - itemFile),
		itemFile:     tokensOf(itemFile),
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
	key, note := 0, 0
	if r.t.contextPolicy != ContextNone {
		key = tool.EstimateTokens(blockKey(b))
		note = tool.EstimateTokens(prompt.BoundNote(blockNote(b)))
	}
	doc := r.document(document)
	size := func(text modelText) hundredths { return 100*hundredths(key) + translated(text) }
	text := modelTextOf(b.SourceRuns())
	if model.HasStructuredRuns(b.SourceRuns()) {
		// Each form of a plural or select is a request of its own.
		q := &countedRequest{note: note}
		doc.begun++
		_, _ = tool.TranslateStructures(b.SourceRuns(), func(seq []model.Run) ([]model.Run, error) {
			text := modelTextOf(seq)
			r.done += 100*hundredths(r.instructions(text)) + size(text)
			q.forms++
			return seq, nil
		})
		r.join(doc, q)
		doc.closed = append(doc.closed, q)
	} else if r.t.draftsAlone(b) || r.Redacted && !r.t.packsRedacted() {
		q := &countedRequest{texts: 1, size: size(text), single: r.instructions(text), forms: 1, note: note}
		doc.begun++
		r.join(doc, q)
		doc.closed = append(doc.closed, q)
	} else {
		if r.handout > 0 && doc.given == r.handout {
			// A request translates blocks of one handout. The next handout begins
			// with the translations of this one.
			doc.closed, doc.open = append(doc.closed, doc.open), nil
			doc.fill, doc.given = r.t.batchFill(), 0
			for i := range doc.recent {
				doc.recent[i].drafted = doc.recent[i].own
			}
		}
		doc.given++
		if doc.fill.opens(text.text) {
			if doc.open != nil {
				doc.closed = append(doc.closed, doc.open)
			}
			doc.open = &countedRequest{single: r.instructions(text), forms: 1, parts: 1}
			doc.begun++
		}
		doc.open.texts++
		doc.open.cost += estimateTokens(text.text)
		doc.open.stays = doc.open.stays || r.t.staysWithItsFile(b)
		doc.open.size += size(text)
		doc.open.note += note
		if note > 0 {
			doc.open.noted++
		}
		r.join(doc, doc.open)
	}
	next := countBeside(tool.EstimateTokens(model.RunsDisplayText(b.SourceRuns())))
	next.own, next.drafted = true, r.t.concurrency <= 1
	r.passed(doc, next)
}

// Pass counts the block as the next text of the document that the tool does not
// draft. A request for a block beside it shows it. translated reports whether it
// has a translation of its source, which the request then shows too.
func (r *RequestTokens) Pass(document string, b *model.Block, translated bool) {
	if r.t.limitOf(b).Untranslated {
		return
	}
	r.PassTokens(document, TokensBeside(b), translated)
}

// PassTokens is Pass for a block whose tokens the caller has kept (TokensBeside).
func (r *RequestTokens) PassTokens(document string, tokens int, translated bool) {
	if tokens == 0 {
		return
	}
	next := countBeside(tokens)
	next.translated = translated
	r.passed(r.document(document), next)
}

// TokensBeside is the tokens of a block's text in a request that shows it beside
// its own blocks, or 0 for a block that no request shows.
func TokensBeside(b *model.Block) int {
	if b == nil || !b.Translatable || b.SourceHeld() || NothingToDraft(b.SourceRuns()) {
		return 0
	}
	return tool.EstimateTokens(model.RunsDisplayText(b.SourceRuns()))
}

func countBeside(tokens int) countedText {
	return countedText{text: tokens, translation: tokens * translationPercent / 100}
}

func (r *RequestTokens) document(name string) *countedDocument {
	doc := r.documents[name]
	if doc == nil {
		doc = &countedDocument{fill: r.t.batchFill()}
		r.documents[name] = doc
	}
	return doc
}

// join puts the next text of the document in the request, which then shows the
// blocks before it (besideEach).
func (r *RequestTokens) join(doc *countedDocument, q *countedRequest) {
	first := doc.number - len(doc.recent)
	for i, t := range doc.recent {
		if first+i >= q.shown {
			r.show(q, t, t.translated || t.drafted)
		}
	}
	q.last, q.shown = doc.number, doc.number+1
}

// passed moves the document past its next text. The requests that end before it
// show it when it is in their window.
func (r *RequestTokens) passed(doc *countedDocument, t countedText) {
	n := doc.number
	doc.number++
	if r.window == 0 {
		for _, q := range doc.closed {
			r.complete(doc, q)
		}
		doc.closed = nil
		return
	}
	after := func(q *countedRequest) {
		if q != nil && q.last < n && n <= q.last+r.window {
			r.show(q, t, t.translated)
			q.shown = n + 1
		}
	}
	after(doc.open)
	wait := doc.closed[:0]
	for _, q := range doc.closed {
		after(q)
		if n >= q.last+r.window {
			r.complete(doc, q)
		} else {
			wait = append(wait, q)
		}
	}
	doc.closed = wait
	if doc.recent = append(doc.recent, t); len(doc.recent) > r.window {
		doc.recent = doc.recent[1:]
	}
}

// show adds a block to those the request shows beside its own, while there is
// room for it (nearbyBudget).
func (r *RequestTokens) show(q *countedRequest, t countedText, translated bool) {
	tokens := NearbyOverheadTokens + t.text
	if translated {
		tokens += NearbyOverheadTokens + t.translation
	}
	if q.beside+tokens <= r.budget {
		q.beside += tokens
	}
}

// complete counts a request that gets no more blocks.
func (r *RequestTokens) complete(doc *countedDocument, q *countedRequest) {
	if r.shares(doc, q) {
		doc.small = q
	} else {
		r.done += r.sizeOfRequest(q)
	}
}

// shares reports whether the blocks of the request can be in one with blocks of
// other documents. The tool offers them for one (AITranslateTool.shares), and the
// others wait only for the first request of a document.
func (r *RequestTokens) shares(doc *countedDocument, q *countedRequest) bool {
	return doc.begun == 1 && q.parts > 0 && !q.stays && !r.Redacted && r.t.sharesRequestOf(q.texts)
}

// Total returns the tokens of all texts so far, 0 without one. It takes the
// documents in the order of their names, and those next to each other share a request.
func (r *RequestTokens) Total() int {
	total := r.done
	var small []*countedRequest
	for _, name := range slices.Sorted(maps.Keys(r.documents)) {
		doc := r.documents[name]
		for _, q := range append(slices.Clone(doc.closed), doc.open, doc.small) {
			if q != nil && r.shares(doc, q) {
				small = append(small, q)
			} else {
				total += r.sizeOfRequest(q)
			}
		}
	}
	for _, q := range r.shared(small) {
		total += r.sizeOfRequest(&q)
	}
	return int(total+50) / 100
}

// shared returns the requests that the tools send for these, one for each document.
//
// How many documents share a request depends on when they are translated. Those that
// start together end at different times, so in a long run fewer of them wait for each
// other. The count is not to be lower than the bill, so a request gets the blocks of
// half of the documents that are translated at the same time, and is half full.
func (r *RequestTokens) shared(small []*countedRequest) (requests []countedRequest) {
	half := r.t.batchFill()
	half.maxBlocks, half.budget = half.maxBlocks/2, half.budget/2
	most := max(r.Together/2, 1)
	var fill batchFill
	for _, q := range small {
		last := len(requests) - 1
		if last < 0 || requests[last].parts == most || !fill.takes(q.texts, q.cost) {
			fill = half
			fill.takes(q.texts, q.cost)
			requests = append(requests, *q)
			continue
		}
		s := &requests[last]
		s.parts++
		s.texts += q.texts
		s.size += q.size
		s.beside += q.beside
		s.note += q.note
		s.noted += q.noted
	}
	return requests
}

// sizeOfRequest is the tokens of a request with the blocks it has now.
func (r *RequestTokens) sizeOfRequest(q *countedRequest) (size hundredths) {
	if q == nil {
		return 0
	}
	if q.parts > 1 {
		size += 100 * hundredths(r.batchFile+q.texts*r.itemFile)
	}
	switch q.texts {
	case 0:
	case 1:
		size += 100*hundredths(q.single) + q.size
	default:
		size += 100*hundredths(r.batch+q.texts*(r.item+ReplyItemOverheadTokens)) + q.size
	}
	if q.beside > 0 {
		rule := r.singleNearby
		if q.texts > 1 {
			rule = r.batchNearby
		}
		size += 100 * hundredths(q.forms*(rule+q.beside))
	}
	if q.note > 0 {
		rule := r.singleNote
		if q.texts > 1 {
			rule = r.batchNote + q.noted*NearbyOverheadTokens
		}
		size += 100 * hundredths(q.forms*(rule+q.note))
	}
	return size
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
