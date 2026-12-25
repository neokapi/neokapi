package host

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
	"testing/fstest"
	"time"

	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// GovernanceState says what a push does with the recipe's governance.
type GovernanceState string

const (
	// GovernanceNone: the project's context does not live on a venue, so its
	// governance is the recipe and nothing travels.
	GovernanceNone GovernanceState = ""
	// GovernanceAgreed: the head this checkout holds is the recipe's
	// governance.
	GovernanceAgreed GovernanceState = "agreed"
	// GovernanceUnchanged: the recipe holds the governance this checkout last
	// agreed with the venue, and the checkout holds no newer head.
	GovernanceUnchanged GovernanceState = "unchanged"
	// GovernanceBehind: the venue holds governance the recipe has not taken:
	// a newer head than the one this checkout last agreed, while the recipe
	// still holds what it agreed, or a head this checkout never agreed with.
	// The venue is the project's governance source, so nothing is written.
	GovernanceBehind GovernanceState = "behind"
	// GovernanceConflict: the recipe changed since this checkout last agreed
	// with the venue, and so did the venue's governance, in a way the recipe
	// does not hold. Neither is written over the other; a person reconciles
	// the two.
	GovernanceConflict GovernanceState = "conflict"
	// GovernanceWritten: the recipe changed since the last agreement, and the
	// push carries a governance write over the head it last agreed with.
	GovernanceWritten GovernanceState = "written"
)

// GovernanceAgreement is the governance a checkout last agreed with its
// venue: the digest of what both held (projector.GovernanceDigest), and the
// id of the governance write that holds it on the venue.
type GovernanceAgreement struct {
	Digest string
	Head   string
}

// GovernanceAt returns the governance digest of the recipe data holds, read
// as the push reads the recipe in the working tree
// (projector.GovernanceDigest of its document and settings). files is the
// project directory the recipe's context files are read from
// (project.KapiProject.LoadContextFiles). StageGovernanceWrite calls it with
// the recipe and the context files at a git commit.
type GovernanceAt func(ctx context.Context, recipe []byte, files fs.FS) (digest string, err error)

// GovernanceStage is what StageGovernanceWrite decided, and the write the
// push carries when it decided to write.
type GovernanceStage struct {
	State GovernanceState
	// Digest is the recipe's governance digest.
	Digest string
	// Head is the head of the governance this checkout's log holds, "" for
	// none.
	Head string
	// HeadCommit is the git commit Head was read from, set for
	// GovernanceBehind when the head names one that this clone does not
	// have. A shallow clone lacks the commits before its depth.
	HeadCommit string
	// Replaced is what the head holds otherwise than the recipe, set when
	// ReplaceGovernance writes over it.
	Replaced []GovernanceChange
	// Op is the governance write the push carries, Base the head it was
	// written over, and Objects the remote objects that carry it.
	Op      string
	Base    string
	Objects []workspace.Object
	// Agreement is what the checkout agrees with the venue once the push
	// lands: set for GovernanceAgreed and GovernanceWritten.
	Agreement *GovernanceAgreement
	// Conflict is set for GovernanceConflict.
	Conflict *GovernanceConflictError
}

// StageGovernanceWrite decides what a push of the project carries for the
// recipe's governance g, given what the checkout last agreed with the venue,
// from the governance this checkout's log holds. A caller that is about to
// write, or finds the recipe behind or in conflict, pulls the project's
// context and decides again, so the answer rests on the venue's head.
//
//   - The head this checkout holds is the recipe's governance: agreed.
//   - The recipe holds what was last agreed: unchanged, or behind a newer
//     head the venue recorded since.
//   - The recipe changed since: the push carries a governance write over the
//     head, when that head is the one last agreed (or the venue holds none).
//     A head this checkout never agreed with is the venue's governance, which
//     the recipe is behind. A head that moved since the agreement is a
//     conflict, refused before anything is sent, until the recipe holds what
//     that head changed: the write then goes over it and loses nothing. The
//     venue appends the write only over its own head, so a head that moves in
//     between refuses the push there.
//
// The repository can stand for the agreement, when at reads the recipe's
// governance from bytes (nil turns this off):
//
//   - A head that names a git commit counts as agreed when the commit is an
//     ancestor of HEAD and the recipe there holds the head's governance. The
//     recipe changed since in this repository, so the push writes over the
//     head, as from a checkout that agreed with it. A fresh clone in CI holds
//     no sync cache and agrees with nothing otherwise.
//   - A write names HEAD as its commit when the recipe at HEAD holds the
//     governance it writes: a recipe with changes not yet committed names
//     none.
//
// The write is staged as remote objects and is not recorded in the
// checkout's log: a refused write leaves nothing behind, and a pull brings an
// appended one back. GovernanceNone when the project's context does not live
// on a venue, or the project is in no workspace there.
func (a *App) StageGovernanceWrite(ctx context.Context, projectPath string, g projector.Governance, agreed GovernanceAgreement, at GovernanceAt) (GovernanceStage, error) {
	var out GovernanceStage
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return out, err
	}
	info, err := resolveBackend(layout)
	if err != nil {
		return out, err
	}
	if !info.travelsWithContent() {
		return out, nil
	}
	w, err := a.Projector(ctx, layout.Root)
	if err != nil {
		return out, err
	}
	head, err := w.Governance(ctx)
	if err != nil {
		return out, err
	}
	g.Base, g.Commit = "", ""
	out.Digest = g.Digest()
	if head != nil && head.Digest() != out.Digest && head.Digest() != agreed.Digest && at != nil &&
		recipeAgreesAt(ctx, layout, head.Commit, head.Digest(), at) {
		agreed = GovernanceAgreement{Digest: head.Digest(), Head: head.ID}
	}
	newer := false
	if head != nil {
		out.Head = head.ID
		if head.Digest() == out.Digest {
			out.State = GovernanceAgreed
			out.Agreement = &GovernanceAgreement{Digest: out.Digest, Head: head.ID}
			return out, nil
		}
		// A head older than the write last agreed is one this checkout has
		// not pulled its own write over yet.
		newer = head.ID > agreed.Head && head.Digest() != agreed.Digest
	}
	switch {
	case agreed.Digest == out.Digest && newer, head != nil && agreed.Digest == "":
		out.State = GovernanceBehind
		if head.Commit != "" && !holdsCommit(ctx, layout, head.Commit) {
			out.HeadCommit = head.Commit
		}
		return out, nil
	case agreed.Digest == out.Digest:
		out.State = GovernanceUnchanged
		return out, nil
	case newer:
		out.Conflict, err = governanceConflict(ctx, w, agreed, head, g)
		if err != nil {
			return out, err
		}
		if out.Conflict != nil {
			out.State = GovernanceConflict
			return out, nil
		}
	}
	g.Base = max(agreed.Head, out.Head)
	// The write goes to the remote the project's ledger syncs with, under
	// the writer id this workspace holds there.
	s, err := a.contextSync(ctx, info, w)
	if err != nil {
		return out, err
	}
	if s == nil {
		return out, fmt.Errorf("project %s keeps no log to write its governance to", w.Key())
	}
	writer, err := s.WriterID(ctx)
	if err != nil {
		return out, err
	}
	if at != nil {
		if sha, err := gitOutput(ctx, filepath.Dir(layout.RecipePath), "rev-parse", "--verify", "HEAD^{commit}"); err == nil {
			commit := strings.TrimSpace(string(sha))
			if recipeAgreesAt(ctx, layout, commit, out.Digest, at) {
				g.Commit = commit
			}
		}
	}
	now := time.Now()
	id := workspace.NewOpID(now, g.Base)
	op, objs, err := projector.GovernanceObjects(w.Key(), writer, id, now,
		projector.Origin{By: "push", Source: project.RecipeFileName}, g)
	if err != nil {
		return out, err
	}
	out.State, out.Op, out.Base, out.Objects = GovernanceWritten, op.ID, g.Base, objs
	out.Agreement = &GovernanceAgreement{Digest: out.Digest, Head: op.ID}
	return out, nil
}

// ReplaceGovernance stages a write of the recipe's governance g over the head
// this checkout holds, whatever the checkout last agreed with, and names what
// the head holds otherwise (GovernanceStage.Replaced). A person asks for it:
// it settles a head the recipe cannot agree with, such as one written before
// writes named their commit. The write rests on the head read here, so the
// venue refuses it when its head has moved, and admission judges it as any
// other. A venue without governance, or one that holds g, is answered as by
// StageGovernanceWrite.
func (a *App) ReplaceGovernance(ctx context.Context, projectPath string, g projector.Governance, at GovernanceAt) (GovernanceStage, error) {
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return GovernanceStage{}, err
	}
	w, err := a.Projector(ctx, layout.Root)
	if err != nil {
		return GovernanceStage{}, err
	}
	head, err := w.Governance(ctx)
	if err != nil {
		return GovernanceStage{}, err
	}
	var agreed GovernanceAgreement
	if head != nil {
		agreed = GovernanceAgreement{Digest: head.Digest(), Head: head.ID}
	}
	stage, err := a.StageGovernanceWrite(ctx, projectPath, g, agreed, at)
	if err != nil || head == nil || stage.State != GovernanceWritten {
		return stage, err
	}
	stage.Replaced, err = governanceNotTaken(g, head.Governance, g)
	return stage, err
}

// holdsCommit reports whether the project's clone has the git commit.
func holdsCommit(ctx context.Context, layout project.Layout, commit string) bool {
	_, err := gitOutput(ctx, filepath.Dir(layout.RecipePath), "cat-file", "-e", commit+"^{commit}")
	return err == nil
}

// governanceConflict says why the recipe's governance g is not written over
// head, a write newer than the one agreed with the venue. It is nil when g
// holds everything head changed since.
func governanceConflict(ctx context.Context, w *projector.Projector, agreed GovernanceAgreement, head *projector.GovernanceHead, g projector.Governance) (*GovernanceConflictError, error) {
	refused := &GovernanceConflictError{Commit: head.Commit}
	base, err := w.GovernanceHolding(ctx, agreed.Digest)
	if err != nil || base == nil {
		return refused, err
	}
	if refused.NotTaken, err = governanceNotTaken(base.Governance, head.Governance, g); err != nil {
		return refused, err
	}
	if len(refused.NotTaken) == 0 {
		return nil, nil
	}
	return refused, nil
}

// recipeAgreesAt reports whether the recipe at git commit holds governance
// with digest: the commit is in the history of the checkout's HEAD, and the
// recipe file there reads as that governance. Anything git cannot answer,
// such as a commit a shallow clone lacks, reads as no.
func recipeAgreesAt(ctx context.Context, layout project.Layout, commit, digest string, at GovernanceAt) bool {
	if commit == "" || layout.RecipePath == "" {
		return false
	}
	dir := filepath.Dir(layout.RecipePath)
	if _, err := gitOutput(ctx, dir, "merge-base", "--is-ancestor", commit, "HEAD"); err != nil {
		return false
	}
	data, err := gitOutput(ctx, dir, "show", commit+":./"+filepath.Base(layout.RecipePath))
	if err != nil {
		return false
	}
	files, err := contextFilesAt(ctx, dir, commit)
	if err != nil {
		return false
	}
	d, err := at(ctx, data, files)
	return err == nil && d == digest
}

// contextFilesAt returns the context files of the project in dir as git
// commit holds them, as a file system of those files alone, so the recipe's
// governance at the commit is read with the context files it had then.
func contextFilesAt(ctx context.Context, dir, commit string) (fs.FS, error) {
	list, err := gitOutput(ctx, dir, "ls-tree", "-r", "-z", "--name-only", commit)
	if err != nil {
		return nil, err
	}
	files := fstest.MapFS{}
	for name := range strings.SplitSeq(string(list), "\x00") {
		if name == "" || !project.IsContextFileName(path.Base(name)) {
			continue
		}
		data, err := gitOutput(ctx, dir, "show", commit+":./"+name)
		if err != nil {
			return nil, err
		}
		files[name] = &fstest.MapFile{Data: data}
	}
	return files, nil
}
