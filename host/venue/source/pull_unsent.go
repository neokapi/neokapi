package source

import (
	"context"
	"fmt"
	"slices"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/history"
	"github.com/neokapi/neokapi/core/icu"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/venue"
)

// A translation written in the project's files by hand, or by a tool the server
// knows nothing of, is on no server until somebody enters it there. A pull that
// brings another translation of the same text would lose it, so the pull leaves
// it in the file and says so.

// fileWording is the translation a file holds of a text, where the pull brings
// another one.
type fileWording struct {
	// op is the place of the operation that would replace it.
	op int
	// unit names the text as the server does, and block as this checkout does.
	unit, block string
	// rev is the revision of the translation.
	rev string
	// text is what it says, and sent what the pull brings.
	text, sent string
}

// fileWordingOf returns the translation into key that the file holds of b, and
// whether sent would put other words in its place. A file that holds the source
// where a translation goes holds none.
//
// A plural or select has several texts, and a file can hold one as the text of
// its message. The server can't be asked about either, so a pull writes over them.
func fileWordingOf(b *model.Block, key model.EditionKey, sent []model.Run) (fileWording, bool) {
	now, ok := b.TargetEdition(key.Locale)
	if !ok || !hasText(now.Runs) {
		return fileWording{}, false
	}
	text := model.RunsReadText(now.Runs)
	hash := venue.WordingHash(text)
	for _, other := range []string{"", model.RunsReadText(sent), model.RunsReadText(b.SourceRuns())} {
		if hash == venue.WordingHash(other) {
			return fileWording{}, false
		}
	}
	if model.HasStructuredRuns(now.Runs) || model.HasStructuredRuns(sent) || holdsPicker(text) {
		return fileWording{}, false
	}
	return fileWording{rev: model.EditionRevision(b, key), text: text, sent: model.RunsReadText(sent)}, true
}

// holdsWording reports whether the translation into key that the file holds of b
// has the words of sent.
func holdsWording(b *model.Block, key model.EditionKey, sent []model.Run) bool {
	now, ok := b.TargetEdition(key.Locale)
	return ok && hasText(now.Runs) && venue.WordingHash(model.RunsReadText(now.Runs)) == venue.WordingHash(model.RunsReadText(sent))
}

// holdsPicker reports whether text is a message with a plural or a select in it.
func holdsPicker(text string) bool {
	nodes, err := icu.Parse(text)
	return err == nil && icu.HasPicker(nodes)
}

// unsentRule returns why the file keeps each of the wordings that the server
// never had, by the operation that would replace it.
type unsentRule func(ctx context.Context, wordings []fileWording) (map[int]*gateHold, error)

// unsentHere returns the rule for the translations of itemName into locale, in
// file. The project's own history answers first: a wording that a pull wrote is
// the server's, and one that a run made here can be made again. The server
// answers for the rest, and one that cannot say leaves every pull as it was
// before there was a question.
//
// A pull that could not reach the server (offline) goes by what the last one
// that did has left in the files.
func (c *Connector) unsentHere(itemName, locale, file string, offline bool) unsentRule {
	return func(ctx context.Context, wordings []fileWording) (map[int]*gateHold, error) {
		if offline {
			return c.leftUnsent(locale, file, wordings), nil
		}
		wordings = c.unaccounted(ctx, itemName, locale, wordings)
		if len(wordings) == 0 {
			return nil, nil
		}
		asked := make([]venue.AskedWording, len(wordings))
		for i, w := range wordings {
			asked[i] = venue.AskedWording{Item: itemName, Unit: w.unit, Hash: venue.WordingHash(w.text)}
		}
		never, known, err := c.client.NeverHad(ctx, locale, asked)
		if err != nil {
			return nil, fmt.Errorf("read from the server which translations in %s it has had: %w", file, err)
		}
		if !known {
			return nil, nil
		}
		holds := map[int]*gateHold{}
		for i, w := range wordings {
			if never[i] {
				holds[w.op] = w.hold()
			}
		}
		return holds, nil
	}
}

// hold is why the file keeps w.
func (w fileWording) hold() *gateHold {
	return &gateHold{Rule: gateUnsent, Detail: fmt.Sprintf("the file has %s, which the server never had, and the server has %s",
		termtext.Quoted(w.text, holdQuoteLimit), termtext.Quoted(w.sent, holdQuoteLimit))}
}

// leftUnsent holds back the translations that the last pull held back for a
// wording in file the server never had.
func (c *Connector) leftUnsent(locale, file string, wordings []fileWording) map[int]*gateHold {
	left := map[string]bool{}
	for _, e := range c.cache.Unwritten[heldStream(c.stream)] {
		if e.Rule == gateUnsent && e.File == file && e.Language == locale {
			left[e.Key] = true
		}
	}
	holds := map[int]*gateHold{}
	for _, w := range wordings {
		if left[w.block] {
			holds[w.op] = w.hold()
		}
	}
	return holds
}

// unaccounted returns the wordings that the project's history does not show to
// be the server's or a run's. Without the history, that is all of them.
func (c *Connector) unaccounted(ctx context.Context, itemName, locale string, wordings []fileWording) []fileWording {
	db, err := c.app.ProjectDB(ctx, c.project.Root)
	if err != nil {
		return wordings
	}
	docs, err := c.app.DocumentIndex(ctx, c.project.Root)
	if err != nil {
		return wordings
	}
	hist, doc, edition := db.History(), docs.Key(itemName), variantText(model.EditionKey{Locale: model.LocaleID(locale)})
	return slices.DeleteFunc(slices.Clone(wordings), func(w fileWording) bool {
		row, found, err := hist.Wrote(ctx, doc, w.block, edition, w.rev)
		if err != nil || !found {
			return false
		}
		return row.Origin == history.OriginPull || venue.EditionWrite{Writer: row.Actor, Origin: row.Origin}.ByARun()
	})
}

// withoutHeld splits ops, and the match key of each, into what the pull sends
// and what holds has a reason against.
func withoutHeld(ops []change.Op, matches []string, holds map[int]*gateHold) ([]change.Op, []string, []refusedEdition) {
	if len(holds) == 0 {
		return ops, matches, nil
	}
	var sent []change.Op
	var sentMatches []string
	var held []refusedEdition
	for i, op := range ops {
		if hold := holds[i]; hold != nil {
			held = append(held, refusedEdition{match: matches[i], block: op.At.Block, hold: hold})
			continue
		}
		sent, sentMatches = append(sent, op), append(sentMatches, matches[i])
	}
	return sent, sentMatches, held
}
