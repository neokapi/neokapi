package host

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/contextop/optypes"
)

// evidenceInProject names the file of each piece of evidence by its path in
// the project, whichever way the caller spelled it. The log is shared with
// everyone who works on the project, and an absolute path means something on
// one machine alone. A file outside the project is refused.
func (s *contextOpsSession) evidenceInProject(evidence []optypes.Evidence) ([]optypes.Evidence, error) {
	out := slices.Clone(evidence)
	for i, e := range out {
		if e.Path == "" {
			continue
		}
		rel, ok := evidencePath(s.root, e.Path)
		if !ok {
			return nil, errOutsideEvidence(e.Path)
		}
		out[i].Path = rel
	}
	return out, nil
}

// errOutsideEvidence refuses evidence in a file outside the project, and says
// what to give instead.
func errOutsideEvidence(path string) error {
	return fmt.Errorf("%s is outside this project. A note takes the path of a file in the project: "+
		"give a file there, or leave the file out and write in the text where you saw it", path)
}

// setEvidenceInProject is evidenceInProject for a change set applied in the
// project at recipe. The set's evidence is recorded with the operations that
// write the project's context, so a set with none of them keeps what it says.
func setEvidenceInProject(recipe string, set change.Set) (change.Set, error) {
	if recipe == "" || !slices.ContainsFunc(set.Ops, func(op change.Op) bool { return recordsEvidence(op.Kind) }) {
		return set, nil
	}
	set.Evidence = slices.Clone(set.Evidence)
	for i, e := range set.Evidence {
		if e.Path == "" {
			continue
		}
		rel, ok := evidencePath(filepath.Dir(recipe), e.Path)
		if !ok {
			return set, &change.Error{Code: change.CodeInvalid, Pointer: fmt.Sprintf("/evidence/%d/path", i),
				Message: e.Path + " is outside this project. Evidence takes the path of a file in the project"}
		}
		set.Evidence[i].Path = rel
	}
	return set, nil
}

// recordsEvidence reports whether an operation's record carries the change
// set's evidence (assetEntry).
func recordsEvidence(kind change.Kind) bool {
	return kind == change.KindTerm || kind == change.KindMemory
}

// evidencePath is path as its slash-separated path under root, and whether it
// lies there. An absolute path is compared with every symbolic link resolved,
// because one directory can have two spellings. A relative path is read from
// the working directory when a file is there, as a shell completes it, and
// from the project's root otherwise, as an agent's tool gives it.
//
// With no root there is no checkout to compare with: a relative path stands,
// and an absolute one is no path in the project.
func evidencePath(root, path string) (string, bool) {
	if filepath.IsAbs(path) {
		if root == "" {
			return "", false
		}
		if rel, ok := underRoot(root, path); ok {
			return rel, true
		}
		return underRoot(NormalizeCheckoutPath(root), NormalizeCheckoutPath(path))
	}
	if root == "" {
		rel := filepath.Clean(filepath.FromSlash(path))
		return filepath.ToSlash(rel), filepath.IsLocal(rel)
	}
	here, inHere := underRoot(root, filepath.Join(relativeBase(root), filepath.FromSlash(path)))
	if inHere {
		if _, err := statInProject(root, filepath.Join(root, filepath.FromSlash(here))); err == nil {
			return here, true
		}
	}
	if rel, ok := underRoot(root, filepath.Join(root, filepath.FromSlash(path))); ok {
		return rel, true
	}
	return here, inHere
}
