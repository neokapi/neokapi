package source

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/host"
)

// A person corrects a translation in its own file, and the venue has the earlier
// one. A push finds such a correction and sends it (venue.FileTranslation.Corrects).
//
// A push reads the files whose content changed since the last push that read them
// (SyncCache.TranslationsRead). A wording that a pull wrote or that a run made is in
// the project's history, and is no correction. For the rest, a request to the venue
// returns which wordings the block never had there. A wording that it had is an
// earlier version from the venue, and one that it never had is somebody's work.

// maxChangesRead is how many changes to one translation are read to find who made
// it, the latest first.
const maxChangesRead = 100

// correction is a translation in a file that can be one, at the place of its text
// in a push.
type correction struct {
	item string
	text *model.Block
	// local is the key the checkout's records have the text under.
	local string
	found host.FileTranslation
}

// changedFiles are the languages whose translations of item are read again, since
// the file changed or force is set. It adds the digest of each to read, by path.
func (c *Connector) changedFiles(files *host.FileTranslations, item string, languages []model.LocaleID, force bool, read map[string]string) map[model.LocaleID]bool {
	changed := map[model.LocaleID]bool{}
	had := c.cache.TranslationsRead[heldStream(c.stream)]
	for _, l := range languages {
		path, digest := files.Digest(item, l)
		if digest == "" || !force && had[path] == digest {
			continue
		}
		changed[l], read[path] = true, digest
	}
	return changed
}

// noteRead records the files whose corrections the venue has, and reports whether
// that changed anything.
func (c *Connector) noteRead(read map[string]string) bool {
	stream := heldStream(c.stream)
	had := c.cache.TranslationsRead[stream]
	if !slices.ContainsFunc(slices.Collect(maps.Keys(read)), func(path string) bool { return had[path] != read[path] }) {
		return false
	}
	now := maps.Clone(had)
	if now == nil {
		now = map[string]string{}
	}
	maps.Copy(now, read)
	if c.cache.TranslationsRead == nil {
		c.cache.TranslationsRead = map[string]map[string]string{}
	}
	c.cache.TranslationsRead[stream] = now
	return true
}

// corrections returns those of the translations into locale that somebody wrote in
// place of the venue's. known is false for a venue without this request.
//
// A plural or select has several texts and the request has room for one, so it is
// not sent as a correction.
func (c *Connector) corrections(ctx context.Context, locale model.LocaleID, found []correction) (out []venue.FileTranslation, known bool, err error) {
	made, err := c.madeHere(ctx, locale)
	if err != nil {
		return nil, false, err
	}
	var asked []venue.AskedWording
	var left []correction
	for _, f := range found {
		runs := f.found.Edition.Runs
		text := model.RunsReadText(runs)
		if !hasText(runs) || model.HasStructuredRuns(runs) || holdsPicker(text) {
			continue
		}
		accounted, replaces, err := made(f)
		if err != nil {
			return nil, false, err
		}
		if accounted {
			continue
		}
		left = append(left, f)
		t := c.fileTranslation(f.item, f.text, f.found)
		t.Corrects, t.Replaces = true, replaces
		out = append(out, t)
		asked = append(asked, venue.AskedWording{Item: t.Item, Unit: t.Unit, Hash: venue.WordingHash(text)})
	}
	if len(left) == 0 {
		return nil, true, nil
	}
	never, known, err := c.client.NeverHadHere(ctx, string(locale), asked)
	if err != nil {
		return nil, false, fmt.Errorf("read from the server which translations into %s it has had: %w", locale, err)
	}
	if !known {
		return nil, false, nil
	}
	i := -1
	return slices.DeleteFunc(out, func(venue.FileTranslation) bool { i++; return !never[i] }), true, nil
}

// madeHere returns what the project's history has on a translation into locale:
// whether a pull or a run here left it, and otherwise which wordings it took the
// place of, back to the last one that a pull or a run left. Without the history,
// nothing is on record.
func (c *Connector) madeHere(ctx context.Context, locale model.LocaleID) (func(correction) (bool, []string, error), error) {
	db, err := c.app.ProjectDB(ctx, c.project.Root)
	if err != nil {
		return nil, fmt.Errorf("open the project store: %w", err)
	}
	docs, err := c.app.DocumentIndex(ctx, c.project.Root)
	if err != nil {
		return nil, fmt.Errorf("read the project's documents: %w", err)
	}
	hist, key := db.History(), model.EditionKey{Locale: locale}
	return func(f correction) (bool, []string, error) {
		rows, err := hist.Edition(ctx, docs.Key(f.item), f.local, variantText(key), maxChangesRead)
		if err != nil {
			return false, nil, fmt.Errorf("read the block history of %s: %w", f.item, err)
		}
		rev := model.RunsRevision(key, f.found.Edition.Runs)
		return accountedFor(rows, rev), replacedBy(rows, rev), nil
	}, nil
}

// accountedFor reports whether a pull or a run in this checkout made the wording at
// rev, by the changes to a translation, the latest first. The earliest change to it
// is the one that counts, because a later read can record a draft as an edit in the
// file, and a run can put back what somebody wrote. The wording is a person's or an
// agent's when they wrote the same words through kapi. A run whose result was a
// wording that the file had already did not make it.
func accountedFor(rows []history.Row, rev string) bool {
	accounted := false
	for _, r := range rows {
		if r.After != rev || host.FoundByFlow(r) {
			continue
		}
		write := venue.EditionWrite{Writer: r.Actor, Origin: r.Origin}
		if write.ByHand() {
			return false
		}
		accounted = leftByKapi(write)
	}
	return accounted
}

func leftByKapi(w venue.EditionWrite) bool { return w.Origin == venue.OriginPull || w.ByARun() }

// replacedBy lists the wordings that the one at rev took the place of, by the
// changes to a translation, the latest first: back to the last one that a pull or
// a run left.
func replacedBy(rows []history.Row, rev string) (replaced []string) {
	add := func(earlier string) {
		if earlier != "" && earlier != rev && earlier != model.AbsentRevision && !slices.Contains(replaced, earlier) {
			replaced = append(replaced, earlier)
		}
	}
	for _, r := range rows {
		add(r.After)
		if r.After != rev && !host.FoundByFlow(r) && leftByKapi(venue.EditionWrite{Writer: r.Actor, Origin: r.Origin}) {
			return replaced
		}
		add(r.Before)
	}
	return replaced
}

// besideSource is the basis of a translation that nobody recorded one for, an edit
// in a file: the original that was beside it when it was read. b has the original
// as it is now.
func besideSource(b *model.Block, source model.LocaleID, k model.EditionKey, r history.Row) string {
	switch {
	case r.ContentHash == "" || r.After == model.RunsRevision(k, b.SourceRuns()):
		return "" // nothing on record, or a copy of the original
	case r.ContentHash == model.ComputeContentHash(b.SourceText()):
		return venue.SourceRevision(b, source)
	}
	return venue.EarlierSource(r.ContentHash)
}
