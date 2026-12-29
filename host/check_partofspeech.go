package host

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	coretools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/terms"
)

// A word rule with a part of speech reports and never fails where the grammar check
// is on (core/check/partofspeech.go). The words of its findings are compared with the
// parse here, and a run states how many rules only report for this reason.

// comparesPartOfSpeech reports whether the part of speech of the word rules is
// compared. This does not depend on the plugin, so that a check has the same verdict
// with and without it.
func (g *grammarCheck) comparesPartOfSpeech() bool {
	return g != nil && writtenInEnglish(string(g.source))
}

// comparePartOfSpeech compares the findings of the word rules in each block with the
// parse, and leaves out a finding on a word with another part of speech. When the
// check does not run, every finding stays.
func (g *grammarCheck) comparePartOfSpeech(blocks []*model.Block, found [][]check.Finding, wording project.WordingDefaults, parsed fileParses) ([][]check.Finding, error) {
	unchecked := func(f check.Finding) bool { return f.Metadata[check.MetaPartOfSpeechUnchecked] != "" }
	if !g.comparesPartOfSpeech() || !slices.ContainsFunc(found, func(fs []check.Finding) bool { return slices.ContainsFunc(fs, unchecked) }) {
		return found, nil
	}
	out := slices.Clone(found)
	_, reason, err := g.run(grammarOptions(wording), func() error {
		return g.parseEach(blocks, func(i int, _ *check.GrammarText) bool { return slices.ContainsFunc(found[i], unchecked) }, parsed,
			func(i int, text *check.GrammarText, words []check.GrammarWord) {
				var kept []check.Finding
				for _, f := range found[i] {
					f.Metadata = maps.Clone(f.Metadata)
					if text.ComparePartOfSpeech(&f, words) {
						kept = append(kept, f)
					}
				}
				out[i] = kept
			})
	})
	if err != nil || reason != "" {
		return found, err
	}
	return out, nil
}

// ComparesPartOfSpeech reports whether the project of a command turns the grammar check on
// for its content. It is false outside a project.
func ComparesPartOfSpeech(cmd Command) bool {
	path, err := ResolveProjectPath(cmd)
	if err != nil || path == "" {
		return false
	}
	proj, err := project.LoadWithOptions(path, project.LoadOptions{SkipRequiresCheck: true})
	return err == nil && ReportsByPartOfSpeech(proj.Defaults.Wording, ResolveSourceLocale("", proj.Defaults.SourceLanguage))
}

// ReportsByPartOfSpeech reports whether a word rule with a part of speech only
// reports in the content of a project: its grammar check is on, and source is English.
func ReportsByPartOfSpeech(wording project.WordingDefaults, source string) bool {
	return grammarTurnedOn(wording) && writtenInEnglish(source)
}

// wordRuleFindings applies the word rules of checker to each block, and compares their
// part of speech.
func wordRuleFindings(ctx context.Context, checker *coretools.VoiceVocabCheckTool, grammar *grammarCheck, blocks []*model.Block, wording project.WordingDefaults) ([][]check.Finding, error) {
	found := make([][]check.Finding, len(blocks))
	for i, b := range blocks {
		var err error
		if found[i], err = runVoiceVocabOnBlock(ctx, checker, b); err != nil {
			return nil, err
		}
	}
	return grammar.comparePartOfSpeech(blocks, found, wording, fileParses{})
}

// countPartOfSpeech adds the word rules at a point that only report because of their
// part of speech.
func (g *grammarCheck) countPartOfSpeech(at atPoint) {
	add := func(rules []profile.TermRule) {
		for _, r := range rules {
			if check.WordRuleFails(r.Advisory, r.PartOfSpeech, false) && !check.WordRuleFails(r.Advisory, r.PartOfSpeech, true) &&
				!r.KeepsName() && strings.TrimSpace(r.Term) != "" {
				g.reportOnly[partjoin.NUL(strings.ToLower(r.Term), r.Replacement, r.PartOfSpeech)] = true
			}
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.reportOnly == nil {
		g.reportOnly, g.counted = map[string]bool{}, map[string]bool{}
	}
	for _, set := range at.wordRules() {
		if !set.Suggested {
			add(set.Rules)
		}
	}
	if store := fmt.Sprintf("%p", at.terms); at.terms != nil && !g.counted[store] {
		// A store that cannot be read is an error of the terms analyzer.
		if concepts, err := at.terms.Concepts(g.ctx); err == nil {
			add(terms.SourceWordRules(concepts, g.source))
			g.counted[store] = true
		}
	}
}

// partOfSpeechRules is what the report of a run states about these rules, or nil when
// there are none.
func (g *grammarCheck) partOfSpeechRules() *check.PartOfSpeechRules {
	if g == nil {
		return nil
	}
	checked := g.notRun() == ""
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.reportOnly) == 0 {
		return nil
	}
	return &check.PartOfSpeechRules{ReportOnly: len(g.reportOnly), Checked: checked}
}

// partOfSpeechAt records the word rules at a point that a run checks blocks at.
func (e *checkExecution) partOfSpeechAt(g *grammarCheck, at atPoint) {
	if e == nil || !g.comparesPartOfSpeech() {
		return
	}
	g.countPartOfSpeech(at)
	e.grammar = g
}

// partOfSpeech is what the gates of a run state about these rules. The gates read the
// same rules, and one without the voice has fewer, so the largest number applies.
func (o verifyOutput) partOfSpeech() *check.PartOfSpeechRules {
	var most *check.PartOfSpeechRules
	for _, gate := range o.Gates {
		if e := gate.Execution; e != nil && e.PartOfSpeech != nil && (most == nil || e.PartOfSpeech.ReportOnly > most.ReportOnly) {
			most = e.PartOfSpeech
		}
	}
	return most
}

// writePartOfSpeech writes one line about the word rules that only report because of
// their part of speech.
func writePartOfSpeech(w io.Writer, r *check.PartOfSpeechRules) {
	if r == nil {
		return
	}
	line := fmt.Sprintf("  %d word rules have a part of speech, so they report and never fail.", r.ReportOnly)
	if r.ReportOnly == 1 {
		line = "  1 word rule has a part of speech, so it reports and never fails."
	}
	if !r.Checked {
		line += " The part of speech was not checked, so each use is reported."
	}
	fmt.Fprintln(w, line)
}
