package source

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	bproject "github.com/neokapi/neokapi/host/venue/project"
)

// missingTargets returns the target files earlier pulls of this stream wrote
// into one of locales that are gone from the checkout. A file whose source is
// gone too is left out: a pull retires that item and writes nothing for it.
func (c *Connector) missingTargets(locales []string) []bproject.PulledFile {
	var gone []bproject.PulledFile
	for _, f := range c.cache.Pulled[heldStream(c.stream)] {
		if slices.Contains(locales, f.Language) && c.absent(f.File) && !c.absent(f.Item) {
			gone = append(gone, f)
		}
	}
	return gone
}

// absent reports whether no file is at rel, a path inside the project.
func (c *Connector) absent(rel string) bool {
	_, err := rootpath.CheckRegular(c.project.Root, c.project.ResolvePath(rel))
	return errors.Is(err, fs.ErrNotExist) && !escapes(err)
}

// andOthers is the tail of a sentence that names one file of n+1.
func andOthers(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return " and 1 other file"
	default:
		return fmt.Sprintf(" and %d other files", n)
	}
}

// lackedText is a translation that an earlier pull brought and a file of this
// checkout lacks. block is the text's key here.
type lackedText struct {
	sent   apiclient.SyncBlock
	locale string
	block  string
}

// sentText names a translation of an item's text. A name without a language is
// of the text in every language.
type sentText struct{ item, match, locale string }

// keptTranslations are the translations that earlier pulls brought. The server
// sends a translation once. A text whose source reached this checkout after its
// translation did would otherwise stay in the source language, and so would one
// whose file was put back as an earlier commit has it.
type keptTranslations struct {
	// items holds the blocks the server sent, by item.
	items map[string][]apiclient.SyncBlock
	// sent names the texts this pull has newer word of. Nothing is kept of them.
	sent map[sentText]bool
}

// of returns the kept translations of itemName into locale, by match key.
func (k *keptTranslations) of(itemName, locale string) map[string]apiclient.SyncBlock {
	if k == nil {
		return nil
	}
	var out map[string]apiclient.SyncBlock
	for _, sb := range k.items[itemName] {
		if len(sb.Targets[locale]) == 0 {
			continue
		}
		match := syncMatchKey(sb)
		if k.sent[sentText{itemName, match, ""}] || k.sent[sentText{itemName, match, locale}] {
			continue
		}
		if out == nil {
			out = map[string]apiclient.SyncBlock{}
		}
		out[match] = sb
	}
	return out
}

// lackedBy returns the translation in kept that the file read as b lacks, if it
// lacks one. A file that holds the source's words for a text lacks its
// translation, unless the translation has the same words. A translation of
// other source words than b has says nothing about b.
func lackedBy(b *model.Block, r change.BlockRead, locale string, kept map[string]apiclient.SyncBlock) (lackedText, bool) {
	sb, ok := kept[localMatchKey(b)]
	if !ok {
		return lackedText{}, false
	}
	from := apiclient.SyncBlockToBlock(sb)
	e, ok := from.TargetEdition(model.LocaleID(locale))
	if !ok || !hasText(e.Runs) {
		return lackedText{}, false
	}
	if now, ok := b.TargetEdition(model.LocaleID(locale)); ok && hasText(now.Runs) {
		source := wordsOf(b.SourceRuns())
		if wordsOf(now.Runs) != source || wordsOf(e.Runs) == source {
			return lackedText{}, false
		}
	}
	if runsKey(from.SourceRuns()) != runsKey(b.SourceRuns()) {
		return lackedText{}, false
	}
	sb.Targets = map[string][]apiclient.SyncSegment{locale: sb.Targets[locale]}
	return lackedText{sent: sb, locale: locale, block: r.Ref.Block}, true
}

// lacked returns the translations of itemName into locale in kept that the file
// here lacks, which is each of them where there is no file. Without the source
// there is nothing to write.
func (c *Connector) lacked(ctx context.Context, services *pullServices, itemName, locale string, kept *keptTranslations) ([]lackedText, error) {
	brought := kept.of(itemName, locale)
	// A projection is written whole, from the same translations.
	file := c.resolveTargetPath(itemName, locale)
	if len(brought) == 0 || file == "" || file == itemName || c.absent(itemName) || !c.pullsAnEdition(itemName, file) {
		return nil, nil
	}
	svc, err := c.pullService(ctx, services, locale, nil)
	if err != nil {
		return nil, err
	}
	var out []lackedText
	_, err = svc.ReadEach(ctx, change.ReadRequest{Doc: itemName, Editions: []model.EditionKey{{Locale: model.LocaleID(locale)}}}, func(b *model.Block, r change.BlockRead) error {
		if l, ok := lackedBy(b, r, locale, brought); ok {
			out = append(out, l)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%s (%s): %w", file, locale, err)
	}
	return out, nil
}

// wordsOf names the words of runs: two that differ in white space alone have
// the same.
func wordsOf(runs []model.Run) string { return venue.WordingHash(model.RunsReadText(runs)) }
