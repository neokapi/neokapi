package source

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/neokapi/neokapi/core/convergence"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/venue"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// The scan reads the source files, and most formats keep each language in a
// file of its own. So a push also sends the translations those files hold, for
// the texts the venue says it has none of (venue.TreeItem.Lacks). Without them
// the venue would draft a translation the project already has, and the next pull
// would write the draft over it. What the venue has goes again only as somebody's
// correction in the file (corrections).

// translatedFiles finds the project's translated files, before the push asks
// the venue what it lacks. A preview has none, since it pushes content alone.
func (c *Connector) translatedFiles(ctx context.Context) (*host.FileTranslations, error) {
	if c.app == nil || c.client == nil || c.preview {
		return nil, nil
	}
	files, err := c.app.FileTranslations(ctx, &c.project.Recipe.KapiProject, c.project.RecipePath(), c.project.Root)
	if err != nil {
		return nil, fmt.Errorf("find the project's translated files: %w", err)
	}
	return files, nil
}

// languagesHeld are the languages the scanned documents have translated files
// in.
func languagesHeld(files *host.FileTranslations, blockMap map[string][]*model.Block) []string {
	if files == nil {
		return nil
	}
	held := map[string]bool{}
	for item := range blockMap {
		for _, l := range files.Languages(item) {
			held[string(l)] = true
		}
	}
	return slices.Sorted(maps.Keys(held))
}

// carriedTranslations is what a push does about the translations the project's
// files hold and the venue lacks, and about those that somebody corrected.
type carriedTranslations struct {
	send   []venue.FileTranslation
	report venueconn.PushedTranslations
	// read holds the digest of each file that was read for corrections, by path.
	read map[string]string
}

// fileTranslations reads the translations the venue lacks out of the project's
// files, and the corrections in the files that changed (force: in all of them).
// blockMap holds the scanned texts under the keys the venue files them
// by, and local the key of each in the checkout's records. It sends nothing to
// a venue that did not say what it lacks in a language, and counts apart the
// translations into a language the member may not write.
func (c *Connector) fileTranslations(ctx context.Context, files *host.FileTranslations, tree *apiclient.TreeResponse, blockMap map[string][]*model.Block, local map[*model.Block]string, force bool) (carriedTranslations, error) {
	out := carriedTranslations{
		report: venueconn.PushedTranslations{Sent: map[string]int{}, Refused: map[string]int{}}, read: map[string]string{},
	}
	if files == nil || tree == nil || len(tree.Languages) == 0 {
		return out, nil
	}
	lacking := tree.Tree().Lacking()
	var left host.FileTranslationsLeft
	corrected := map[model.LocaleID][]correction{}
	for _, item := range slices.Sorted(maps.Keys(blockMap)) {
		languages := files.Languages(item)
		if len(languages) == 0 {
			continue
		}
		languages = slices.DeleteFunc(languages, func(l model.LocaleID) bool { return !slices.Contains(tree.Languages, string(l)) })
		changed := c.changedFiles(files, item, languages, force, out.read)
		asked := map[model.LocaleID]map[string]bool{}
		texts := make(map[string]*model.Block, len(blockMap[item]))
		for _, b := range blockMap[item] {
			if !b.AsksForTranslation() {
				continue
			}
			texts[local[b]] = b
			for _, l := range languages {
				lacks := lacking(item, convergence.BlockKey(b), string(l))
				if !lacks && !changed[l] {
					continue
				}
				if asked[l] == nil {
					asked[l] = map[string]bool{}
				}
				asked[l][local[b]] = lacks
			}
		}
		if len(asked) == 0 {
			continue
		}
		found, err := files.Read(ctx, item, asked, &left)
		if err != nil {
			return out, fmt.Errorf("read the translations of %s: %w", item, err)
		}
		for _, t := range found {
			language, b := string(t.Locale), texts[t.Unit]
			switch {
			case !asked[t.Locale][t.Unit]:
				corrected[t.Locale] = append(corrected[t.Locale], correction{item: item, text: b, local: t.Unit, found: t})
			case slices.Contains(tree.RefusedLanguages, language):
				out.report.Refused[language]++
			default:
				out.send = append(out.send, c.fileTranslation(item, b, t))
				out.report.Sent[language]++
			}
		}
	}
	for _, l := range slices.Sorted(maps.Keys(corrected)) {
		found, known, err := c.corrections(ctx, l, corrected[l])
		switch language := string(l); {
		case err != nil:
			return out, err
		case !known:
			for _, f := range corrected[l] {
				delete(out.read, f.found.Path) // the next push reads it again
			}
		case len(found) > 0 && slices.Contains(tree.RefusedLanguages, language):
			out.report.Refused[language] += len(found)
		case len(found) > 0:
			out.send = append(out.send, found...)
			if out.report.Corrected == nil {
				out.report.Corrected = map[string]int{}
			}
			out.report.Corrected[language] = len(found)
		}
	}
	slices.Sort(left.Unreadable)
	out.report.UnpairedFiles, out.report.UnreadableFiles = left.Unpaired, slices.Compact(left.Unreadable)
	if n := len(out.send); n > 0 {
		slog.DebugContext(ctx, "the push includes translations the server lacks", "stream", c.stream, "translations", n)
	}
	return out, nil
}

// fileTranslation is t, the translation of b in a file, as a push sends it. b has
// its original as it is now, and t can be of an earlier one.
func (c *Connector) fileTranslation(item string, b *model.Block, t host.FileTranslation) venue.FileTranslation {
	source := c.sourceLanguage()
	basis := venue.SourceRevision(b, source)
	if was := t.Outdated; was != nil {
		if earlier := venue.Basis(b, source, was.Basis); earlier != "" && earlier != basis {
			basis = earlier
		} else if was.ContentHash != "" {
			basis = venue.EarlierSource(was.ContentHash)
		}
	}
	t.Edition.Derived = &model.Derivation{From: model.Variant(source), Rev: basis}
	return venue.FileTranslation{Item: item, Unit: convergence.BlockKey(b), Key: model.Variant(t.Locale), Edition: t.Edition}
}

// sent names the translations the push carries, each by its document, its text
// and its language, as decisions and writes name them.
func (t carriedTranslations) sent() map[[3]string]bool {
	out := make(map[[3]string]bool, len(t.send))
	for _, s := range t.send {
		variant, err := s.Key.MarshalText()
		if err != nil {
			continue
		}
		out[[3]string{s.Item, s.Unit, string(variant)}] = true
	}
	return out
}

// stampOrigins says of each sent translation how it was made, where the
// checkout's record knows (made, by the names sent gives them). The draft of a
// model arrives as one and nobody takes it for a translation a person wrote. A
// file that states the origin or the status of a translation itself is right.
func (t carriedTranslations) stampOrigins(made map[[3]string]model.Origin) {
	for i := range t.send {
		s := &t.send[i]
		variant, err := s.Key.MarshalText()
		if err != nil {
			continue
		}
		origin, known := made[[3]string{s.Item, s.Unit, string(variant)}]
		if !known || s.Edition.Origin != (model.Origin{}) {
			continue
		}
		s.Edition.Origin = origin
		switch origin.Kind {
		case model.OriginAI, model.OriginMT, model.OriginLLMRefined:
			if s.Edition.Status == "" {
				s.Edition.Status = model.Status(model.TargetStatusDraft)
			}
		}
	}
}

// stampWriters marks each correction as written by an agent, where the writes of
// the checkout show one, else by a person. The venue then keeps it from a
// run when its original changes.
func (t carriedTranslations) stampWriters(writes []venue.EditionWrite) {
	agents := map[[3]string]bool{}
	for _, w := range writes {
		if w.Writer == venue.WriterAgent && w.ByHand() {
			agents[[3]string{w.ItemName, w.Unit, w.Variant}] = true
		}
	}
	for i := range t.send {
		s := &t.send[i]
		if !s.Corrects || s.Edition.Origin.Kind == model.OriginHuman || s.Edition.Origin.Kind == model.OriginAgent {
			continue
		}
		s.Edition.Origin = model.Origin{Kind: model.OriginHuman}
		if agents[[3]string{s.Item, s.Unit, variantText(s.Key)}] {
			s.Edition.Origin.Kind = model.OriginAgent
		}
	}
}

// decided reports whether the record decides about one of the sent
// translations. A venue drops a decision about a translation it does not have,
// so the decision goes along with the translation, also when it went before.
func decided(sent map[[3]string]bool, decisions []venue.UnitDecision) bool {
	return len(sent) > 0 && slices.ContainsFunc(decisions, func(d venue.UnitDecision) bool {
		return sent[[3]string{d.ItemName, d.Unit, d.Variant}]
	})
}

// settled is the report once the venue answered: what it took and refused, or
// what the push carried while it has not said.
func (t carriedTranslations) settled(answer *venue.PushTranslations) *venueconn.PushedTranslations {
	r := t.report
	if answer != nil {
		r.Sent, r.Corrected, r.Kept = answer.Taken, answer.Corrected, answer.Kept
		refused := maps.Clone(r.Refused)
		for language, n := range answer.Refused {
			refused[language] += n
		}
		r.Refused = refused
	}
	if r.Empty() {
		return nil
	}
	return &r
}
