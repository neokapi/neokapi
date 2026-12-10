package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// A project's context-store assets on the server: the surface profiles and the
// allowance per language that the project's operation log folds to
// (projector.SurfacesAsOf), as a checkout's context store is a projection of
// the same log. Constraint resolution reads them through
// project.KapiProject.WithContextAssets.

// ProjectContextAssets returns the surface profiles and allowance the
// project's operation log holds now. ok is false when the store keeps no
// context objects or the project's context is bound to no key, and the
// project then resolves surfaces as bare coordinates. The fold is kept per
// project until a segment is added under log/, so a resolution per item reads
// two small rows (the key and the segment digests) in the ordinary case.
func ProjectContextAssets(ctx context.Context, s any, projectID string) (project.ContextAssets, bool, error) {
	cs, _ := s.(ContentStore)
	objects, ok := ContextObjects(cs)
	if !ok {
		return project.ContextAssets{}, false, nil
	}
	raw, err := objects.ContextKey(ctx, projectID)
	if err != nil {
		return project.ContextAssets{}, false, err
	}
	if raw == "" {
		return project.ContextAssets{}, false, nil
	}
	key := workspace.ProjectKey(raw)
	digests, err := objects.DigestContextObjects(ctx, projectID, workspace.RemoteLogDir)
	if err != nil {
		return project.ContextAssets{}, false, err
	}
	list := LogListDigest(key, digests)
	if a, ok := assetsMemo.get(projectID, list); ok {
		return a, true, nil
	}
	log, err := ReadProjectLog(ctx, objects, projectID, key, digests)
	if err != nil {
		return project.ContextAssets{}, false, err
	}
	a, err := ContextAssetsAsOf(ctx, log, key, time.Time{})
	if err != nil {
		return project.ContextAssets{}, false, err
	}
	assetsMemo.put(projectID, list, a)
	return a, true, nil
}

// ContextAssetsAsOf folds the project's surface writes at or before an instant
// (the whole log for the zero instant) into the assets constraint resolution
// reads.
func ContextAssetsAsOf(ctx context.Context, log projector.LogReader, key workspace.ProjectKey, at time.Time) (project.ContextAssets, error) {
	profiles, raw, err := projector.SurfacesAsOf(ctx, log, key, at)
	if err != nil {
		return project.ContextAssets{}, fmt.Errorf("fold the surface writes: %w", err)
	}
	allowance := make(map[string]constraint.Percent, len(raw))
	for lang, p := range raw {
		allowance[lang] = constraint.Percent(p)
	}
	return project.ContextAssets{Surfaces: profiles, Allowance: allowance}, nil
}

// WithProjectContextAssets returns p with the project's context assets
// attached (ProjectContextAssets), on a copy, so the decoded document a store
// shares is never changed. A project whose assets cannot be read is returned
// as it is, and the failure is reported for the caller to log.
func WithProjectContextAssets(ctx context.Context, s any, projectID string, p *project.KapiProject) (*project.KapiProject, error) {
	if p == nil {
		return nil, nil
	}
	a, ok, err := ProjectContextAssets(ctx, s, projectID)
	if err != nil || !ok {
		return p, err
	}
	return p.WithContextAssets(a), nil
}

// assetsMemo keeps each project's folded assets with the list of segments they
// were folded from.
var assetsMemo = &contextAssetsMemo{}

type contextAssetsMemo struct {
	mu       sync.Mutex
	projects map[string]memoAssets
}

type memoAssets struct {
	list   string
	assets project.ContextAssets
}

func (m *contextAssetsMemo) get(projectID, list string) (project.ContextAssets, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.projects[projectID]
	if !ok || e.list != list {
		return project.ContextAssets{}, false
	}
	return e.assets, true
}

func (m *contextAssetsMemo) put(projectID, list string, a project.ContextAssets) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.projects == nil {
		m.projects = map[string]memoAssets{}
	}
	m.projects[projectID] = memoAssets{list: list, assets: a}
}

// ReadProjectLog reads the project's operation log from its context objects:
// every segment under log/ decoded under the project's key (LogSegments) and
// merged (MergeLogSegments). It reads and writes nothing else.
func ReadProjectLog(ctx context.Context, objects ContextObjectStore, projectID string, key workspace.ProjectKey, digests map[string]string) (projector.LogReader, error) {
	names := make([]string, 0, len(digests))
	for name := range digests {
		names = append(names, name)
	}
	slices.Sort(names)
	read, err := LogSegments.Segments(ctx, objects, projectID, key, names)
	if err != nil {
		return nil, err
	}
	segments := make(map[string][]workspace.Op, len(read))
	for _, seg := range read {
		segments[seg.Name] = seg.Ops
	}
	return &readLog{objects: objects, project: projectID, ops: MergeLogSegments(segments)}, nil
}

// readLog is a project's merged log, read once, as projector.LogReader.
type readLog struct {
	objects ContextObjectStore
	project string
	ops     []workspace.Op
}

func (l *readLog) Select(_ context.Context, q workspace.OpQuery) ([]workspace.Op, error) {
	out := []workspace.Op{}
	for _, op := range l.ops {
		if op.Seq <= q.After ||
			(q.KindPrefix != "" && !strings.HasPrefix(op.Kind, q.KindPrefix)) ||
			(q.Project != "" && op.Project != q.Project) ||
			(q.Subject != "" && op.Subject != q.Subject) {
			continue
		}
		out = append(out, op)
		if q.Limit > 0 && len(out) == q.Limit {
			break
		}
	}
	return out, nil
}

func (l *readLog) Blob(ctx context.Context, digest string) ([]byte, error) {
	obj, err := l.objects.GetContextObject(ctx, l.project, workspace.BlobObjectName(digest))
	if errors.Is(err, ErrNoContextObject) {
		return nil, fmt.Errorf("%w: %s", workspace.ErrNoBlob, digest)
	}
	if err != nil {
		return nil, err
	}
	if workspace.BlobAddress(obj.Data) != digest {
		return nil, fmt.Errorf("context log: blob %s does not hold the bytes its address names", digest)
	}
	return obj.Data, nil
}

// MergeLogSegments merges the operations of every segment in id order,
// holding one operation per id and per content address, and numbers them
// from 1. The segments are read in name order, so where two hold one id the
// operation kept is the same on every reading.
func MergeLogSegments(segments map[string][]workspace.Op) []workspace.Op {
	names := make([]string, 0, len(segments))
	for name := range segments {
		names = append(names, name)
	}
	slices.Sort(names)
	all := []workspace.Op{}
	for _, name := range names {
		all = append(all, segments[name]...)
	}
	slices.SortStableFunc(all, func(a, b workspace.Op) int { return strings.Compare(a.ID, b.ID) })
	ids := map[string]bool{}
	addresses := map[string]bool{}
	out := all[:0]
	for _, op := range all {
		if ids[op.ID] || (op.Address != "" && addresses[op.Address]) {
			continue
		}
		ids[op.ID] = true
		if op.Address != "" {
			addresses[op.Address] = true
		}
		op.Seq = int64(len(out) + 1)
		out = append(out, op)
	}
	return out
}

// LogListDigest names a project key and a list of segments with their
// digests: two readings of the log with the same digest read the same
// operations.
func LogListDigest(key workspace.ProjectKey, digests map[string]string) string {
	names := make([]string, 0, len(digests))
	for name := range digests {
		names = append(names, name)
	}
	slices.Sort(names)
	parts := []string{string(key)}
	for _, name := range names {
		parts = append(parts, name, digests[name])
	}
	sum := sha256.Sum256([]byte(partjoin.NUL(parts...)))
	return hex.EncodeToString(sum[:])
}
