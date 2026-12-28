package source

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/rootpath"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// A translation's file is written from the skeleton of its source. Every value
// outside the blocks comes from the source too: a key the recipe does not
// translate, and the layout. The server sends an item only when it holds a new
// translation of it. A value that changed in the source alone would then never
// reach a target the pull does not write. followSources writes those targets
// again, as a local materialize pass does. Each block keeps the translation its
// file holds, and a file whose bytes already follow the source is left alone.

// pulledItem names one item's translation into one language.
type pulledItem struct{ item, locale string }

// followSources writes each existing translation of the recipe's items into
// locales from its source's skeleton, except those in done, which this pull
// wrote already, and those of collections a pull limited to only leaves out.
// It returns the files it wrote. A file that lacks a translation in kept is left
// alone, and so is one that is not here at all. What they lack is returned.
func (c *Connector) followSources(ctx context.Context, services *pullServices, locales []string, done map[pulledItem]bool, only map[string]bool, kept *keptTranslations) (int, map[pulledItem][]lackedText, []error) {
	if c.app == nil {
		return 0, nil, nil
	}
	written := 0
	lacking := map[pulledItem][]lackedText{}
	var errs []error
	for _, item := range c.contentPaths() {
		if !c.pullsItem(only, item) {
			continue
		}
		for _, loc := range locales {
			if done[pulledItem{item, loc}] {
				continue
			}
			out := c.resolveTargetPath(item, loc)
			if out == "" || out == item || !c.pullsAnEdition(item, out) {
				continue
			}
			var wrote bool
			var lacks []lackedText
			_, err := rootpath.CheckRegular(c.project.Root, c.project.ResolvePath(out))
			switch {
			case err == nil:
				wrote, lacks, err = c.followSource(ctx, services, item, loc, kept.of(item, loc))
			case errors.Is(err, fs.ErrNotExist) && !escapes(err):
				lacks, err = c.lacked(ctx, services, item, loc, kept)
			}
			if len(lacks) > 0 {
				lacking[pulledItem{item, loc}] = lacks
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("%s (%s): %w", out, loc, err))
				continue
			}
			if wrote {
				written++
			}
		}
	}
	return written, lacking, errs
}

// followSource writes the translation of itemName into locale from the
// source's skeleton, each block with the translation the file holds for it.
// It reports whether the file was written. A file that lacks a translation in
// kept is not, and what it lacks is returned.
func (c *Connector) followSource(ctx context.Context, services *pullServices, itemName, locale string, kept map[string]apiclient.SyncBlock) (bool, []lackedText, error) {
	svc, err := c.pullService(ctx, services, locale, nil)
	if err != nil {
		return false, nil, err
	}
	key := model.EditionKey{Locale: model.LocaleID(locale)}
	var ops []change.Op
	var lacks []lackedText
	if _, err := svc.ReadEach(ctx, change.ReadRequest{Doc: itemName, Editions: []model.EditionKey{key}}, func(b *model.Block, r change.BlockRead) error {
		if l, ok := lackedBy(b, r, locale, kept); ok {
			lacks = append(lacks, l)
		}
		e, ok := b.Edition(key)
		if !ok || !hasText(e.Runs) {
			return nil
		}
		ops = append(ops, change.Op{
			Kind: change.KindSetContent, At: change.Ref{Doc: itemName, Block: r.Ref.Block, Edition: key},
			IfMatch: model.EditionRevision(b, key),
			Body:    &change.SetContent{Runs: e.Runs},
		})
		return nil
	}); err != nil {
		return false, nil, err
	}
	if len(lacks) > 0 {
		return false, lacks, nil
	}
	if len(ops) == 0 {
		// A file that holds no translation is the source's words: it has
		// nothing of its own for the skeleton to carry.
		return false, nil, nil
	}
	// Each operation gives a block what its file already holds, so the set
	// changes no translation and states no basis and no maker: the record of each one
	// stays as it was.
	set := change.Set{Gate: change.GateReport, Note: "pull " + locale + ": follow the source", Ops: ops}
	res, err := c.applyPull(ctx, services, svc, locale, nil, set, nil)
	if err != nil {
		return false, nil, err
	}
	if res.Status != change.SetApplied {
		for _, r := range res.Ops {
			if r.Status == change.OpRefused && r.Error != nil && r.At != nil {
				return false, nil, fmt.Errorf("block %s: %w", r.At.Block, r.Error)
			}
		}
		return false, nil, fmt.Errorf("the change set was %s", res.Status)
	}
	for _, d := range res.Docs {
		if d.Written && d.Edition != "" {
			return true, nil, nil
		}
	}
	return false, nil, nil
}
