// Package delivery publishes a project's translations as content delivery
// bundles (host/venue/bundle): immutable, content-addressed record sets and a
// manifest, written to the delivery bucket behind the CDN, and a pointer per
// stream that names the latest manifest. A build reads the bundle and never
// the database.
//
// Each language is published under its delivery bar: the origins, review
// states and check outcomes the project admits. A translation the bar does not
// admit is left out, and the build falls back to its source for that block.
package delivery

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/jobs"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host/venue/bundle"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// Sink is where a publisher writes: the delivery bucket, and the CDN in
// front of it.
type Sink interface {
	// Exists reports whether key is written.
	Exists(ctx context.Context, key string) (bool, error)
	// Get reads key, or returns nil and no error when it is not written.
	Get(ctx context.Context, key string) ([]byte, error)
	// Put writes body at key with its content type and cache header.
	Put(ctx context.Context, key string, body []byte, contentType, cacheControl string) error
	// Invalidate drops paths from the CDN's caches.
	Invalidate(ctx context.Context, paths []string) error
	// List returns up to limit keys under prefix, in key order.
	List(ctx context.Context, prefix string, limit int) ([]string, error)
	// Delete removes keys. A key that is not there is no error.
	Delete(ctx context.Context, keys []string) error
}

// Bars reads the delivery bar of each language of a project, and whether the
// project publishes at all.
type Bars interface {
	Current(ctx context.Context, projectID string, locales []string) (map[string]bstore.DeliveryBar, error)
	OptIn(ctx context.Context, projectID string) (bstore.DeliveryOptIn, error)
}

// Workspaces reads a workspace by id: the publisher asks whether a project's
// workspace still exists.
type Workspaces interface {
	GetWorkspace(ctx context.Context, id string) (*platauth.Workspace, error)
}

// ErrNotPublishable is the error Publish and Publishable return for a project
// whose translations may not go to the delivery bucket. The bucket is public,
// so a project publishes only when a member opted it in, its visibility is
// public, it is not archived, and neither it nor its workspace was deleted.
// All of it is read when the publication is
// built, since any of it can change between the request and the work.
var ErrNotPublishable = errors.New("delivery: the project does not publish")

// Publishable returns the project when its translations may be published, and
// an error wrapping ErrNotPublishable that says why when they may not.
func (p *Publisher) Publishable(ctx context.Context, projectID string) (*platstore.Project, error) {
	if p.Content == nil || p.Bars == nil || p.Workspaces == nil {
		return nil, errors.New("delivery: the publisher is not configured")
	}
	proj, err := p.Content.GetProject(ctx, projectID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: project %s no longer exists", ErrNotPublishable, projectID)
	}
	if err != nil {
		return nil, fmt.Errorf("read project %s: %w", projectID, err)
	}
	if proj.Archived {
		return nil, fmt.Errorf("%w: project %s is archived", ErrNotPublishable, projectID)
	}
	if proj.WorkspaceID == "" {
		return nil, fmt.Errorf("%w: project %s belongs to no workspace", ErrNotPublishable, projectID)
	}
	if ws, err := p.workspace(ctx, proj.WorkspaceID); err != nil {
		return nil, err
	} else if ws == nil {
		return nil, fmt.Errorf("%w: the workspace of project %s no longer exists", ErrNotPublishable, projectID)
	}
	opt, err := p.Bars.OptIn(ctx, projectID)
	if err != nil {
		return nil, err
	}
	if !opt.Enabled {
		return nil, fmt.Errorf("%w: publishing is not turned on for project %s", ErrNotPublishable, projectID)
	}
	if proj.DashboardVisibility != string(platauth.DashboardPublic) {
		return nil, fmt.Errorf("%w: project %s is not public, and the delivery bucket is", ErrNotPublishable, projectID)
	}
	return proj, nil
}

// workspace reads the workspace id names, or nil when it was deleted.
func (p *Publisher) workspace(ctx context.Context, id string) (*platauth.Workspace, error) {
	ws, err := p.Workspaces.GetWorkspace(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read workspace %s: %w", id, err)
	}
	return ws, nil
}

// Locks serializes the publications and revocations of one project across
// every worker, so a publication in flight cannot finish after a revocation
// and leave its bundle on the bucket.
type Locks interface {
	Lock(ctx context.Context, projectID string) (release func(), err error)
}

// lock takes projectID's lock, or does nothing when the publisher has no
// Locks (a test of one goroutine).
func (p *Publisher) lock(ctx context.Context, projectID string) (func(), error) {
	if p.Locks == nil {
		return func() {}, nil
	}
	return p.Locks.Lock(ctx, projectID)
}

// Publisher builds and writes publications.
type Publisher struct {
	Content platstore.ContentStore
	Bars    Bars
	Sink    Sink
	// Checks is where the checks of a workspace's projects are read from.
	// Each publication runs them on what it is about to publish.
	Checks func(workspaceID string) jobs.PointCheckBinding
	// Workspaces reads a project's workspace, which must exist and be
	// public for the project to publish. A publisher without it publishes
	// nothing.
	Workspaces Workspaces
	// Locks serializes the work on one project; the worker sets it.
	Locks Locks
	// ServerVersion is recorded in each pointer.
	ServerVersion string
	// Batch is how many blocks a walk reads at once; 0 is the store's
	// default. RecordsPerObject bounds a record set; 0 is 2000.
	Batch            int
	RecordsPerObject int
	now              func() time.Time
}

// Request names what to publish. The publication sits under the project's
// workspace id and its own (bundle.ProjectPrefix), read from the store.
type Request struct {
	Project string
	Stream  string
	// Locales are the languages to publish; empty publishes the project's
	// target languages.
	Locales []string
	RunID   string
}

// Result is what a publication wrote.
type Result struct {
	Manifest string `json:"manifest"`
	// Previous is the manifest the stream's pointer named before.
	Previous string `json:"previous,omitempty"`
	// Unchanged is true when the manifest is the one the pointer already
	// named: nothing was written and nothing invalidated.
	Unchanged bool `json:"unchanged"`
	// ObjectsWritten counts the record sets written; the others were in the
	// bucket already.
	ObjectsWritten int                    `json:"objects_written"`
	Locales        []bundle.LocaleSummary `json:"locales"`
	// Pointer is the key of the stream's pointer.
	Pointer string `json:"pointer"`
}

const defaultRecordsPerObject = 2000

// Publish builds the publication of req from the content store, a bounded
// page of blocks at a time, writes the record sets the bucket lacks, then the
// manifest, then moves the stream's pointer and invalidates it.
func (p *Publisher) Publish(ctx context.Context, req Request) (*Result, error) {
	if p.Content == nil || p.Bars == nil || p.Sink == nil || p.Checks == nil {
		return nil, errors.New("delivery: the publisher is not configured")
	}
	if req.Project == "" {
		return nil, errors.New("delivery: a publication needs a project")
	}
	release, err := p.lock(ctx, req.Project)
	if err != nil {
		return nil, err
	}
	defer release()
	stream := req.Stream
	if stream == "" {
		stream = "main"
	}
	proj, err := p.Publishable(ctx, req.Project)
	if err != nil {
		return nil, err
	}
	root := bundle.ProjectPrefix(proj.WorkspaceID, req.Project)
	locales := slices.Clone(req.Locales)
	if len(locales) == 0 {
		for _, l := range platstore.PublishedLanguages(proj) {
			locales = append(locales, string(l))
		}
	}
	frozen := platstore.FrozenLanguagesOf(proj)
	slices.Sort(locales)
	locales = slices.Compact(locales)

	bars, err := p.Bars.Current(ctx, req.Project, locales)
	if err != nil {
		return nil, err
	}
	decisions, err := p.decisions(ctx, req.Project, stream)
	if err != nil {
		return nil, err
	}

	checks, err := jobs.NewStreamChecks(ctx, p.Checks(proj.WorkspaceID), proj, stream)
	if err != nil {
		return nil, fmt.Errorf("read the checks of %s: %w", req.Project, err)
	}

	m := bundle.Manifest{Workspace: proj.WorkspaceID, Project: req.Project, Stream: stream}
	res := &Result{Pointer: root + bundle.LatestKey(stream)}
	for _, locale := range locales {
		sum, entries, written, err := p.publishLocale(ctx, root, req.Project, stream, locale, bars[locale].Bar, decisions, checks)
		if err != nil {
			return nil, fmt.Errorf("publish %s: %w", locale, err)
		}
		sum.Frozen = slices.Contains(frozen, model.LocaleID(locale))
		m.Locales = append(m.Locales, sum)
		m.Entries = append(m.Entries, entries...)
		res.ObjectsWritten += written
	}
	res.Locales = m.Locales

	body, digest, err := bundle.EncodeManifest(m)
	if err != nil {
		return nil, err
	}
	res.Manifest = digest

	prev, err := p.previous(ctx, res.Pointer)
	if err != nil {
		return nil, err
	}
	res.Previous = prev
	if prev == digest {
		res.Unchanged = true
		return res, nil
	}

	if err := p.putOnce(ctx, root+bundle.ManifestKey(digest), body, bundle.ContentTypeJSON); err != nil {
		return nil, err
	}
	// Building a publication takes a while, and the project may have
	// stopped publishing meanwhile. The pointer is the write that makes the
	// bundle reachable, so the check runs again right before it; a project
	// that stopped has what this run wrote, and everything else under its
	// prefix, taken off the bucket.
	if _, err := p.Publishable(ctx, req.Project); err != nil {
		if errors.Is(err, ErrNotPublishable) {
			if _, rerr := p.revokeLocked(ctx, root, true); rerr != nil {
				return nil, errors.Join(err, rerr)
			}
		}
		return nil, err
	}
	ptr, err := bundle.EncodePointer(bundle.Pointer{
		Manifest: digest, Workspace: proj.WorkspaceID, Project: req.Project, Stream: stream,
		PublishedAt: p.clock().UTC(), RunID: req.RunID, ServerVersion: p.ServerVersion, Previous: prev,
	})
	if err != nil {
		return nil, err
	}
	if err := p.Sink.Put(ctx, res.Pointer, ptr, bundle.ContentTypeJSON, bundle.CacheMoving); err != nil {
		return nil, fmt.Errorf("move the pointer %s: %w", res.Pointer, err)
	}
	if err := p.Sink.Invalidate(ctx, []string{"/" + res.Pointer}); err != nil {
		return nil, fmt.Errorf("invalidate the pointer %s: %w", res.Pointer, err)
	}
	return res, nil
}

func (p *Publisher) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// unitAt keys a decision by the translation it decides.
type unitAt struct{ item, unit, variant string }

// decisions reads the stream's decision ledger as a small projection: who
// decided each translation, what, and on which source.
func (p *Publisher) decisions(ctx context.Context, projectID, stream string) (map[unitAt]venue.UnitDecision, error) {
	ds, ok := p.Content.(platstore.DecisionStore)
	if !ok {
		return nil, nil
	}
	list, err := ds.ListUnitDecisions(ctx, projectID, stream)
	if err != nil {
		return nil, fmt.Errorf("read the decisions of %s: %w", projectID, err)
	}
	out := make(map[unitAt]venue.UnitDecision, len(list))
	for _, d := range list {
		if d.ReviewState == "" {
			continue
		}
		out[unitAt{d.ItemName, d.Unit, d.Variant}] = venue.UnitDecision{Basis: d.Basis, ReviewState: d.ReviewState, DecidedBy: d.DecidedBy}
	}
	return out, nil
}

// publishLocale walks the blocks with a translation into locale, keeps the
// ones its bar admits, and writes them as record sets of a bounded size. A
// translation that meets the rest of the bar is checked where it stands.
func (p *Publisher) publishLocale(ctx context.Context, root, projectID, stream, locale string, bar bundle.Bar, decisions map[unitAt]venue.UnitDecision, checks *jobs.StreamChecks) (bundle.LocaleSummary, []bundle.Entry, int, error) {
	sum := bundle.LocaleSummary{Locale: locale, Bar: bar}
	var entries []bundle.Entry
	written := 0
	per := p.RecordsPerObject
	if per <= 0 {
		per = defaultRecordsPerObject
	}
	var buf []bundle.Record
	flush := func() error {
		if len(buf) == 0 {
			return nil
		}
		obj, err := bundle.EncodeObject(buf)
		if err != nil {
			return err
		}
		digest := bundle.Digest(obj)
		key := root + bundle.ObjectKey(digest)
		ok, err := p.Sink.Exists(ctx, key)
		if err != nil {
			return fmt.Errorf("look for %s: %w", key, err)
		}
		if !ok {
			if err := p.Sink.Put(ctx, key, obj, bundle.ContentTypeObject, bundle.CacheImmutable); err != nil {
				return fmt.Errorf("write %s: %w", key, err)
			}
			written++
		}
		entries = append(entries, bundle.Entry{Locale: locale, Object: digest, Size: int64(len(obj)), Records: len(buf)})
		buf = buf[:0]
		return nil
	}

	loc := model.LocaleID(locale)
	translatable := true
	scope := platstore.BlockQuery{ProjectID: projectID, Stream: stream, HasTarget: &loc, Translatable: &translatable}
	err := platstore.EachBlockBatch(ctx, p.Content, scope, p.Batch, func(blocks []*venue.StoredBlock) error {
		for _, sb := range blocks {
			rec, ok := recordOf(sb, locale, decisions)
			if !ok {
				continue
			}
			admit, why := bar.Admits(rec.Provenance)
			if admit {
				failing, err := checks.Failing(ctx, sb, loc)
				if err != nil {
					return err
				}
				rec.Provenance.Checks = checksOf(failing)
				admit, why = bar.Admits(rec.Provenance)
			}
			if !admit {
				sum.Held++
				if sum.HeldBy == nil {
					sum.HeldBy = map[string]int{}
				}
				sum.HeldBy[why]++
				continue
			}
			sum.Admitted++
			sum.Provenance.Add(rec.Provenance)
			buf = append(buf, rec)
			if len(buf) >= per {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return sum, nil, written, err
	}
	if err := flush(); err != nil {
		return sum, nil, written, err
	}
	return sum, entries, written, nil
}

// checksOf counts failing findings by the rules they broke.
func checksOf(failing []string) bundle.Checks {
	rules := slices.Clone(failing)
	slices.Sort(rules)
	return bundle.Checks{Failing: len(failing), Rules: slices.Compact(rules)}
}

// recordOf is the record of sb's translation into locale, with its provenance
// but for the checks, or false when the block has no translation with text in
// it or belongs to no item.
func recordOf(sb *venue.StoredBlock, locale string, decisions map[unitAt]venue.UnitDecision) (bundle.Record, bool) {
	if sb == nil || sb.Block == nil || sb.ItemName == "" {
		return bundle.Record{}, false
	}
	t, ok := sb.Block.TargetEdition(model.LocaleID(locale))
	if !ok || len(t.Runs) == 0 {
		return bundle.Record{}, false
	}
	wire := apiclient.StoredBlockToSyncBlock(sb)
	target, ok := wire.Targets[locale]
	if !ok {
		return bundle.Record{}, false
	}
	prov := bundle.Provenance{Origin: originOf(t.Origin), Engine: cmpOr(t.Origin.Engine, t.Origin.Tool), Review: string(t.Status)}
	unit := cmpOr(sb.Block.Key, sb.Block.Name)
	if d, ok := decisions[unitAt{sb.ItemName, unit, locale}]; ok {
		prov.Decision = &bundle.Decision{State: d.ReviewState, Current: d.Basis != "" && d.Basis == sb.SourceRevision}
	}
	target = publicSegments(target)
	return bundle.Record{
		Item:       sb.ItemName,
		Name:       sb.Block.Name,
		Unit:       sb.Block.Key,
		SourceText: wire.SourceText,
		Source:     wire.Source,
		SourceHash: sb.ContentHash,
		Target:     target,
		Provenance: prov,
	}, true
}

// publicProperties are the segment properties a bundle carries: the review
// state and what kind of origin a translation has. The others (a reference, a
// time, a profile, a context fingerprint) can name a person or describe the
// workspace, and a bundle is public.
var publicProperties = []string{"__status", "__origin_kind", "__origin_engine", "__origin_tool"}

// publicSegments returns segs with only the public properties.
func publicSegments(segs []apiclient.SyncSegment) []apiclient.SyncSegment {
	out := make([]apiclient.SyncSegment, len(segs))
	for i, sg := range segs {
		sg.Properties = maps.Clone(sg.Properties)
		maps.DeleteFunc(sg.Properties, func(k, _ string) bool { return !slices.Contains(publicProperties, k) })
		if len(sg.Properties) == 0 {
			sg.Properties = nil
		}
		out[i] = sg
	}
	return out
}

// originOf names the origin of a translation as a bar reads it.
func originOf(o model.Origin) string {
	switch o.Kind {
	case model.OriginMemory:
		return bundle.OriginMemory
	case model.OriginHuman:
		return bundle.OriginHuman
	case model.OriginAI, model.OriginMT, model.OriginLLMRefined, model.OriginAgent:
		return bundle.OriginAI
	}
	return bundle.OriginUnknown
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// previous reads the manifest digest the pointer at key names, or "" when
// there is none.
func (p *Publisher) previous(ctx context.Context, key string) (string, error) {
	body, err := p.Sink.Get(ctx, key)
	if err != nil {
		return "", fmt.Errorf("read the pointer %s: %w", key, err)
	}
	if body == nil {
		return "", nil
	}
	var ptr bundle.Pointer
	if err := json.Unmarshal(body, &ptr); err != nil {
		// A pointer that does not parse is replaced.
		return "", nil
	}
	return ptr.Manifest, nil
}

// putOnce writes an immutable key unless it is written already.
func (p *Publisher) putOnce(ctx context.Context, key string, body []byte, contentType string) error {
	ok, err := p.Sink.Exists(ctx, key)
	if err != nil {
		return fmt.Errorf("look for %s: %w", key, err)
	}
	if ok {
		return nil
	}
	if err := p.Sink.Put(ctx, key, body, contentType, bundle.CacheImmutable); err != nil {
		return fmt.Errorf("write %s: %w", key, err)
	}
	return nil
}

// MemorySink is a Sink in memory, for tests and for a server with no
// delivery bucket configured to show what a publication would write.
type MemorySink struct {
	Objects       map[string][]byte
	Headers       map[string]string
	Invalidations [][]string
	// Deleted lists the keys deleted, in order.
	Deleted []string
}

// Exists reports whether key is written.
func (m *MemorySink) Exists(_ context.Context, key string) (bool, error) {
	_, ok := m.Objects[key]
	return ok, nil
}

// Get reads key.
func (m *MemorySink) Get(_ context.Context, key string) ([]byte, error) {
	return bytes.Clone(m.Objects[key]), nil
}

// Put writes key.
func (m *MemorySink) Put(_ context.Context, key string, body []byte, contentType, cacheControl string) error {
	if m.Objects == nil {
		m.Objects, m.Headers = map[string][]byte{}, map[string]string{}
	}
	m.Objects[key] = bytes.Clone(body)
	m.Headers[key] = strings.Join([]string{contentType, cacheControl}, "; ")
	return nil
}

// Invalidate records paths.
func (m *MemorySink) Invalidate(_ context.Context, paths []string) error {
	m.Invalidations = append(m.Invalidations, paths)
	return nil
}

// List returns up to limit keys under prefix, in key order.
func (m *MemorySink) List(_ context.Context, prefix string, limit int) ([]string, error) {
	var keys []string
	for k := range m.Objects {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	if len(keys) > limit {
		keys = keys[:limit]
	}
	return keys, nil
}

// Delete removes keys, recording the order they went in.
func (m *MemorySink) Delete(_ context.Context, keys []string) error {
	for _, k := range keys {
		delete(m.Objects, k)
		delete(m.Headers, k)
		m.Deleted = append(m.Deleted, k)
	}
	return nil
}
