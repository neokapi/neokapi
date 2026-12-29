package tools

import (
	"context"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/neokapi/neokapi/core/ai/prompt"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// SharedRequests puts blocks of several files in one request. A request has the
// instructions and the voice once, so a request with the few blocks of a small
// file is mostly instructions.
//
// Every file has a tool of its own, and the tools run at the same time
// (AITranslateConfig.Shared). A tool with few blocks to send offers them and
// waits for the blocks of other files. The request is sent when it is full, when
// every file of the place has sent or offered its first blocks, or when the first
// offer has waited long enough. Each tool then takes its own translations from
// the reply and checks, stores and reports them as for a request of its own.
//
// Files share a request only when the tool would give the model the same
// instructions, voice and terms for them, and only at one place (SharedPlace). The
// blocks shown beside a block are from its own file. A redacted block is never in a
// shared request.
//
// A shared request that fails, or whose reply cannot be read, gives no file a
// translation, and each tool then sends a request of its own. So a block that the
// model rejects affects only its own file.
type SharedRequests struct {
	wait time.Duration

	mu     sync.Mutex
	places map[SharedPlace]*filesAtPlace
}

// NewSharedRequests returns an empty set. wait is the longest time that a file
// waits for the blocks of others.
func NewSharedRequests(wait time.Duration) *SharedRequests {
	return &SharedRequests{wait: wait, places: map[SharedPlace]*filesAtPlace{}}
}

// SharedPlace is where a file is. Files share a request only at the same place.
type SharedPlace struct {
	Workspace string
	Project   string
	Stream    string
	Language  string // the target language
	Provider  string // the configuration of the provider, and so the account that pays
	Model     string
}

// filesAtPlace is the files that can share requests with each other.
type filesAtPlace struct {
	files    int                       // the files that are being translated
	expected int                       // those of them that have sent and offered nothing yet
	open     map[string]*sharedRequest // the requests that wait for more blocks, by their instructions
}

// SharedFile is a file that can share requests with others. The nil value shares
// none.
type SharedFile struct {
	of       *SharedRequests
	place    SharedPlace
	expected bool
	left     bool
}

// Join adds a file to those at the place. The caller calls it before it prepares
// the file, so that the other files wait for it, and calls Leave at the end.
func (s *SharedRequests) Join(place SharedPlace) *SharedFile {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.places[place]
	if p == nil {
		p = &filesAtPlace{open: map[string]*sharedRequest{}}
		s.places[place] = p
	}
	p.files++
	p.expected++
	return &SharedFile{of: s, place: place, expected: true}
}

// Leave removes the file. Calling it again does nothing.
func (f *SharedFile) Leave() {
	if f == nil {
		return
	}
	f.of.mu.Lock()
	defer f.of.mu.Unlock()
	if f.left {
		return
	}
	f.arrived()
	f.left = true
	p := f.of.places[f.place]
	if p.files--; p.files == 0 {
		delete(f.of.places, f.place)
	}
}

// sendsAlone records that the file sends a request of its own, so no other file
// waits for it.
func (f *SharedFile) sendsAlone() {
	if f == nil {
		return
	}
	f.of.mu.Lock()
	defer f.of.mu.Unlock()
	if !f.left {
		f.arrived()
	}
}

// arrived records that the others wait for this file no longer, and sends the
// open requests when they wait for no other file. The caller holds the lock.
func (f *SharedFile) arrived() {
	p := f.of.places[f.place]
	if f.expected {
		f.expected = false
		p.expected--
	}
	if p.expected > 0 {
		return
	}
	for key := range p.open {
		p.send(key)
	}
}

// sharedRequest is a request with a part for each file.
type sharedRequest struct {
	fill  batchFill
	parts []*sharedPart
	sent  bool          // it takes no more blocks, and one of its files has the turn
	asked bool          // the file with the turn has begun the request
	done  chan struct{} // closed when the reply is there, or there is none
}

// sharedPart is the blocks of one file in a request.
type sharedPart struct {
	ctx      context.Context
	provider aiprovider.LLMProvider
	prompt   prompt.Translate
	segments []prompt.BatchSegment

	turn chan struct{} // receives when this file is to make the request

	// The result, once the request is done. replied is false when the file has to
	// send its own request. usage can be set without a reply.
	replied      bool
	translations map[int]string // by the index in segments
	usage        aiprovider.TokenUsage
	model        string
}

// send takes the request from the open ones and gives the turn to its first
// file. The caller holds the lock.
func (p *filesAtPlace) send(key string) {
	r := p.open[key]
	delete(p.open, key)
	r.sent = true
	r.parts[0].turn <- struct{}{}
}

// offer adds the part to a request with the same instructions (key) and returns
// when that request is done, with the part's share of its tokens. part.replied is
// then false if the file has to send its own request. fill is the size of an empty
// request. After an error the result of the part is not to be read, because the
// request of the other files can still be running.
func (f *SharedFile) offer(ctx context.Context, key string, fill batchFill, part *sharedPart) (aiprovider.TokenUsage, error) {
	s := f.of
	part.ctx, part.turn = ctx, make(chan struct{}, 1)

	s.mu.Lock()
	place := s.places[f.place]
	cost := 0
	for _, segment := range part.segments {
		cost += estimateTokens(segment.Text)
	}
	r := place.open[key]
	if r != nil && !r.fill.takes(len(part.segments), cost) {
		place.send(key)
		r = nil
	}
	if r == nil {
		r = &sharedRequest{fill: fill, done: make(chan struct{})}
		r.fill.takes(len(part.segments), cost)
		place.open[key] = r
	}
	r.parts = append(r.parts, part)
	if r.fill.blocks >= r.fill.maxBlocks {
		place.send(key)
	}
	f.arrived()
	s.mu.Unlock()

	waited := time.NewTimer(s.wait)
	defer waited.Stop()
	for {
		select {
		case <-r.done:
			return part.usage, ctx.Err()
		case <-part.turn:
			s.ask(ctx, r)
		case <-waited.C:
			s.mu.Lock()
			if !r.sent {
				place.send(key)
			}
			s.mu.Unlock()
		case <-ctx.Done():
			s.withdraw(place, key, r, part)
			return aiprovider.TokenUsage{}, ctx.Err()
		}
	}
}

// withdraw takes the part of a file that stopped out of a request that has not
// begun, and passes its turn on.
func (s *SharedRequests) withdraw(place *filesAtPlace, key string, r *sharedRequest, part *sharedPart) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.asked {
		return
	}
	r.parts = slices.DeleteFunc(r.parts, func(p *sharedPart) bool { return p == part })
	switch {
	case !r.sent && len(r.parts) == 0:
		delete(place.open, key)
	case r.sent && len(part.turn) > 0 && len(r.parts) > 0:
		r.parts[0].turn <- struct{}{}
	}
}

// ask makes the request and gives each part its translations. It makes none for
// the part of a single file, because that file's own request is shorter. ctx is
// that of the first part, whose file has the turn.
func (s *SharedRequests) ask(ctx context.Context, r *sharedRequest) {
	defer close(r.done)
	s.mu.Lock()
	r.asked = true
	parts := r.parts
	s.mu.Unlock()
	if len(parts) < 2 {
		return
	}

	p, segments := joinParts(parts)
	ctx, stop := untilAllStop(ctx, parts)
	defer stop()
	ctx = prompt.WithMeta(ctx, p.Meta(prompt.IDTranslateBatch))
	ctx = aiprovider.WithMaxOutputTokens(ctx, batchOutputBudget(segments))
	ctx = aiprovider.WithoutPromptCache(ctx)
	resp, err := parts[0].provider.ChatStructured(ctx, aiprovider.MessagesFromTurns(p.Batch(segments)), batchTranslationSchema())
	if err != nil {
		slog.WarnContext(ctx, "a request with the blocks of several files failed, so each file sends its own", "files", len(parts), "error", err)
		return
	}
	for i, usage := range splitUsage(resp.Usage, parts) {
		parts[i].usage = usage
	}
	translations, err := readBatchReply(resp.Content, segments)
	if resp.Truncated || err != nil {
		slog.WarnContext(ctx, "the reply for the blocks of several files was not complete, so each file sends its own request", "files", len(parts), "error", err)
		return
	}
	first := 0
	for _, part := range parts {
		part.replied, part.model, part.translations = true, resp.Model, map[int]string{}
		for i := range part.segments {
			if text, ok := translations[first+i]; ok {
				part.translations[i] = text
			}
		}
		first += len(part.segments)
	}
}

// joinParts returns one prompt and one list of segments for the parts. They have
// the same instructions and voice, and terms from the same rules, of which each
// part has those that its own blocks use.
func joinParts(parts []*sharedPart) (prompt.Translate, []prompt.BatchSegment) {
	p := parts[0].prompt
	p.PreferredTerms = map[string]string{}
	p.DoNotTranslate = nil
	var texts []string
	var segments []prompt.BatchSegment
	for i, part := range parts {
		maps.Copy(p.PreferredTerms, part.prompt.PreferredTerms)
		for _, term := range part.prompt.DoNotTranslate {
			if !slices.Contains(p.DoNotTranslate, term) {
				p.DoNotTranslate = append(p.DoNotTranslate, term)
			}
		}
		for _, segment := range part.segments {
			segment.File = i + 1
			segments = append(segments, segment)
			texts = append(texts, segment.Text)
		}
	}
	for i, numbered := range prompt.BatchSegments(texts) {
		segments[i].ID = numbered.ID
	}
	return p, segments
}

// untilAllStop returns ctx without its cancellation. It ends when every part's
// context has ended, so a file that is stopped does not stop the request of the
// others.
func untilAllStop(ctx context.Context, parts []*sharedPart) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	var running atomic.Int64
	running.Store(int64(len(parts)))
	stops := make([]func() bool, len(parts))
	for i, part := range parts {
		stops[i] = context.AfterFunc(part.ctx, func() {
			if running.Add(-1) == 0 {
				cancel()
			}
		})
	}
	return ctx, func() {
		for _, stop := range stops {
			stop()
		}
		cancel()
	}
}

// splitUsage divides the tokens of a request among its parts, by the size of what
// each part added to it. The shares have the sum of the request.
func splitUsage(u aiprovider.TokenUsage, parts []*sharedPart) []aiprovider.TokenUsage {
	size := make([]int, len(parts)+1) // the size of the parts before each one
	for i, part := range parts {
		size[i+1] = size[i] + part.tokens()
	}
	shares := make([]aiprovider.TokenUsage, len(parts))
	for i := range parts {
		share := func(tokens int) int {
			return tokens*size[i+1]/size[len(parts)] - tokens*size[i]/size[len(parts)]
		}
		shares[i] = aiprovider.TokenUsage{
			InputTokens:         share(u.InputTokens),
			OutputTokens:        share(u.OutputTokens),
			CacheCreationTokens: share(u.CacheCreationTokens),
			CacheReadTokens:     share(u.CacheReadTokens),
			ReasoningTokens:     share(u.ReasoningTokens),
		}
	}
	return shares
}

// tokens estimates what the part adds to a request and its reply.
func (p *sharedPart) tokens() (n int) {
	for _, s := range p.segments {
		n += 2*estimateTokens(s.Text) + estimateTokens(s.Key) + estimateTokens(s.Note) + ReplyItemOverheadTokens
		for _, beside := range slices.Concat(s.Before, s.After) {
			n += nearbyTokens(beside)
		}
	}
	return n
}
