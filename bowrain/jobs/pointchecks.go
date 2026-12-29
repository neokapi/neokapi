package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/neokapi/neokapi/core/comment"
	"github.com/neokapi/neokapi/core/constraint"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/terms"
)

// PointChecks is the set of checks in force at one point: the standard
// per-locale checks every block gets, plus the ones the governance there adds.
//
// The framework selects the same way: a check run resolves the voice profile
// and the vocabulary at each file's own point, so a project that governs two
// products by two profiles judges each by the one that governs it (host
// check.go). The platform's point is the item's collection, and the ladder is
// voicescope's.
type PointChecks struct {
	// TargetLocale is the locale being checked; SourceLocale is what the
	// vocabulary is looked up in. A check at the source locale checks the
	// source alone.
	TargetLocale model.LocaleID
	SourceLocale model.LocaleID
	// Voice governs the wording here. Nil leaves the vocabulary check out of
	// the set, which is what "nothing is bound at this point" means.
	Voice *coreprofile.VoiceProfile
	// VoiceUnresolved says why the voice bound at this point was not checked:
	// the binding names a profile the workspace does not hold, or the profile's
	// own constraints are invalid. Voice is then nil, and VoiceFindings reports
	// it, as a failing finding, instead of the vocabulary.
	VoiceUnresolved string
	// Terms is the vocabulary the voice check reads alongside the profile's
	// own rules. Nil reports what the profile forbids and stays silent about
	// every term the workspace itself retired.
	Terms terms.Terminology
	// TermRules are the term rules the project's recipe declares for the
	// target locale (store.RecipeTermRulesOf), checked beside the terms.
	TermRules []coreprofile.TermRule
	// DNT are the terms that must survive verbatim. Empty leaves that check
	// out of the set.
	DNT []string
	// Kept are texts the project's terms keep unchanged in the target
	// language, for a caller that holds them resolved and hands over no Terms,
	// TermRules or DNT.
	Kept []string
	// AllowIdentical leaves out the finding that a translation is its source's
	// text.
	AllowIdentical bool
	// Constraints are the length and modality constraints the recipe binds at
	// the item's collection, as the push carried them. Each block is held to
	// them combined with its own format facts, the way `kapi check` holds it.
	Constraints constraint.Constraint
	// PartOfSpeech is set where the project's grammar rule is on for its source. A
	// word rule with a part of speech then only reports on the source, as in `kapi
	// check` without the parser (check.ReportByPartOfSpeech). A translation is
	// checked without it.
	PartOfSpeech bool
	// OlderPromptBelow holds an AI translation a model wrote, not yet decided,
	// to the prompt contract: one made under a contract below it fails, so a
	// recheck drafts it again. Zero when the project keeps those
	// (OlderPromptRedraftBelow).
	OlderPromptBelow int
}

// OfSource reports a set of checks at the source locale: there is no
// translation to compare, so only the source-side checks run.
func (pc PointChecks) OfSource() bool {
	return pc.SourceLocale != "" && pc.TargetLocale == pc.SourceLocale
}

// PointCheckBinding is where the checks at a point are read from.
type PointCheckBinding struct {
	// Store reads the project, the stream, the item and its collection.
	Store store.ContentStore
	// Voice resolves a bound voice profile id. Nil checks without voice.
	Voice coreprofile.Store
	// WorkspaceDefault is the base rung of the voice ladder. Nil skips it.
	WorkspaceDefault voicescope.WorkspaceDefault
	// Terms reads the workspace terms. Nil checks without them.
	Terms func(ctx context.Context) (terms.Terminology, error)
}

// ResolvePointChecks resolves the checks in force where an item sits: the
// standard per-locale set, plus the voice profile bound at the item's own
// point (its collection, then the stream, the project, and the workspace
// default), the workspace terms that apply in the project, and the
// project's protected terms.
//
// Resolution failures are operational errors. They cannot silently narrow
// the configured checks and leave a surface displaying a clean assessment.
// Two are not: a binding that names a profile the workspace does not hold, and
// a profile whose own constraints are invalid. The checks then run without the
// voice and report it as a failing finding (VoiceUnresolved). Resolving the
// checks still succeeds, so an edit at the point, a rollback included, is
// written and carries that finding.
func ResolvePointChecks(ctx context.Context, b PointCheckBinding, projectID, stream, itemName, workspaceID string, locale model.LocaleID) (PointChecks, error) {
	checks := PointChecks{TargetLocale: locale}
	if err := ctx.Err(); err != nil {
		return checks, err
	}
	if b.Store == nil {
		return checks, errors.New("check context: content store unavailable")
	}
	proj, err := b.Store.GetProject(ctx, projectID)
	if err != nil {
		return checks, fmt.Errorf("check project: %w", err)
	}
	if proj == nil {
		return checks, errors.New("check project is unavailable")
	}
	checks.SourceLocale = proj.DefaultSourceLanguage
	checks.DNT = ProjectDNTTerms(proj)
	checks.TermRules = store.RecipeTermRulesOf(proj).For(string(locale))
	checks.OlderPromptBelow = OlderPromptRedraftBelow(proj.Properties)
	if b.Terms != nil {
		if checks.Terms, err = b.Terms(ctx); err != nil {
			return checks, fmt.Errorf("check terms: %w", err)
		}
		// The workspace's terms, narrowed to the concepts that apply in
		// this project.
		checks.Terms = termscope.View(checks.Terms, projectID)
	}
	// The settings of the last push.
	settings, err := store.ItemGovernance(ctx, b.Store, projectID, stream)
	if err != nil {
		return checks, fmt.Errorf("check settings: %w", err)
	}
	checks.PartOfSpeech = settings != nil && settings.Defaults.Wording.ReportsByPartOfSpeech(checks.SourceLocale)
	rows := voicescope.Rows{Project: proj}
	collectionName := ""
	if stream != "" {
		// A project's main stream need not have a row of its own; a stream
		// with no row carries no properties.
		st, err := b.Store.GetStream(ctx, projectID, stream)
		switch {
		case errors.Is(err, sql.ErrNoRows) && stream == "main":
		case err != nil:
			return checks, fmt.Errorf("check stream: %w", err)
		case st == nil:
			return checks, errors.New("check stream is unavailable")
		default:
			rows.Stream = st
		}
	}
	if itemName != "" {
		item, err := b.Store.GetItem(ctx, projectID, stream, itemName)
		if err != nil {
			return checks, fmt.Errorf("check item: %w", err)
		}
		if item == nil {
			return checks, errors.New("check item is unavailable")
		}
		if item.CollectionID != "" {
			col, err := b.Store.GetCollection(ctx, projectID, item.CollectionID)
			if err != nil {
				return checks, fmt.Errorf("check collection: %w", err)
			}
			if col == nil {
				return checks, errors.New("check collection is unavailable")
			}
			rows.Collection = col
			collectionName = col.Name
			checks.Constraints = store.GovernanceConstraints(settings, col.Name, itemName, time.Now().UTC())
		}
	}
	if workspaceID == "" {
		workspaceID = proj.WorkspaceID
	}
	if b.WorkspaceDefault != nil && workspaceID != "" {
		rows.WorkspaceProfileID, err = b.WorkspaceDefault.WorkspaceVoiceProfileID(ctx, workspaceID)
		if err != nil {
			return checks, fmt.Errorf("check workspace voice: %w", err)
		}
	}
	checks.Voice, err = voicescope.ResolveRows(ctx, b.Voice, rows, voicescope.Scope{WorkspaceID: workspaceID, Locale: locale})
	if err == nil {
		return checks, nil
	}
	checks.Voice = nil
	why := voicescope.LeftOut(err, collectionName)
	if why == "" {
		return checks, fmt.Errorf("check voice: %w", err)
	}
	checks.VoiceUnresolved = why + ", so the voice was not checked; " + voicescope.Remedy(err, collectionName)
	return checks, nil
}

// StandardFindings runs the standard per-locale checks on a scratch copy of
// block: the rule check with placeholder integrity, and the protected terms
// when the project declares any. They judge the target for checks'
// TargetLocale against the block's source. At the source locale there is no
// target to judge, and they find nothing.
//
// A finding fails here when it fails in `kapi check` (tools.RuleCheckFails),
// and a translation that is its source's text is not reported where the
// project settles that (keepsSource).
func StandardFindings(ctx context.Context, block *model.Block, checks PointChecks) ([]check.Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if block == nil {
		return nil, errors.New("check block is unavailable")
	}
	if checks.OfSource() {
		return LengthFindings(block, checks), nil
	}
	scratch := *block
	scratch.Annotations = nil // fresh findings surface; SetAnno re-creates lazily
	part := &model.Part{Type: model.PartBlock, Resource: &scratch}

	// Placeholder integrity is asked for explicitly, because the config
	// leaves it off. A catalogue leaf carries {name} in its text rather than
	// as an inline run, so the run-based checks find nothing to compare. The
	// CLI gate asks the same question of the same content (host/verify.go,
	// host/loopchecks.go), and a target converged on this venue is judged
	// the same way.
	ruleCfg := tools.NewRuleCheckConfig(checks.TargetLocale)
	ruleCfg.CheckPlaceholders = true
	if _, err := tools.NewRuleCheckTool(ruleCfg).ApplyContext(ctx, part); err != nil {
		return nil, fmt.Errorf("rule check: %w", err)
	}

	// Protected terms, when the project declares any.
	if len(checks.DNT) > 0 {
		dntCfg := tools.NewDNTCheckConfig(checks.TargetLocale)
		dntCfg.Terms = checks.DNT
		if _, err := tools.NewDNTCheckTool(dntCfg).ApplyContext(ctx, part); err != nil {
			return nil, fmt.Errorf("protected terms check: %w", err)
		}
	}

	var out []check.Finding
	for _, f := range check.Findings(tool.NewBlockViewWithContext(ctx, &scratch)) {
		if f.Category == tools.TargetSameAsSourceCategory && keepsSource(ctx, block, checks) {
			continue
		}
		if tools.RuleCheckFails(f.Category) {
			f.Fails = true
		}
		out = append(out, f)
	}
	return append(out, LengthFindings(block, checks)...), nil
}

// keepsSource reports whether the project settles that a block's translation
// is its source's text: its terms keep the text in the target language, or a
// person approved the pair, which a translation shows by being established.
// Local kapi settles it by the same two (host's identicalTargetRule).
func keepsSource(ctx context.Context, block *model.Block, checks PointChecks) bool {
	if checks.AllowIdentical {
		return true
	}
	if e, ok := block.TargetEdition(checks.TargetLocale); ok && model.TargetStatus(e.Status).Rank() >= model.TargetStatusEstablished.Rank() {
		return true
	}
	text := block.SourceText()
	if slices.Contains(checks.Kept, text) || slices.Contains(checks.DNT, text) {
		return true
	}
	mandated, err := MandatedTermRules(ctx, checks.Terms, checks.TermRules, checks.SourceLocale, checks.TargetLocale)
	return err == nil && slices.Contains(coreprofile.ProtectedTerms(mandated), text)
}

// LengthFindings holds a block to the constraint it resolves to at the point:
// the source at the source locale, and the translation for checks'
// TargetLocale with that language's allowance. It is the length check `kapi
// check` runs (check.LengthLimits), so the two venues agree on a block.
func LengthFindings(block *model.Block, checks PointChecks) []check.Finding {
	if block == nil || !block.Translatable {
		return nil
	}
	limits := check.LengthLimits{Point: checks.Constraints}
	c := limits.For(comment.IsBlock(block), constraint.FromBlock(block), constraint.BlockOf(block))
	if c.IsZero() {
		return nil
	}
	if checks.OfSource() || checks.TargetLocale == "" {
		return check.ConstraintFindings(c.For(""), block.SourceText(), "Source")
	}
	if !block.HasTarget(checks.TargetLocale) {
		return nil
	}
	return check.ConstraintFindings(c.For(string(checks.TargetLocale)), block.TargetText(checks.TargetLocale),
		fmt.Sprintf("Translation (%s)", checks.TargetLocale))
}

// VoiceUnresolvedCheck names the finding that reports a voice binding the
// workspace cannot resolve. It fails: the content was not judged against the
// voice bound for it, and nothing at the point may read as passing until the
// binding resolves. A draft cannot change a binding, so a target that fails
// only this check is not drafted again (Redraftable).
const VoiceUnresolvedCheck = "voice.unresolved"

// VoiceFindings runs the vocabulary governing the point on a scratch copy of
// block: the profile's own rules and the workspace's retired, forbidden and
// competitor terms, located in the source. It reports on its own annotation
// rather than the unified surface, so it is read separately. With no voice
// bound at the point it finds nothing.
func VoiceFindings(ctx context.Context, block *model.Block, checks PointChecks) ([]check.Finding, error) {
	if checks.Voice == nil {
		return unresolvedVoice(checks), nil
	}
	return vocabularyFindings(ctx, block, checks)
}

// unresolvedVoice is the finding for a voice that is bound at the point and
// cannot be used, none when the voice there is in order or none is bound.
func unresolvedVoice(checks PointChecks) []check.Finding {
	if checks.VoiceUnresolved == "" {
		return nil
	}
	return []check.Finding{{Category: "voice", Check: VoiceUnresolvedCheck, Message: checks.VoiceUnresolved, Fails: true}}
}

// SourceFindings runs the wording rules in force at the point on a source text:
// the terms the workspace retired, forbids or records as a competitor's, and
// the voice's own rules when one is bound. The terms hold with or without a
// voice, as they do in `kapi check`. A voice that cannot be used is a finding
// beside them. A translation is held to its terms by BlockTermVerdict, so
// VoiceFindings answers there.
func SourceFindings(ctx context.Context, block *model.Block, checks PointChecks) ([]check.Finding, error) {
	found, err := vocabularyFindings(ctx, block, checks)
	if err != nil {
		return nil, err
	}
	return append(unresolvedVoice(checks), found...), nil
}

// WordFindings reports the words of a source text that a term rule in force at
// the point is about, whether or not a voice is bound there.
func WordFindings(ctx context.Context, block *model.Block, checks PointChecks) ([]check.Finding, error) {
	found, err := vocabularyFindings(ctx, block, checks)
	return slices.DeleteFunc(found, func(f check.Finding) bool { return VoiceFamily(f) != "terms" }), err
}

func vocabularyFindings(ctx context.Context, block *model.Block, checks PointChecks) ([]check.Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if block == nil {
		return nil, errors.New("check block is unavailable")
	}
	scratch := *block
	scratch.Annotations = nil
	part := &model.Part{Type: model.PartBlock, Resource: &scratch}
	vocab := tools.NewVoiceVocabCheckTool(checks.Voice.ForSourceText(), checks.Terms).
		InSourceLocale(checks.SourceLocale).ByPartOfSpeech(checks.PartOfSpeech)
	if _, err := vocab.ApplyContext(ctx, part); err != nil {
		return nil, fmt.Errorf("voice rules check: %w", err)
	}
	if ann, ok := model.AnnoAs[*coreprofile.VoiceAnnotation](&scratch, "voice"); ok {
		found, _ := coreprofile.ForSource(ann.Findings, &scratch, checks.SourceLocale)
		return found, nil
	}
	return nil, nil
}

// FailsChecks reports whether a block's target for checks.TargetLocale fails
// the checks at its point: the standard set, with any finding that fails and is
// not merely suggested, a bound voice that cannot be used, and the terminology
// bound there (BlockTermVerdict). A check that cannot run counts as failing, so a target
// nothing could vouch for is never read as passing.
func FailsChecks(ctx context.Context, block *model.Block, checks PointChecks) bool {
	return FailingCheck(ctx, block, checks) != ""
}

// Redraftable reports whether a block's target fails a check at its point that
// a new draft could change (redraftable).
func Redraftable(ctx context.Context, block *model.Block, checks PointChecks) bool {
	return FailsChecks(ctx, block, redraftable(checks))
}

// redraftable is the set of checks a failed translation is drafted again for.
// It leaves out an unresolved voice binding (VoiceUnresolvedCheck), which only
// binding the voice again changes, and a translation that is its source's
// text: a model that returned the source once mostly returns it again, and a
// name or a number is its own translation. That one waits for a person.
func redraftable(checks PointChecks) PointChecks {
	checks.VoiceUnresolved = ""
	checks.AllowIdentical = true
	return checks
}

// FailingCheck names the first check at its point that a block's target for
// checks.TargetLocale fails, as a person reads it, or returns "" when the
// target passes them all (FailsChecks).
func FailingCheck(ctx context.Context, block *model.Block, checks PointChecks) string {
	return CheckAtPoint(ctx, block, checks).Failing
}

// PointVerdict is what the checks at its point say about one block's target:
// the findings, the terminology verdict, and the first check it fails.
type PointVerdict struct {
	// Findings are the standard findings, then the one for a voice that is
	// bound at the point and cannot be used. A finding in the words of the
	// source is none of the target's (SourceFindings).
	Findings []check.Finding
	// Terms is the terminology verdict at the point, and TermRule the rule a
	// violation broke. For a compliant target TermRule is a rule it breaks that
	// only reports, and zero where there is none (BlockTermVerdict).
	Terms    store.TermCompliance
	TermRule store.RuleTally
	// Failing names the first check the target fails, as a person reads it,
	// or is "" when it passes them all. Message is what that check found.
	Failing string
	Message string
	// NotRun says that the check Failing names could not run, so nothing is
	// known about the target and a new draft would answer nothing.
	NotRun bool
}

// CheckAtPoint runs the checks at its point on a block's target for
// checks.TargetLocale. A derive and the review deck both read it, so a
// translation fails on both or on neither. A check that cannot run fails the
// target, so a target nothing could vouch for is never read as passing.
//
// A forbidden word in the source is reported on the source and counts against
// none of its translations: no wording of a translation takes it out.
func CheckAtPoint(ctx context.Context, block *model.Block, checks PointChecks) PointVerdict {
	v := PointVerdict{Terms: store.TermComplianceNotGoverned}
	fail := func(name, message string) {
		if v.Failing == "" {
			v.Failing, v.Message = name, message
		}
	}
	notRun := func(name string, err error) {
		if v.Failing == "" {
			v.NotRun = true
		}
		fail(name+", which could not run", err.Error())
	}
	if madeWithOlderPrompt(block, checks.TargetLocale, checks.OlderPromptBelow) {
		fail("the check for translations made with an older prompt", "it was made with an older prompt")
	}
	if checks.SourceLocale != "" && (checks.Terms != nil || checks.Voice != nil || len(checks.TermRules) > 0) {
		var err error
		v.Terms, v.TermRule, err = BlockTermVerdict(ctx, block, checks.SourceLocale, checks.TargetLocale, checks.Terms, checks.Voice, checks.TermRules)
		if err != nil {
			notRun("the project's term rules", err)
		}
		if v.Terms == store.TermComplianceViolation {
			fail("the project's term rules", v.TermRule.Message)
		}
	}
	standard, err := StandardFindings(ctx, block, checks)
	if err != nil {
		notRun("the standard checks", err)
	}
	v.Findings = slices.Concat(standard, unresolvedVoice(checks))
	for _, f := range v.Findings {
		if f.Fails && !f.Suggested {
			if f.Check != "" {
				fail("the "+f.Check+" check", f.Message)
			} else {
				fail("the "+f.Category+" check", f.Message)
			}
		}
	}
	return v
}

// WordingFindings holds the wording of one edition to the voice and the word
// rules at the point: the patterns the voice prohibits, and the terms the voice
// or the terms store retires, forbids or records as a competitor's. runs is
// the edition and locale the language it is in. Every position is over runs,
// where VoiceFindings and StandardFindings place theirs over the block's
// source.
func WordingFindings(ctx context.Context, runs []model.Run, locale model.LocaleID, checks PointChecks) ([]check.Finding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scratch, voice := model.NewRunsBlock("", runs), checks.Voice
	ofSource := locale == checks.SourceLocale
	if ofSource {
		voice = voice.ForSourceText()
	}
	vocab := tools.NewVoiceVocabCheckTool(voice, checks.Terms).InSourceLocale(locale).ByPartOfSpeech(ofSource && checks.PartOfSpeech)
	if _, err := vocab.ApplyContext(ctx, &model.Part{Type: model.PartBlock, Resource: scratch}); err != nil {
		return nil, fmt.Errorf("wording check: %w", err)
	}
	if ann, ok := model.AnnoAs[*coreprofile.VoiceAnnotation](scratch, "voice"); ok {
		return ann.Findings, nil
	}
	return nil, nil
}

// VoiceFamily names the family of a voice finding as `kapi check` reports
// it: a word rule's finding is a terms finding, and every other the voice's.
func VoiceFamily(f check.Finding) string {
	if f.Metadata != nil && f.Metadata["term"] != "" {
		return "terms"
	}
	return "voice"
}
