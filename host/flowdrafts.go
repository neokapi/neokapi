package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/rootpath"
)

// A convergence pass under a delivery gate writes drafts into the run's own
// tree (host/convergedrafts.go), and delivery puts a locale's drafts where
// the recipe points once the locale clears its gate. Delivery commits each
// draft through the file home, under the lock of its destination and only while
// that holds what the run first read there. What it changed is recorded as the
// flow's content.edit.

// A destination that changed while the run worked, by a person or by another
// language of the run, takes the run's own operations through the change
// service. The revisions the run first read guard them, as they do for a moved
// file of an ungated run.

// draftDeliveries holds, for each translation a run drafts, what its delivery
// needs: the digest and the revisions the run first read at its destination, and
// the follower of the latest pass that drafted it. Two languages can go to one
// file, so each has a delivery of its own, and the second finds the file moved.
type draftDeliveries struct {
	mu     sync.Mutex
	byDest map[drafted]*draftDelivery
}

// drafted names a translation by its language and its destination.
type drafted struct {
	dest   string
	locale model.LocaleID
}

func draftedAt(dest string, locale model.LocaleID) drafted {
	return drafted{absPath(dest), model.NormalizeLocale(locale)}
}

// draftDelivery is one translation's delivery.
type draftDelivery struct {
	// before is the destination's digest when a pass first opened a draft
	// of it, whether or not the run follows the document.
	digested sync.Once
	before   string
	err      error
	// revisions are the destination as the change service first read it,
	// for a document the run follows.
	read      sync.Once
	revisions revisions
	readErr   error

	mu sync.Mutex
	// doc follows the latest pass's draft of the destination.
	doc *flowDoc
}

func newDraftDeliveries() *draftDeliveries {
	return &draftDeliveries{byDest: map[drafted]*draftDelivery{}}
}

// first returns the delivery of dest in locale, digesting the destination the
// first time a pass opens a draft of it. The digest is taken outside the run-wide
// lock, so the converge workers' passes do not wait on each other's reads.
func (d *draftDeliveries) first(home *filehome.Home, dest string, locale model.LocaleID) (*draftDelivery, error) {
	if d == nil {
		return nil, nil
	}
	key := draftedAt(dest, locale)
	d.mu.Lock()
	dd, ok := d.byDest[key]
	if !ok {
		dd = &draftDelivery{}
		d.byDest[key] = dd
	}
	d.mu.Unlock()
	dd.digested.Do(func() { dd.before, dd.err = home.Digest(dest) })
	return dd, dd.err
}

// firstRevisions returns the destination's revisions as read the first time
// a pass that follows the document asked.
func (dd *draftDelivery) firstRevisions(read func() (revisions, error)) (revisions, error) {
	dd.read.Do(func() { dd.revisions, dd.readErr = read() })
	return dd.revisions, dd.readErr
}

// drafted notes the follower of the pass that last drafted a destination.
func (d *draftDeliveries) drafted(doc *flowDoc) {
	if d == nil || doc.delivery == nil {
		return
	}
	doc.delivery.mu.Lock()
	defer doc.delivery.mu.Unlock()
	doc.delivery.doc = doc
}

// drafts returns the followers of the latest pass that drafted each
// destination of a locale, for documents the run follows and writes a
// target-language file of.
func (d *draftDeliveries) drafts(locale model.LocaleID) []*flowDoc {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	dests := make([]*draftDelivery, 0, len(d.byDest))
	for _, dd := range d.byDest {
		dests = append(dests, dd)
	}
	d.mu.Unlock()
	want := model.NormalizeLocale(locale)
	var out []*flowDoc
	for _, dd := range dests {
		dd.mu.Lock()
		doc := dd.doc
		dd.mu.Unlock()
		if doc == nil || !doc.track || doc.inPlace || doc.svc == nil {
			continue
		}
		if model.NormalizeLocale(doc.edition.Locale) != want {
			continue
		}
		out = append(out, doc)
	}
	slices.SortFunc(out, func(a, b *flowDoc) int { return strings.Compare(a.ref, b.ref) })
	return out
}

// draftsNotInFiles counts the translations that docs, the latest drafts of a
// run, have and their files do not. Wording of a file that `kapi merge` leaves
// as it is (App.settledInFile) counts as the text's translation, also where
// the draft is different. recipe is the manifest of the project. It reads the
// files, so the run's draft tree is closed by then.
func (a *App) draftsNotInFiles(ctx context.Context, recipe string, docs []*flowDoc) (int, error) {
	n := 0
	for _, doc := range docs {
		texts := doc.notInFile()
		if len(texts) > 0 && doc.exists {
			settled, err := a.settledInFile(ctx, filepath.Dir(recipe), recipe, doc.ref, doc.edition.Locale)
			if err != nil {
				return 0, err
			}
			texts = slices.DeleteFunc(texts, func(key string) bool {
				_, left := settled[key]
				return left
			})
		}
		n += len(texts)
	}
	return n, nil
}

// notInFile lists, by block key, the texts whose translation the run made and
// the file does not have. The run read the file before it started, together with
// the drafts of the workspace home. A translation that was in the workspace home
// then is listed too, although the run made it again as it was.
func (doc *flowDoc) notInFile() []string {
	doc.mu.Lock()
	defer doc.mu.Unlock()
	text := editionText(doc.edition)
	made := map[string]bool{}
	for key, lb := range doc.left {
		if ed, ok := lb.editions[text]; ok && ed.rev != model.AbsentRevision {
			made[key] = true
		}
	}
	for at := range doc.producers {
		if at[1] == text && (!doc.exists || doc.before[at[0]].kept) {
			made[at[0]] = true
		}
	}
	return slices.Collect(maps.Keys(made))
}

// take returns and forgets the delivery of a destination in locale.
func (d *draftDeliveries) take(dest string, locale model.LocaleID) *draftDelivery {
	if d == nil {
		return nil
	}
	key := draftedAt(dest, locale)
	d.mu.Lock()
	defer d.mu.Unlock()
	dd := d.byDest[key]
	delete(d.byDest, key)
	return dd
}

func absPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// noteDraft records that doc's pass drafted its destination.
func (a *App) noteDraft(doc *flowDoc, _ *filehome.Produced) {
	a.convergeDeliveries.drafted(doc)
}

// deliverDrafts commits one locale's drafted files onto the destinations the
// recipe resolved for them and returns those destinations. It is the delivery
// the ship gate governs: it runs for a locale that cleared its gate and for no
// other, so a parked locale's files are genuinely absent rather than present
// and unblessed. It delivers the run's own output rather than re-deriving it,
// because the pass is what produced the bytes; the block store is a second,
// independent record of the same work and is written on top afterwards.
//
// The destinations are named rather than counted because they are also the
// run's answer to "which translations on disk did I write".
func (a *App) deliverDrafts(ctx context.Context, locale model.LocaleID) ([]string, error) {
	if a.convergeDraftDir == "" || a.convergeDraftRoot == "" {
		return nil, nil
	}
	// The locale names one subtree of the draft tree, and nothing else.
	if loc := string(locale); loc == "" || !filepath.IsLocal(loc) || filepath.Base(loc) != loc {
		return nil, fmt.Errorf("deliver drafts: %q is not a locale", loc)
	}
	base := filepath.Join(a.convergeDraftDir, string(locale))
	if _, err := os.Stat(base); err != nil {
		return nil, nil
	}
	home := a.flowHome(a.convergeDraftRoot)
	var delivered []string
	err := filepath.WalkDir(base, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(base, path)
		if rerr != nil {
			return rerr
		}
		dest := filepath.Join(a.convergeDraftRoot, rel)
		if derr := a.deliverDraft(ctx, home, path, dest, locale); derr != nil {
			return fmt.Errorf("deliver %s: %w", rel, derr)
		}
		delivered = append(delivered, dest)
		return nil
	})
	return delivered, err
}

// deliverDraft commits the draft at path in locale onto dest and records what
// it changed.
func (a *App) deliverDraft(ctx context.Context, home *filehome.Home, path, dest string, locale model.LocaleID) error {
	dd := a.convergeDeliveries.take(dest, locale)
	var doc *flowDoc
	before := ""
	if dd != nil && dd.err == nil {
		before = dd.before
		dd.mu.Lock()
		doc = dd.doc
		dd.mu.Unlock()
		if doc != nil && doc.track {
			doc.before = dd.revisions
		}
	} else {
		// A draft no pass opened through a follower: the destination as it
		// stands now.
		var err error
		if before, err = home.Digest(dest); err != nil {
			return err
		}
	}
	if a.printOps != nil {
		// A run that prints its change set prints what this delivery would
		// commit, and commits nothing.
		if doc == nil || !doc.track {
			return nil
		}
		want, err := home.Digest(path)
		if err != nil {
			return err
		}
		return doc.printDocument(ctx, dest, want)
	}
	p, err := home.Produce(ctx, dest, before, func(w io.Writer) error {
		f, oerr := rootpath.OpenRegular(a.convergeDraftDir, path)
		if oerr != nil {
			return oerr
		}
		defer f.Close()
		_, cerr := io.Copy(w, f)
		return cerr
	})
	if err != nil {
		return err
	}
	defer func() { _ = p.Release() }()
	err = p.Commit(ctx)
	if errors.Is(err, filehome.ErrMoved) && doc != nil && doc.track && doc.svc != nil {
		return doc.applyAgain(ctx, err)
	}
	if err != nil {
		return err
	}
	if doc == nil || !doc.track || doc.fc.rec == nil {
		return nil
	}
	return doc.record(ctx, p.Written(), p.Before(), p.After())
}
