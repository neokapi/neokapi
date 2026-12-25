package host

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/check"
	coreedit "github.com/neokapi/neokapi/core/edit"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/rootpath"
)

// The wrong-link check finds a translation whose link leads where the same words
// in another place lead: the translation of "Read the guide" on one page, used
// again on a page that has another guide. It reports and never fails, because an
// address can be right for a reason no check knows.

// analyzerLinks is the analyzer id of the wrong-link check, familyLinks its
// family and categoryWrongAddress its only category.
const (
	analyzerLinks        = "links.target"
	familyLinks          = "links"
	categoryWrongAddress = "wrong-address"
)

// linkedBlock is a source text with links or pictures, and where it stands.
type linkedBlock struct {
	Block string `json:"block,omitempty"`
	// Source is the text's content hash, by which the project's store finds it.
	Source string `json:"source"`
	coreedit.Linked
}

// linkedBlocks lists the texts among blocks that have links or pictures.
func linkedBlocks(blocks []*model.Block) []linkedBlock {
	var out []linkedBlock
	for _, b := range blocks {
		if b == nil || !b.Translatable {
			continue
		}
		if l, ok := coreedit.LinkedText(b.SourceRuns()); ok {
			out = append(out, linkedBlock{Block: blockKey(b), Source: model.ComputeContentHash(b.SourceText()), Linked: l})
		}
	}
	return out
}

// otherText is a source text and the file it stands in.
type otherText struct {
	file string
	linkedBlock
}

// linkCheck is the wrong-link check of one run. It is told each source file and
// each translation the run reads, and settle compares them once all are read: a
// text that explains an address can stand in a file that is read later. Where no
// file of the run explains one, the texts the project's store holds may.
//
// It is not safe for concurrent use.
type linkCheck struct {
	// root is the project directory, empty outside a project.
	root         string
	texts        map[string][]otherText
	read         map[string]bool
	translations []*linkedTranslation
}

func newLinkCheck(root string) *linkCheck {
	return &linkCheck{root: root, texts: map[string][]otherText{}, read: map[string]bool{}}
}

// linkedTranslation is one translation of one file, as far as its links go. file
// is its source, and shown is the path the run reports it under.
type linkedTranslation struct {
	file     string
	shown    string
	compared int
	took     time.Duration
	doubts   []linkDoubt
	report   func(b *model.Block, f check.Finding)
}

// linkDoubt is a translated text that holds an address its source does not.
type linkDoubt struct {
	block  *model.Block
	source linkedBlock
	answer []coreedit.CodeAddress
	locale model.LocaleID
}

// name is how a file is called in a finding, and how the project's store calls
// it: by its path in the project.
func (l *linkCheck) name(file string) string {
	if l.root != "" {
		if rel, ok := projectRelPath(l.root, file); ok {
			return rel
		}
	}
	return DisplayName(file)
}

// source adds the source texts of a file the run read. A file that is read for
// several languages is added once.
func (l *linkCheck) source(file string, texts []linkedBlock) {
	name := l.name(file)
	if l.read[name] {
		return
	}
	l.read[name] = true
	for _, t := range texts {
		l.texts[t.Words] = append(l.texts[t.Words], otherText{file: name, linkedBlock: t})
	}
}

// translation compares the links of blocks, the texts of file with their
// translation in loc, and keeps the ones to settle. shown is the path the run
// reports the translation under. report is called for each finding, in the order
// of the blocks.
func (l *linkCheck) translation(file, shown string, loc model.LocaleID, blocks []*model.Block, report func(b *model.Block, f check.Finding)) {
	start := time.Now()
	t := &linkedTranslation{file: file, shown: shown, report: report}
	for _, b := range blocks {
		if b == nil || !b.Translatable || !b.HasTarget(loc) {
			continue
		}
		own, answer, ok := coreedit.AddressesIn(b.SourceRuns(), b.TargetRuns(loc))
		if len(own) > 0 {
			t.compared++
		}
		if !ok || sameAddresses(own, answer) {
			continue
		}
		linked, ok := coreedit.LinkedText(b.SourceRuns())
		if !ok {
			continue
		}
		t.doubts = append(t.doubts, linkDoubt{
			block: b, answer: answer, locale: loc,
			source: linkedBlock{Block: blockKey(b), Source: model.ComputeContentHash(b.SourceText()), Linked: linked},
		})
	}
	t.took = time.Since(start)
	l.translations = append(l.translations, t)
}

// sameAddresses reports whether a translation has the addresses of its source,
// in whatever order its sentence puts them.
func sameAddresses(source, answer []coreedit.CodeAddress) bool {
	addresses := func(from []coreedit.CodeAddress) []string {
		out := make([]string, len(from))
		for i, a := range from {
			out[i] = a.Address
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(addresses(source), addresses(answer))
}

// settle reports the findings, and records the check on execution for each
// translation the run read.
func (l *linkCheck) settle(ctx context.Context, a *App, execution *checkExecution) error {
	stored, err := l.stored(ctx, a)
	if err != nil {
		return err
	}
	for _, t := range l.translations {
		if t.compared == 0 {
			execution.skipped(analyzerLinks, t.shown, "No translated text in this file has a link or a picture.")
			continue
		}
		start, found := time.Now().Add(-t.took), 0
		for _, d := range t.doubts {
			other, ok := d.explainedBy(l.texts[d.source.Words], l.name(t.file))
			if !ok {
				other, ok = d.explainedBy(stored[d.source.Words], l.name(t.file))
			}
			if !ok {
				continue
			}
			for _, f := range d.findings(other, l.name(t.file)) {
				t.report(d.block, f)
				found++
			}
		}
		if err := execution.probed(analyzerLinks, t.shown, found, start, true, probeLinks); err != nil {
			return fmt.Errorf("link check %s: %w", DisplayName(t.shown), err)
		}
	}
	return nil
}

// stored reads from the project's store the texts that could explain a doubt no
// text of the run explains. It opens no store that does not exist. It leaves out
// the files the run read, whose texts it knows as they are now, and the files
// that are gone.
func (l *linkCheck) stored(ctx context.Context, a *App) (map[string][]otherText, error) {
	if l.root == "" {
		return nil, nil
	}
	var hashes []string
	for _, t := range l.translations {
		for _, d := range t.doubts {
			if _, ok := d.explainedBy(l.texts[d.source.Words], ""); !ok {
				hashes = append(hashes, d.source.Source)
			}
		}
	}
	if len(hashes) == 0 {
		return nil, nil
	}
	db := a.existingProjectDB(ctx, l.root)
	if db == nil {
		return nil, nil
	}
	finder, ok := db.BlocksAutocommit().(blockstore.SourceFinder)
	if !ok {
		return nil, nil
	}
	slices.Sort(hashes)
	left := map[string]bool{}
	for file := range l.read {
		left[file] = true
	}
	out := map[string][]otherText{}
	err := finder.BlocksWithSource(ctx, slices.Compact(hashes), func(b blockstore.Listed) error {
		file := b.Block.Properties.File
		if _, asked := left[file]; !asked {
			_, err := rootpath.Stat(l.root, filepath.Join(l.root, filepath.FromSlash(file)))
			left[file] = err != nil
		}
		if left[file] {
			return nil
		}
		if linked, ok := coreedit.LinkedText(b.Block.SourceRuns()); ok {
			t := linkedBlock{Block: b.UnitOf(), Linked: linked}
			out[linked.Words] = append(out[linked.Words], otherText{file: file, linkedBlock: t})
		}
		return nil
	})
	if err != nil && !errors.Is(err, blockstore.ErrClosed) {
		return nil, fmt.Errorf("read the texts of the project: %w", err)
	}
	return out, nil
}

// explainedBy finds the text among others whose addresses the translation holds,
// one of the same file first.
func (d linkDoubt) explainedBy(others []otherText, file string) (otherText, bool) {
	var found *otherText
	for i, o := range others {
		if !slices.Equal(o.Addresses, d.answer) {
			continue
		}
		if o.file == file {
			return o, true
		}
		if found == nil {
			found = &others[i]
		}
	}
	if found == nil {
		return otherText{}, false
	}
	return *found, true
}

// findings is a finding for each link of the translation that leads where the
// link of other does. file is the file of the translation's source.
func (d linkDoubt) findings(other otherText, file string) []check.Finding {
	where := "in " + other.file
	if other.file == file {
		where = "elsewhere in this file"
	}
	var out []check.Finding
	for i, own := range d.source.Addresses {
		is := d.answer[i]
		if is.Address == own.Address {
			continue
		}
		message := fmt.Sprintf("Translation (%s) links to %s, the address of the same words %s. The original links to %s", d.locale, is.Address, where, own.Address)
		if own.Picture {
			message = fmt.Sprintf("Translation (%s) shows the picture %s, which stands beside the same words %s. The original shows %s", d.locale, is.Address, where, own.Address)
		}
		out = append(out, check.Finding{
			Category: categoryWrongAddress, Message: message, Suggestion: own.Address, OriginalText: is.Address,
			Metadata: map[string]string{"address": own.Address, "code": own.Code, "other_file": other.file, "other_block": other.Block},
		})
	}
	return out
}

// linkDiagnostics turns each finding on the links of file's translation into a
// diagnostic for add, at the point its block sits at.
func linkDiagnostics(file string, opts checkRunOptions, add func(check.Diagnostic)) func(*model.Block, check.Finding) {
	return func(b *model.Block, f check.Finding) {
		d := []check.Diagnostic{check.DiagnosticFrom(f, familyLinks, check.Location{File: DisplayName(file), Block: blockKey(b)})}
		opts.stampPoints(d, []*model.Block{b})
		add(d[0])
	}
}

// probeLinks gives the check a translation that holds the link of another text.
func probeLinks() (check.CanaryOutcome, error) {
	link := func(to string) []model.Run {
		return []model.Run{
			model.PcOpenR(model.PcOpenRun{ID: "1", Type: "link:hyperlink", Attrs: map[string]string{model.AttrHref: to}}),
			model.TextR("guide"),
			model.PcCloseR(model.PcCloseRun{ID: "1", Type: "link:hyperlink"}),
		}
	}
	text := func(to string) *model.Block {
		b := check.CanaryBlock("guide")
		b.SetSourceRuns(link(to))
		return b
	}
	const loc = model.LocaleID("qps")
	block := text("https://example.com/one")
	block.SetTargetRuns(loc, link("https://example.com/two"))
	return check.Probe([]check.Canary{{Name: "a translation with the link of another text", Block: block, Expect: categoryWrongAddress}}, "",
		func(b *model.Block) ([]check.Finding, error) {
			l := newLinkCheck("")
			l.source("other", linkedBlocks([]*model.Block{text("https://example.com/two")}))
			var found []check.Finding
			l.translation("this", "this", loc, []*model.Block{b}, func(_ *model.Block, f check.Finding) { found = append(found, f) })
			return found, l.settle(context.Background(), nil, nil)
		})
}
