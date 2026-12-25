package admission

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// Reading is the logs of a workspace, read once on one transaction for a caller
// that asks about several suggestions: what each would change (EffectOf) and
// where it lands (Lands). It answers while the transaction lasts.
type Reading struct {
	blobs *keptObjects
	// read are the logs as the store holds them, and logs what is admitted of
	// each, in the same order.
	read  []projectLog
	logs  []ProjectLog
	reach *txReach

	// parts is what each log puts in force, and before and stands what they
	// put in force together, once somebody asked.
	parts  []projectInForce
	before InForce
	stands WorkspaceTerms
	// effects are what the suggestions asked about would change, by the first
	// project that holds each and its id (EffectOf).
	effects map[[2]string]Effect
}

// ReadWorkspace reads the logs of the workspace that project belongs to.
func ReadWorkspace(ctx context.Context, tx platstore.ContextTx, project Project) (*Reading, error) {
	listed, err := tx.WorkspaceProjects(ctx, project.ID)
	if err != nil {
		return nil, err
	}
	projects := boundProjects(listed)
	bound := len(projects)
	// An archived project is not listed, and its log is asked about alone.
	if project.Key != "" && !slices.ContainsFunc(projects, func(p Project) bool { return p.ID == project.ID }) {
		projects = append(projects, project)
	}
	blobs := &keptObjects{ObjectReader: tx, kept: map[[2]string]*platstore.ContextObject{}}
	r := &Reading{blobs: blobs, effects: map[[2]string]Effect{}}
	if r.read, err = readLogs(ctx, tx, projects); err != nil {
		return nil, err
	}
	for _, l := range r.read {
		r.logs = append(r.logs, l.admitted(blobs))
	}
	r.reach = &txReach{tx: tx, project: project.ID, logs: r.read[:bound:bound], blobs: blobs}
	return r, nil
}

// Failed is the read the store failed, if any did. Without one, an error of
// the reading is about what a log holds.
func (r *Reading) Failed() error { return r.blobs.failed }

// Projects are the projects whose logs were read.
func (r *Reading) Projects() []Project {
	out := make([]Project, len(r.logs))
	for i, l := range r.logs {
		out[i] = l.Project
	}
	return out
}

// Log is a project's log as the store holds it, verdicts included, with its
// open suggestions and a reader of its blobs.
func (r *Reading) Log(projectID string) ([]Entry, []workspace.Op, projector.LogReader) {
	i := r.at(projectID)
	if i < 0 {
		return nil, nil, nil
	}
	return r.read[i].entries, r.logs[i].Suggestions, ObjectBlobs{R: r.blobs, ProjectID: projectID}
}

// sameWrite reports whether two logs hold the same write: one id, and the same
// change.
func sameWrite(a, b workspace.Op) bool {
	return a.ID == b.ID && a.Kind == b.Kind && bytes.Equal(a.Payload, b.Payload)
}

// Copies are the open suggestions that are the one with id op in the log of
// projectID, that log's own first. A write the server records goes to the log
// of every project it reaches under one id, so a suggested one is a single
// suggestion that several logs hold. There are none when the project's log
// holds op as no open suggestion.
func (r *Reading) Copies(projectID, op string) []Copy {
	at := r.at(projectID)
	if at < 0 {
		return nil
	}
	i := slices.IndexFunc(r.logs[at].Suggestions, func(o workspace.Op) bool { return o.ID == op })
	if i < 0 {
		return nil
	}
	own := r.logs[at].Suggestions[i]
	out := []Copy{{Project: r.logs[at].Project, Op: own}}
	for i, l := range r.logs {
		if j := slices.IndexFunc(l.Suggestions, func(o workspace.Op) bool { return sameWrite(o, own) }); j >= 0 && i != at {
			out = append(out, Copy{Project: l.Project, Op: l.Suggestions[j]})
		}
	}
	return out
}

// Copy is a suggestion as one project's log holds it.
type Copy struct {
	Project Project
	Op      workspace.Op
}

// Answers are a keep or a drop (by) of a suggestion for each of its copies,
// under one id, as the parts of one append (AdmitAnswer).
func (r *Reading) Answers(ctx context.Context, copies []Copy, by string) ([]Part, error) {
	now, last := time.Now(), ""
	parts := make([]Part, 0, len(copies))
	for _, cp := range copies {
		answer, err := projector.DropSuggestion(cp.Op, now)
		if by == projector.OriginKeep {
			answer, err = projector.KeepSuggestion(ctx, ObjectBlobs{R: r.blobs, ProjectID: cp.Project.ID}, cp.Op, now)
		}
		if err != nil {
			return nil, err
		}
		last = max(last, cp.Op.ID)
		if at := r.at(cp.Project.ID); at >= 0 {
			for _, e := range r.read[at].entries {
				last = max(last, e.Op.ID)
			}
		}
		parts = append(parts, Part{Project: cp.Project, Batch: Batch{Ops: []workspace.Op{answer}, Answer: true}})
	}
	id := workspace.NewOpID(now, last)
	for i := range parts {
		parts[i].Batch.Ops[0].ID = id
	}
	return parts, nil
}

func (r *Reading) at(projectID string) int {
	return slices.IndexFunc(r.logs, func(l ProjectLog) bool { return l.Project.ID == projectID })
}

// fold reads what the logs put in force, once.
func (r *Reading) fold(ctx context.Context) error {
	if r.parts != nil {
		return nil
	}
	parts := make([]projectInForce, 0, len(r.logs))
	for _, l := range r.logs {
		p, err := l.inForce(ctx)
		if err != nil {
			return err
		}
		parts = append(parts, p)
	}
	before, stands, err := joinInForce(parts)
	if err != nil {
		return err
	}
	r.parts, r.before, r.stands = parts, before, stands
	return nil
}

// EffectOf reads what keeping the suggestion op of a project's log would
// change: the keep in every log that holds the suggestion (Copies), as an
// answer records it. An operation that is no open suggestion of the log is
// refused (IsNotWaiting).
func (r *Reading) EffectOf(ctx context.Context, projectID, op string) (Effect, error) {
	copies := r.Copies(projectID, op)
	if len(copies) == 0 {
		return Effect{}, fmt.Errorf("%w: %s", errNotWaiting, workspace.ShortOpID(op))
	}
	holders := make([]string, len(copies))
	for i, cp := range copies {
		holders[i] = cp.Project.ID
	}
	// Every copy reads the same effect.
	key := [2]string{slices.Min(holders), op}
	if effect, ok := r.effects[key]; ok {
		return effect, nil
	}
	if err := r.fold(ctx); err != nil {
		return Effect{}, err
	}
	keeps, err := r.Answers(ctx, copies, projector.OriginKeep)
	if err != nil {
		return Effect{}, err
	}
	parts := slices.Clone(r.parts)
	for i, keep := range keeps {
		at := r.at(copies[i].Project.ID)
		if parts[at], err = r.logs[at].with(keep.Batch.Ops).inForce(ctx); err != nil {
			return Effect{}, err
		}
	}
	after, would, err := joinInForce(parts)
	if err != nil {
		return Effect{}, err
	}
	effect := effectBetween(holders, r.before, after, r.stands, would)
	r.effects[key] = effect
	return effect, nil
}

// Lands reads where a change recorded in a project's log lands, as admission
// judges the write: the projects, and the coordinates of each concept it
// touches, as the concept stands and as the change puts it. No coordinates
// are a point of their own, the whole project. A concept that is not in force
// is where the logs last put it, and one that is in no log any more, like a
// relation in none, counts as the whole project.
func (r *Reading) Lands(ctx context.Context, projectID string, change projector.TermsChange) (projects []string, points []map[string]string, err error) {
	if err := r.fold(ctx); err != nil {
		return nil, nil, err
	}
	stands := map[string]termtypes.Concept{}
	for _, c := range r.stands.Concepts {
		stands[c.Concept.ID] = c.Concept
	}
	projects = []string{projectID}
	put := map[string]bool{}
	for _, cp := range change.PutConcepts {
		put[cp.ID] = true
		points = append(points, cp.Coordinates())
	}
	for _, t := range touchedBy(change) {
		concepts := []string{t.concept}
		if t.relation != "" {
			var held bool
			if concepts, held, err = r.reach.RelationConcepts(ctx, t.relation); err != nil {
				return nil, nil, err
			}
			if !held && !t.mayCreate {
				points = append(points, nil)
			}
		}
		for _, id := range concepts {
			in, _, err := r.reach.ConceptProjects(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			for _, p := range in {
				projects = appendNew(projects, p)
			}
			if cp, ok := stands[id]; ok {
				points = append(points, cp.Coordinates())
				continue
			}
			if put[id] {
				continue // it is where the change puts it
			}
			places, err := r.reach.conceptPlaces(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			points = append(points, places...)
		}
	}
	return projects, points, nil
}

// keptObjects reads each object of a project once, and keeps the first read
// that the store failed.
type keptObjects struct {
	ObjectReader
	kept   map[[2]string]*platstore.ContextObject
	failed error
}

func (k *keptObjects) GetContextObject(ctx context.Context, projectID, name string) (*platstore.ContextObject, error) {
	key := [2]string{projectID, name}
	if obj, ok := k.kept[key]; ok {
		return obj, nil
	}
	obj, err := k.ObjectReader.GetContextObject(ctx, projectID, name)
	if err != nil {
		if !errors.Is(err, platstore.ErrNoContextObject) && k.failed == nil {
			k.failed = err
		}
		return nil, err
	}
	k.kept[key] = obj
	return obj, nil
}
