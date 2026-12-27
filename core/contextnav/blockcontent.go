package contextnav

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/kbf"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/memory"
)

// ContentRunes caps each text a block's content carries: its source and each
// of its translations. A longer text is cut at the cap and marked truncated, so
// a block page never carries a whole document's worth of text in one answer.
const ContentRunes = 2000

// BlockContent is a block's text in each language it holds, for the block's
// own page. List items carry a shortened source (Item.Text); the block a page
// is about carries its source and every translation, each up to ContentRunes.
type BlockContent struct {
	// Source is the text the block was read in.
	Source ContentText `json:"source"`
	// Targets is each translation the block holds, ordered by edition key.
	Targets []ContentText `json:"targets"`
	// Cap is the most characters any one text carries (ContentRunes).
	Cap int `json:"cap"`
	// Markup names the markup the block's text is written in, for a page that
	// draws it formatted: "markdown" for a Markdown document, and for a value
	// in a data file (YAML, JSON, TOML) whose source text uses Markdown's
	// syntax. Empty for plain text.
	Markup string `json:"markup,omitempty"`
	// Unit is the block's structural key within its document, the key a
	// document preview marks the block with, so a page can open the document
	// at the block. Empty when the block has none.
	Unit string `json:"unit,omitempty"`
}

// ContentText is one edition of a block: its plain text, and its runs.
type ContentText struct {
	// Locale is the edition's language: the project's source language for the
	// source (empty when the venue does not know it), and the edition key
	// (`fr`, `fr;tone=formal`) for a translation.
	Locale string `json:"locale,omitempty"`
	Text   string `json:"text"`
	// Runs is the edition's content as runs, so a page can draw its
	// placeholders, paired codes and plural forms. Omitted when the text was
	// cut at the cap: the page then shows the cut text.
	Runs []model.Run `json:"runs,omitempty"`
	// Status is where the edition stands on its ladder (draft, translated,
	// established), when the block records it.
	Status string `json:"status,omitempty"`
	// Truncated is set when the text was cut at the cap.
	Truncated bool `json:"truncated,omitempty"`
}

// contentOf projects a block's editions into the text its page shows.
func contentOf(b *blockstore.Block, sourceLocale model.LocaleID) *BlockContent {
	src, _ := b.Edition(kbf.SourceEdition)
	out := &BlockContent{
		Source:  capText(string(sourceLocale), src),
		Targets: []ContentText{},
		Cap:     ContentRunes,
		Markup:  passage.MarkupOf(b.Properties.File, model.FlattenRuns(src.Runs)),
		Unit:    b.ID,
	}
	for _, key := range b.TargetKeys() {
		e, _ := b.Edition(key)
		out.Targets = append(out.Targets, capText(key, e))
	}
	return out
}

func capText(locale string, e kbf.Edition) ContentText {
	text, cut := capRunes(model.RunsDisplayText(e.Runs), ContentRunes)
	out := ContentText{Locale: locale, Text: text, Status: e.Status, Truncated: cut}
	if !cut && len(e.Runs) > 0 {
		out.Runs = e.Runs
	}
	return out
}

// capRunes cuts s to at most n characters.
func capRunes(s string, n int) (string, bool) {
	if utf8.RuneCountInString(s) <= n {
		return s, false
	}
	return string([]rune(s)[:n]), true
}

// versionLookahead is how many prior answers a version shelf reads beyond its
// page, to tell whether more exist.
const versionLookahead = 1

// previousVersions lists the answers the content memory recorded for the
// block's version chain, newest first, one item per translation the answer
// holds. The chain is keyed by the block's structural key (Block.ID), the key a
// decision names the block by. An answer whose source and translation are the
// ones the block holds now is the current answer, not a previous one, and is
// left out.
func (n *nav) previousVersions(ctx context.Context, b *blockstore.Block, off int) (Shelf, error) {
	shelf := Shelf{Relation: "previous_versions", Kind: KindVersion, Items: []Item{}}
	if n.src.Versions == nil && n.src.Recorded == nil {
		shelf.Note = capitalize(n.src.venue()) + " does not read previous versions here."
		return shelf, nil
	}
	if b.ID == "" {
		shelf.Note = "The block has no structural key, so it is in no version chain."
		return shelf, nil
	}
	want := off + n.limit + versionLookahead
	var versions []memory.Version
	var err error
	if n.src.Recorded != nil {
		versions, err = n.src.Recorded(ctx, b)
	} else {
		versions, err = n.src.Versions.Versions(ctx, memory.VersionQuery{Unit: b.ID, Limit: want}, "")
	}
	if err != nil {
		return shelf, fmt.Errorf("contextnav: previous versions of block %s: %w", b.Hash, err)
	}
	source := n.src.SourceLocale
	current := model.FlattenRuns(b.SourceRuns())
	targets := map[string]string{}
	for _, key := range b.TargetKeys() {
		e, _ := b.Edition(key)
		targets[key] = model.FlattenRuns(e.Runs)
	}
	all := []Item{}
	for _, v := range versions {
		e := v.Entry
		from := source
		if from == "" {
			from = e.HintSrcLang
		}
		prior := e.VariantText(from)
		for _, loc := range sortedVariants(e, source) {
			target := e.VariantText(loc)
			if target == "" || (prior == current && targets[string(loc)] == target) {
				continue
			}
			at := e.UpdatedAt
			it := Item{
				Ref:    Ref{Kind: KindVersion, ID: e.ID + "/" + string(loc)},
				Text:   snippetOf(model.RunsDisplayText(e.Variant(from)), ContentRunes),
				Target: snippetOf(model.RunsDisplayText(e.Variant(loc)), ContentRunes),
				Locale: string(loc),
				Point:  e.Point,
			}
			if !at.IsZero() {
				it.At = &at
			}
			all = append(all, it)
		}
	}
	shelf.Total, shelf.Offset, shelf.Items = len(all), off, page(all, off, n.limit)
	if len(versions) >= want {
		shelf.Floor = true
	}
	shelf.Note = "Approved translations the content memory holds for this block, newest first."
	return shelf, nil
}

// sortedVariants is an entry's languages other than the source, in order.
func sortedVariants(e memory.Entry, source model.LocaleID) []model.LocaleID {
	src := model.NormalizeLocale(source)
	if source == "" {
		src = model.NormalizeLocale(e.HintSrcLang)
	}
	out := make([]model.LocaleID, 0, len(e.Variants))
	for loc := range e.Variants {
		if loc != src {
			out = append(out, loc)
		}
	}
	slices.Sort(out)
	return out
}

// snippetOf collapses whitespace and caps the text at n characters.
func snippetOf(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	cut, truncated := capRunes(s, n)
	if truncated {
		return strings.TrimSpace(cut) + "…"
	}
	return cut
}

// BlockUnit names one block as a decision ledger records it: the file and the
// block's structural key.
type BlockUnit struct {
	Document string
	Unit     string
}

// BlockDecisionIndex is the optional capability of a DecisionIndex that reads
// the decisions held for several blocks in one bounded query: a page of them,
// the newest first, and how many there are in all.
type BlockDecisionIndex interface {
	DecisionsOnBlocks(ctx context.Context, blocks []BlockUnit, limit int) ([]Decision, int, error)
}

// decisionsOnConcept lists the decisions recorded on the blocks that use a
// concept most, the newest first. It reads the blocks of the concept's busiest
// uses (coUseSample of them), so the count is a floor when more blocks use it.
func (n *nav) decisionsOnConcept(ctx context.Context, keys []string, uses int) (Shelf, error) {
	shelf := Shelf{Relation: "decided", Kind: KindDecision, Items: []Item{}}
	if n.src.Decisions == nil {
		shelf.Note = capitalize(n.src.venue()) + " does not read its decision ledger here."
		return shelf, nil
	}
	cat := n.src.catalog()
	if cat == nil || len(keys) == 0 {
		return shelf, nil
	}
	rows, _, err := cat.ListBlocks(ctx, blockstore.ListQuery{Hashes: keys, Limit: len(keys)})
	if err != nil {
		return shelf, err
	}
	units := make([]BlockUnit, 0, len(rows))
	for _, r := range rows {
		if unit := r.UnitOf(); r.Block.Properties.File != "" && unit != "" {
			units = append(units, BlockUnit{Document: r.Block.Properties.File, Unit: unit})
		}
	}
	var ds []Decision
	total := 0
	if bi, ok := n.src.Decisions.(BlockDecisionIndex); ok {
		ds, total, err = bi.DecisionsOnBlocks(ctx, units, n.limit)
		if err != nil {
			return shelf, fmt.Errorf("contextnav: decisions on the blocks using a term: %w", err)
		}
	} else {
		for _, u := range units {
			on, err := n.src.Decisions.DecisionsOn(ctx, u.Document, u.Unit)
			if err != nil {
				return shelf, fmt.Errorf("contextnav: decisions on the blocks using a term: %w", err)
			}
			ds = append(ds, on...)
		}
		sortDecisionsNewest(ds)
		total = len(ds)
		ds = page(ds, 0, n.limit)
	}
	for _, d := range ds {
		shelf.Items = append(shelf.Items, decisionItem(d))
	}
	shelf.Total = total
	shelf.Note = "Decisions on the blocks that use it, the newest first."
	if uses > len(keys) {
		shelf.Floor = true
		shelf.Note = fmt.Sprintf("Decisions on the %d blocks that use it most, of %d, the newest first.", len(keys), uses)
	}
	return shelf, nil
}

// sortDecisionsNewest orders decisions the newest first, then by id, so both
// venues page them alike.
func sortDecisionsNewest(ds []Decision) {
	slices.SortStableFunc(ds, func(a, b Decision) int {
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		return strings.Compare(DecisionRefID(a.Document, a.Unit, a.Variant), DecisionRefID(b.Document, b.Unit, b.Variant))
	})
}
