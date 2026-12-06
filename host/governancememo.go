package host

import (
	"maps"
	"sync"

	"github.com/neokapi/neokapi/core/project"
)

// governanceMemo holds what one run resolved at each governance point of one
// project: the governance in force there, the coordinates the point sits at,
// and the collection holding it. Each answer reads every content item's pattern
// against the point's path, and a check asks for the same point from its voice
// resolver, its terms resolver and its context rules, so the run resolves each
// point once. It belongs to a value that lives for one run, never to App, and
// is safe for concurrent use.
type governanceMemo struct {
	proj *project.KapiProject

	mu     sync.Mutex
	points map[project.GovernancePoint]*memoPoint
}

// memoPoint is one point's answers, computed on first use.
type memoPoint struct {
	once        sync.Once
	rc          *project.ResolvedGovernance
	err         error
	collection  string
	coordinates map[string]string
}

// newGovernanceMemo returns the memo for proj. A nil proj gives a nil memo,
// whose answers are resolved for each call.
func newGovernanceMemo(proj *project.KapiProject) *governanceMemo {
	if proj == nil {
		return nil
	}
	return &governanceMemo{proj: proj, points: map[project.GovernancePoint]*memoPoint{}}
}

// at returns the answers for point, resolving them on first use.
func (m *governanceMemo) at(point project.GovernancePoint) *memoPoint {
	m.mu.Lock()
	p, ok := m.points[point]
	if !ok {
		p = &memoPoint{}
		m.points[point] = p
	}
	m.mu.Unlock()
	p.once.Do(func() {
		p.rc, p.collection, p.coordinates, p.err = governedPoint(m.proj, point)
	})
	return p
}

// resolve is proj.ResolveGovernanceFor(point). Each caller receives its own
// copy of the result.
func (m *governanceMemo) resolve(proj *project.KapiProject, point project.GovernancePoint) (*project.ResolvedGovernance, error) {
	if m == nil || proj != m.proj {
		return proj.ResolveGovernanceFor(point)
	}
	p := m.at(point)
	if p.err != nil {
		return nil, p.err
	}
	rc := *p.rc
	return &rc, nil
}

// governed is governedPoint(proj, point). Each caller receives its own copy of
// the coordinates.
func (m *governanceMemo) governed(proj *project.KapiProject, point project.GovernancePoint) (*project.ResolvedGovernance, string, map[string]string, error) {
	if m == nil || proj != m.proj {
		return governedPoint(proj, point)
	}
	p := m.at(point)
	if p.err != nil {
		return nil, "", nil, p.err
	}
	rc := *p.rc
	return &rc, p.collection, maps.Clone(p.coordinates), nil
}

// coordinatesAt is proj.CoordinatesAt(point, rc) for an rc resolved at point.
func (m *governanceMemo) coordinatesAt(proj *project.KapiProject, point project.GovernancePoint, rc *project.ResolvedGovernance) map[string]string {
	if m == nil || proj != m.proj {
		return proj.CoordinatesAt(point, rc)
	}
	if p := m.at(point); p.err == nil {
		return maps.Clone(p.coordinates)
	}
	return proj.CoordinatesAt(point, rc)
}

// resolveGovernanceIn is ResolveGovernanceAtPoint answered through memo.
func (a *App) resolveGovernanceIn(cmd Command, memo *governanceMemo, proj *project.KapiProject, pt project.GovernancePoint) (*project.ResolvedGovernance, error) {
	if proj == nil {
		return a.ResolveGovernanceAtPoint(cmd, proj, pt)
	}
	a.attachRecipeAssets(CmdContext(cmd), proj)
	rc, err := memo.resolve(proj, pt)
	if err != nil {
		return nil, err
	}
	a.NoteGovernance(cmd, rc)
	return rc, nil
}
