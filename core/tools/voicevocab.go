package tools

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/terms"
)

// VoiceVocabConfig holds configuration for the voice vocabulary check tool.
type VoiceVocabConfig struct {
	Profile *coreprofile.VoiceProfile `schema:"description=Voice profile whose pattern rules the check applies"`
}

func (c *VoiceVocabConfig) ToolName() string { return "voice-vocab-check" }
func (c *VoiceVocabConfig) Reset()           {}
func (c *VoiceVocabConfig) Validate() error  { return nil }

// VoiceVocabCheckTool is the deterministic check of word rules and a voice's
// patterns: the terms store's forbidden, competitor and retired terms, the
// word rules a caller holds (a starter pack's terms, the rules established
// across the workspace), and the voice's prohibited patterns. It runs before
// the model-based voice-check.
type VoiceVocabCheckTool struct {
	tool.BaseTool
	profile     *coreprofile.VoiceProfile
	terminology terms.Terminology           // optional: the project's terms store
	resolver    coreprofile.ProfileResolver // optional: lazy profile resolution
	rc          coreprofile.ResolveContext  // context for resolver
	resolved    bool                        // true after first resolution attempt
	// sourceLocale is the language the terms lookup asks in when a block carries
	// no locale of its own. Most readers stamp the locale on the document layer
	// rather than on every block, so without it a caller with a terms store bound
	// would look its vocabulary up in the empty language and match nothing.
	sourceLocale model.LocaleID
	// extra are rule sets from outside the terms store: the workspace-wide
	// rules a person widened, and the candidates a project has accumulated and
	// not yet decided on (core/contextop). They go through the same matcher as
	// everything else, so one pass covers the lot.
	extra []coreprofile.TermRuleSet
	// partOfSpeech is set where the grammar check is on (ByPartOfSpeech).
	partOfSpeech bool
}

// ByPartOfSpeech sets whether the grammar check is on for the content, and returns
// the tool so a caller can chain it onto the constructor. Where it is on, a rule with
// a part of speech reports and never fails, and its findings are marked for the
// comparison with the parse (check.ReportByPartOfSpeech).
func (t *VoiceVocabCheckTool) ByPartOfSpeech(on bool) *VoiceVocabCheckTool {
	t.partOfSpeech = on
	return t
}

// Holding adds rule sets the caller resolved elsewhere to what this tool checks
// against, and returns the tool so a caller can chain it onto the constructor.
//
// It is how a project's context operations reach the gate: a set marked
// Suggested reports its hits and fails nothing, and an unmarked set behaves
// like any other declared rule.
func (t *VoiceVocabCheckTool) Holding(sets ...coreprofile.TermRuleSet) *VoiceVocabCheckTool {
	for _, set := range sets {
		if len(set.Rules) > 0 {
			t.extra = append(t.extra, set)
		}
	}
	return t
}

// InSourceLocale sets the language of blocks that carry no locale, and returns
// the tool so a caller can chain it onto the constructor. The vocabulary lookup
// asks in it, and words in another one have the patterns the profile sets for
// their language. A block that does carry a locale always wins.
func (t *VoiceVocabCheckTool) InSourceLocale(loc model.LocaleID) *VoiceVocabCheckTool {
	t.sourceLocale = loc
	return t
}

// NewVoiceVocabCheckTool creates the word-rule and pattern check. profile
// supplies the patterns and the word rules its voice file carries; tb the
// terms store. Either may be nil.
func NewVoiceVocabCheckTool(profile *coreprofile.VoiceProfile, tb terms.Terminology) *VoiceVocabCheckTool {
	t := &VoiceVocabCheckTool{
		profile:     profile,
		terminology: tb,
	}
	t.ToolName = "voice-vocab-check"
	t.ToolDescription = "Checks text against word rules (forbidden, competitor and retired terms) and a voice's prohibited patterns"
	t.Cfg = &VoiceVocabConfig{Profile: profile}
	t.Annotate = t.annotateBlock
	return t
}

// NewVoiceVocabCheckToolWithResolver creates the word-rule and pattern check that
// lazily resolves its profile from the organizational context hierarchy.
func NewVoiceVocabCheckToolWithResolver(resolver coreprofile.ProfileResolver, rc coreprofile.ResolveContext, tb terms.Terminology) *VoiceVocabCheckTool {
	t := &VoiceVocabCheckTool{
		terminology: tb,
		resolver:    resolver,
		rc:          rc,
	}
	t.ToolName = "voice-vocab-check"
	t.ToolDescription = "Checks text against word rules (forbidden, competitor and retired terms) and a voice's prohibited patterns"
	t.Cfg = &VoiceVocabConfig{}
	t.Annotate = t.annotateBlock
	return t
}

func (t *VoiceVocabCheckTool) resolveOnce(ctx context.Context) {
	if t.resolved || t.resolver == nil {
		return
	}
	t.resolved = true
	profile, err := t.resolver.ResolveProfile(ctx, t.rc)
	if err == nil && profile != nil {
		t.profile = profile
	}
}

func (t *VoiceVocabCheckTool) annotateBlock(v tool.BlockView) error {
	t.resolveOnce(v.Context())

	sourceText := v.SourceText()
	if strings.TrimSpace(sourceText) == "" {
		return nil
	}

	sourceRuns := v.SourceRuns()

	// The profile's prohibited style patterns, which are the profile's own and
	// nothing else declares.
	findings := coreprofile.PatternFindings(t.profile, sourceText, sourceRuns)

	lookupIn := v.SourceLocale()
	if lookupIn == "" {
		lookupIn = t.sourceLocale
	}
	// The words a reader marked as another language have the patterns the
	// profile sets for that language.
	if marked := v.OverlaySpans(model.OverlayLanguage); len(marked) > 0 && lookupIn != "" {
		findings = append(findings, coreprofile.SpanPatternFindings(t.profile, sourceRuns, model.SpanFactsFrom(sourceRuns, marked, nil), lookupIn)...)
	}

	// Every declared term, from the terms store and from the rule sets held
	// beside it, located in one pass. They are the same kind of statement about
	// the same words, and a gate that asked them separately would be two gates
	// that can disagree.
	occurrences, err := terms.Locate(v.Context(), terms.LocateRequest{
		Text:     sourceText,
		Runs:     sourceRuns,
		RuleSets: append(coreprofile.CarriedRuleSets(t.profile), t.extra...),
		Store:    t.terminology,
		Locale:   lookupIn,
	})
	if err != nil {
		return err
	}
	used := violations(occurrences)
	words := findingsFor(used, sourceText, sourceRuns)
	if t.partOfSpeech {
		for i, occ := range used {
			if pos := check.ComparedPartOfSpeech(occ.PartOfSpeech); pos != "" {
				check.ReportByPartOfSpeech(&words[i], pos)
			}
		}
	}
	findings = append(findings, words...)

	if len(findings) > 0 {
		// Add the voice annotation (which carries the findings + score).
		score := coreprofile.CalculateScore(findings)
		profileID := ""
		if t.profile != nil {
			profileID = t.profile.ID
		}
		v.Annotate("voice", &coreprofile.VoiceAnnotation{
			ProfileID: profileID,
			Score:     score.Overall,
			Findings:  findings,
		})
	}

	return nil
}

// Canaries returns the known-bad inputs this checker must flag under its
// configuration: the first term of the word rules the profile's file carries,
// text the first checkable prohibited pattern matches, text the first applicable
// constraint pattern matches, and a term the bound terms store forbids, retires
// or names as a competitor's in the lookup language.
//
// Each is kept only when the profile's own matcher, or the store lookup, flags it
// without this tool, so a canary is known to be bad before the tool sees it. With
// none, uncheckable says the configuration gives the checker nothing to catch.
func (t *VoiceVocabCheckTool) Canaries(ctx context.Context) (canaries []check.Canary, uncheckable string, err error) {
	t.resolveOnce(ctx)
	if p := t.profile; p != nil {
		add := func(name string, texts ...string) bool {
			for _, text := range texts {
				if text == "" {
					continue
				}
				if block := check.CanaryBlock(text); len(coreprofile.Findings(p, text, block.SourceRuns())) > 0 {
					canaries = append(canaries, check.Canary{Name: name, Block: block})
					return true
				}
			}
			return false
		}
		for _, set := range coreprofile.CarriedRuleSets(p) {
			for _, rule := range set.Rules {
				term := strings.TrimSpace(rule.Term)
				if term != "" && add(fmt.Sprintf("%s term %q", set.Kind, term), term, "`"+term+"`") {
					break
				}
			}
		}
		for _, pat := range p.Style.ProhibitedPatterns {
			// A pattern whose not_after excludes the start of a text, or the
			// inside of a code span, is still caught after a word of prose.
			if text, ok := matchingText(pat.Regex); ok && add(fmt.Sprintf("prohibited pattern %q", pat.Regex), text, "`"+text+"`", "Canary "+text) {
				break
			}
		}
		if canary, ok := t.localePatternCanary(p); ok {
			canaries = append(canaries, canary)
		}
		for _, r := range coreprofile.ConstraintResolutions(p) {
			if r.Status != "applicable" || r.Constraint.Kind != coreprofile.ConstraintProhibitedPattern {
				continue
			}
			if text, ok := matchingText(r.Constraint.Regex); ok && add("constraint "+r.Constraint.ID, text) {
				break
			}
		}
	}
	// A rule set the caller is holding is a declared rule like any other, so it
	// owes the same proof: a term it names, confirmed to match through the
	// shared matcher before the tool sees it.
	for _, set := range t.extra {
		found := false
		for _, rule := range set.Rules {
			term := strings.TrimSpace(rule.Term)
			if term == "" {
				continue
			}
			for _, text := range []string{term, "`" + term + "`"} {
				block := check.CanaryBlock(text)
				if len(coreprofile.MatchTermRulesInRuns([]coreprofile.TermRuleSet{set}, text, block.SourceRuns())) > 0 {
					canaries = append(canaries, check.Canary{
						Name:  fmt.Sprintf("%s term %q", set.Kind, term),
						Block: block,
					})
					found = true
					break
				}
			}
			if found {
				break
			}
		}
	}
	if t.terminology != nil {
		canary, err := t.storeCanary(ctx)
		if err != nil {
			return nil, "", err
		}
		if canary != nil {
			canaries = append(canaries, *canary)
		}
	}
	if len(canaries) == 0 {
		return nil, "no forbidden, competitor or retired term and no prohibited pattern is declared for this content", nil
	}
	return canaries, "", nil
}

// localePatternCanary is text the first checkable pattern matches that the
// profile sets for another language than the source's, marked as that language.
func (t *VoiceVocabCheckTool) localePatternCanary(p *coreprofile.VoiceProfile) (check.Canary, bool) {
	if t.sourceLocale == "" {
		return check.Canary{}, false
	}
	for _, loc := range slices.Sorted(maps.Keys(p.Locales)) {
		for _, pat := range p.LocalePatterns(loc) {
			text, ok := matchingText(pat.Regex)
			if !ok {
				continue
			}
			block := check.CanaryBlock(text)
			runs := block.SourceRuns()
			block.MarkSpanLanguage(model.RangeAnchorForBytes(runs, 0, len(text)), string(loc))
			if len(coreprofile.SpanPatternFindings(p, runs, block.SpanFacts(), t.sourceLocale)) > 0 {
				return check.Canary{Name: fmt.Sprintf("prohibited pattern %q in %s", pat.Regex, loc), Block: block}, true
			}
		}
	}
	return check.Canary{}, false
}

// TranslationPatternCanaries is the known-bad translation for the patterns p
// sets for lang: text the first checkable one matches, as the source text of a
// block. uncheckable is why there is none.
func TranslationPatternCanaries(p *coreprofile.VoiceProfile, lang model.LocaleID) (canaries []check.Canary, uncheckable string) {
	for _, pat := range p.LocalePatterns(lang) {
		text, ok := matchingText(pat.Regex)
		if !ok {
			continue
		}
		block := check.CanaryBlock(text)
		if len(coreprofile.TranslationPatternFindings(p, block.SourceRuns(), lang)) > 0 {
			return []check.Canary{{Name: fmt.Sprintf("prohibited pattern %q in %s", pat.Regex, lang), Block: block}}, ""
		}
	}
	return nil, "the voice sets no checkable pattern for the language of the translation"
}

// RequiredPatternCanaries is the known-bad document text for a profile's
// required patterns: text the first checkable one does not match, confirmed by
// the profile's document-scope matcher. With no required pattern there is
// nothing to catch, and uncheckable says so.
func RequiredPatternCanaries(p *coreprofile.VoiceProfile) ([]check.Canary, string) {
	if p == nil {
		return nil, "no voice profile is bound"
	}
	for _, pat := range p.Style.RequiredPatterns {
		re, err := regexp.Compile(strings.TrimSpace(pat.Regex))
		if err != nil {
			continue
		}
		if text, ok := check.TextNotMatching(re); ok && len(coreprofile.DocumentFindings(p, text)) > 0 {
			return []check.Canary{{Name: fmt.Sprintf("required pattern %q", pat.Regex), Block: check.CanaryBlock(text)}}, ""
		}
	}
	return nil, "the voice profile declares no checkable required pattern"
}

// storeCanary is the first term the bound store forbids, retires or names as a
// competitor's that the store lookup finds in the language this tool asks in.
func (t *VoiceVocabCheckTool) storeCanary(ctx context.Context) (*check.Canary, error) {
	concepts, err := t.terminology.Concepts(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the terms store's concepts: %w", err)
	}
	for _, c := range concepts {
		for _, term := range c.Terms {
			if !term.CompetitorTerm && term.Status != model.TermForbidden && term.Status != model.TermDeprecated {
				continue
			}
			occurrences, err := terms.Locate(ctx, terms.LocateRequest{Text: term.Text, Store: t.terminology, Locale: t.sourceLocale})
			if err != nil {
				return nil, err
			}
			if len(violations(occurrences)) > 0 {
				return &check.Canary{Name: fmt.Sprintf("terms store term %q", term.Text), Block: check.CanaryBlock(term.Text)}, nil
			}
		}
	}
	return nil, nil
}

func matchingText(pattern string) (string, bool) {
	re, err := regexp.Compile(strings.TrimSpace(pattern))
	if err != nil {
		return "", false
	}
	return check.TextMatching(re)
}

// violations keeps the occurrences this gate is about, and grades them.
//
// Locating a term and objecting to it are different questions, and only the
// second is this gate's. A terms store holds preferred and approved terms too;
// term-lookup annotates those for context and is right to. Here they are simply
// uses of words the project approves.
//
// A rule the caller declared is a violation by construction, so it keeps the
// kind its rule set gave it and fails unless the rule is advisory or
// suggested. A store match is graded by the concept's standing: a competitor's
// name and a forbidden term fail unless the concept is advisory. A retired
// term reports, because the word was the project's own until a decision
// replaced it, and a check should not turn every legacy spelling in a corpus
// into a build failure the day a term is retired.
func violations(occurrences []terms.Occurrence) []terms.Occurrence {
	out := make([]terms.Occurrence, 0, len(occurrences))
	for _, occ := range occurrences {
		if occ.Source == terms.SourceRule {
			out = append(out, occ)
			continue
		}
		switch {
		case occ.Competitor:
			occ.Kind, occ.Fails = coreprofile.VocabCompetitor, !occ.Advisory
		case occ.Status == model.TermForbidden:
			occ.Kind, occ.Fails = coreprofile.VocabForbidden, !occ.Advisory
		case occ.Status == model.TermDeprecated:
			occ.Kind, occ.Fails = coreprofile.VocabRetired, false
		default:
			continue
		}
		out = append(out, occ)
	}
	return out
}

// StoreFindingsIn reports the forbidden, retired and competitor terms of the
// terms store in locale that text uses. It asks the store alone, in that
// language: the word rules a voice file or a tool carries are written for the
// source language and take no part. A check holding words written in another
// language to that language's terms calls it with the words' language.
func StoreFindingsIn(ctx context.Context, store terms.Terminology, text string, runs []model.Run, locale model.LocaleID) ([]coreprofile.VoiceFinding, error) {
	if store == nil || locale == "" || strings.TrimSpace(text) == "" {
		return nil, nil
	}
	occurrences, err := terms.Locate(ctx, terms.LocateRequest{Text: text, Runs: runs, Store: store, Locale: locale})
	if err != nil {
		return nil, err
	}
	return findingsFor(violations(occurrences), text, runs), nil
}

// findingsFor presents located occurrences as findings.
//
// The mapping is profile.HitsToFindings, the one every word-rule surface
// shares (the /check endpoint, the check_vocabulary MCP tool, the desktop
// panel), so the streaming tool cannot drift from them on message wording,
// suggestion phrasing or concept propagation. A word rule reads the same
// wherever it is held.
func findingsFor(occurrences []terms.Occurrence, text string, runs []model.Run) []coreprofile.VoiceFinding {
	if len(occurrences) == 0 {
		return nil
	}
	hits := make([]coreprofile.VocabHit, 0, len(occurrences))
	for _, occ := range occurrences {
		hits = append(hits, occ.Hit())
	}
	return coreprofile.HitsToFindings(hits, text, runs)
}
