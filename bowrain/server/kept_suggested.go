package server

import (
	"encoding/json"
	"slices"
	"time"
)

const (
	// maxKeptSuggested is how many bytes the suggested terms that a server keeps
	// may take in all.
	maxKeptSuggested = 32 << 20
	// maxKeptSuggestedOne is how many of them one workspace may take. The logs of a
	// workspace with more are replayed for each request.
	maxKeptSuggestedOne = maxKeptSuggested / 4
	// keptSuggestedFor is how long the suggested terms of a workspace stay that
	// nobody asks for.
	keptSuggestedFor = time.Hour
)

// suggestedByProject is the writes of terms that stand as suggestions in the logs of
// a workspace's projects, by project (Server.suggestedTerms).
type suggestedByProject map[string]suggestedInProject

// asked is a copy with the effect of each write that effects names, and with no
// other. It reports false when one of those effects was not read.
func (t suggestedByProject) asked(effects func(projectID string, sg suggestedTerm) bool) (suggestedByProject, bool) {
	out := make(suggestedByProject, len(t))
	for projectID, in := range t {
		in.writes = slices.Clone(in.writes)
		for i, sg := range in.writes {
			switch wants := effects(projectID, sg); {
			case !wants:
				in.writes[i].effect = nil
			case sg.effect == nil:
				return nil, false
			}
		}
		out[projectID] = in
	}
	return out, true
}

// hasEffect reports whether the effect of the write op in a project's log was
// read.
func (t suggestedByProject) hasEffect(projectID, op string) bool {
	return slices.ContainsFunc(t[projectID].writes, func(sg suggestedTerm) bool { return sg.op.ID == op && sg.effect != nil })
}

// count is how many writes there are, and of how many the effect was read.
func (t suggestedByProject) count() (writes, effects int) {
	for _, in := range t {
		writes += len(in.writes)
		for _, sg := range in.writes {
			if sg.effect != nil {
				effects++
			}
		}
	}
	return writes, effects
}

// size is about how many bytes of memory the writes take: their text twice, for
// the structures around it, and a fixed part for each entry.
func (t suggestedByProject) size() int {
	const entry = 256
	size := 0
	for _, in := range t {
		size += entry * len(in.pushers)
		for _, sg := range in.writes {
			size += entry*(1+len(sg.heldBy)+len(sg.lands)+len(sg.points)) + len(sg.op.Payload)
			for _, part := range []any{sg.change, sg.effect} {
				text, err := json.Marshal(part)
				if err != nil {
					return maxKeptSuggested + 1
				}
				size += 2 * len(text)
			}
		}
	}
	return size
}

// keptSuggested keeps the suggested terms of the workspaces that somebody asked
// about lately, by workspace. What a write would change follows from the logs of
// the workspace's projects alone. So it holds until one of those logs changes, or
// a project joins or leaves the workspace (admission.Listed.Position), and a
// request reads that position first. Who may see or decide a write is read for
// each request, and so are the terms as they stand and the proposals of the
// server.
type keptSuggested struct {
	keptAt[string, suggestedByProject]
}

// keep keeps the suggested terms of a workspace as read at the position at.
func (k *keptSuggested) keep(workspaceID string, at position, terms suggestedByProject) {
	k.keepWithin(keptLimits{all: maxKeptSuggested, one: maxKeptSuggestedOne, unused: keptSuggestedFor}, workspaceID, at, terms, terms.size())
}
