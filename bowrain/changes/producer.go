package changes

import (
	"context"
	"errors"

	platev "github.com/neokapi/neokapi/bowrain/core/event"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/venue"
)

// Producer commits what a server job's tool produced from the blocks of one
// stream it read: the job records the state of each block before the tool
// changes it in place (Read), and commits the blocks the tool hands back
// (Commit) through the stream's change service, as the tool. A job started
// on someone's behalf is held to their permissions (JudgeBy).
type Producer struct {
	home     *Home
	registry *registry.FormatRegistry
	rec      Recorder
	policy   change.Policy
	states   map[string]BlockState
	items    map[string]string
	denied   int
	redraft  map[string]model.EditionKey
	kept     int
	moved    bool
}

// Judge holds what a tool writes on someone's behalf to that person's
// permissions: Policy judges each operation, and Meta what a pass writes to
// a block beyond its content. A write either refuses is left out.
type Judge struct {
	Policy change.Policy
	Meta   func(doc, block string, m BlockMeta) *change.Error
}

// JudgeBy holds the producer's commits to j. Without it a commit is the
// server's own, judged by nobody's permissions.
func (p *Producer) JudgeBy(j *Judge) {
	if j == nil {
		return
	}
	p.policy = j.Policy
	p.home.PermitMeta = j.Meta
}

// Denied is the number of blocks the producer's commits left out because the
// judge did not permit what the tool wrote to them.
func (p *Producer) Denied() int { return p.denied }

// NewProducer returns a producer for one stream of proj. publish announces each
// change set that lands; nil announces nothing.
func NewProducer(cs store.ContentStore, proj *store.Project, stream string, reg *registry.FormatRegistry, publish func(context.Context, platev.Event)) *Producer {
	if stream == "" {
		stream = "main"
	}
	return &Producer{
		home: &Home{Store: cs, ProjectID: proj.ID, Stream: stream, SourceLocale: proj.DefaultSourceLanguage,
			Locales: proj.TargetLanguages, Registry: reg},
		registry: reg,
		rec:      Recorder{Publish: publish, WorkspaceID: proj.WorkspaceID, ProjectID: proj.ID, Stream: stream},
		states:   map[string]BlockState{},
		items:    map[string]string{},
	}
}

// Read records the state of each block the job read, before a tool changes
// it in place.
func (p *Producer) Read(blocks []*venue.StoredBlock) {
	for _, sb := range blocks {
		if sb == nil || sb.Block == nil {
			continue
		}
		p.states[sb.Block.ID] = Snapshot(sb.Block, p.home.SourceLocale)
		p.items[sb.Block.ID] = sb.ItemName
	}
}

// Track records the state blocks the producer read now hold, once a commit
// landed them, so the next pass of a job over the same blocks sends only what
// that pass changes.
func (p *Producer) Track(blocks []*model.Block) {
	for _, b := range blocks {
		if b == nil {
			continue
		}
		if _, ok := p.states[b.ID]; ok {
			p.states[b.ID] = Snapshot(b, p.home.SourceLocale)
		}
	}
}

// Commit writes what the tool made of the blocks it ran over and returns the
// blocks that landed. A block the job did not read is left out; one a person
// changed since the read, or whose source moved, keeps what it holds
// (CommitDrafts).
func (p *Producer) Commit(ctx context.Context, tool string, blocks []*model.Block) ([]*model.Block, error) {
	drafts := make([]Draft, 0, len(blocks))
	byID := make(map[string]*model.Block, len(blocks))
	for _, b := range blocks {
		if b == nil {
			continue
		}
		state, ok := p.states[b.ID]
		if !ok {
			continue
		}
		drafts = append(drafts, Draft{Doc: p.items[b.ID], Before: state, After: b, Redraft: p.redraftOf(b.ID)})
		byID[b.ID] = b
	}
	if len(drafts) == 0 {
		return nil, nil
	}
	opts := []change.Option{change.WithRecorder(p.rec)}
	if p.policy != nil {
		opts = append(opts, change.WithPolicy(p.policy))
	}
	svc := NewService(p.home, p.registry, opts...)
	ctx, _ = WithChange(ctx, "")
	_, refused, landed, err := CommitDrafts(ctx, p.home, svc, tool, drafts)
	if err != nil {
		return nil, err
	}
	for _, r := range refused {
		if r.Error != nil && r.Error.Code == change.CodeNotPermitted {
			p.denied++
		}
		if r.Kept {
			p.kept++
		}
		if errors.Is(r.Error, ErrAccessMoved) {
			p.moved = true
		}
	}
	out := make([]*model.Block, 0, len(landed))
	for _, id := range landed {
		if b := byID[id]; b != nil {
			out = append(out, b)
		}
	}
	return out, nil
}

// Kept is how many approved translations the producer's commits kept over a
// tool's draft (KeptApproved).
func (p *Producer) Kept() int { return p.kept }

// AtAccess holds what the producer writes to block id to the access state its
// request was permitted at: a write that finds the block in another state
// leaves it as it is (Home.Access).
func (p *Producer) AtAccess(id, state string) {
	if p.home.Access == nil {
		p.home.Access = map[string]string{}
	}
	p.home.Access[id] = state
}

// AccessMoved reports whether a commit left a block out because its access
// state had changed (AtAccess).
func (p *Producer) AccessMoved() bool { return p.moved }

// Redraft marks the one edition of block id a person asked to have drafted
// again and was cleared to replace: its draft may replace an approved
// translation (Draft.Redraft).
func (p *Producer) Redraft(id string, edition model.EditionKey) {
	if p.redraft == nil {
		p.redraft = map[string]model.EditionKey{}
	}
	p.redraft[id] = edition
}

func (p *Producer) redraftOf(id string) *model.EditionKey {
	if k, ok := p.redraft[id]; ok {
		return &k
	}
	return nil
}
