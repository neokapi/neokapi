package host

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	coretools "github.com/neokapi/neokapi/core/tools"
)

// resolveVerifyCheckUnits includes declared source-only content beside real
// source/target pairs. A target locale filter narrows only the bilingual units.
// The declared comments of a file with targets get a source unit of their own:
// they are source-language content the bilingual units never read. A file
// declared for its comments alone gets a unit narrowed to them as well.
func (a *App) resolveVerifyCheckUnits(
	cmd Command,
	proj *project.KapiProject,
	root string,
	args []string,
	locale string,
) ([]VerifyUnit, error) {
	if len(args) > 0 {
		return a.unitsFromArgs(proj, root, args, locale)
	}
	units, err := a.UnitsFromProject(proj, root, locale)
	if err != nil {
		return nil, err
	}
	pctx := project.NewProjectContext(proj, filepath.Join(root, "kapi.yaml"))
	resolved, err := pctx.ResolveContent(a.FormatReg)
	if err != nil {
		return nil, err
	}
	seen, seenComments := map[string]bool{}, map[string]bool{}
	for _, rf := range resolved {
		hasTargets := rf.Item != nil && rf.Item.Target != "" && len(rf.Item.ResolvedTargetLanguages(nil, proj.Defaults)) > 0
		comments := rf.CommentItem != nil
		switch {
		case hasTargets && (!comments || seenComments[rf.Path]):
			continue
		case hasTargets:
			seenComments[rf.Path] = true
		case seen[rf.Path]:
			continue
		default:
			seen[rf.Path] = true
		}
		relative, err := filepath.Rel(root, rf.Path)
		if err != nil {
			return nil, err
		}
		units = append(units, VerifyUnit{
			SourcePath: rf.Path, Locale: a.SourceLocale(), Collection: rf.Collection,
			DisplayPath: relative, ProjectRoot: root, SourceFormat: rf.Format,
			SourceConfig: mergedFormatConfig(proj, rf.Format, rf.Item),
			Comments:     comments, OnlyComments: hasTargets || narrowedToComments(rf), Directives: commentDirectives(proj, rf.CommentItem),
		})
	}
	return units, nil
}

// narrowedToComments reports a file declared for its comments alone that a
// format names, whose unit reads the comments that format supplies and no
// value. A comments-only file no format names is read through its language's
// comment provider, or reported unread when no provider reads it.
func narrowedToComments(rf project.ResolvedFile) bool {
	return rf.CommentsOnly() && rf.Format != ""
}

func targetVerifyUnits(units []VerifyUnit) []VerifyUnit {
	targets := make([]VerifyUnit, 0, len(units))
	for _, u := range units {
		if u.TargetPath != "" {
			targets = append(targets, u)
		}
	}
	return targets
}

// sourceCheckResolvers holds the voice and terms resolvers one checks gate
// shares across its source units, built on the first unit that needs them, so
// each point's voice and vocabulary are resolved once per run.
type sourceCheckResolvers struct {
	voice *checkVoice
	vocab *checkTerms
	// grammar is the grammar check of the gate, nil when nothing turns it on.
	grammar *grammarCheck
}

// get returns the resolvers, building them on first use. A build that fails
// is not kept, so the next unit tries again.
func (r *sourceCheckResolvers) get(a *App, cmd Command, warnings *voiceWarnings) (*checkVoice, *checkTerms, error) {
	if r.voice == nil {
		voice, err := a.newCheckVoice(cmd, warnings)
		if err != nil {
			return nil, nil, err
		}
		r.voice = voice
	}
	if r.vocab == nil {
		vocab, err := a.newCheckTerms(CmdContext(cmd), cmd)
		if err != nil {
			return nil, nil, err
		}
		recipe, _ := ResolveProjectPath(cmd)
		if r.grammar, err = grammarCheckFor(cmd, recipe, a.SourceLocale(), r.voice, vocab); err != nil {
			return nil, nil, err
		}
		r.vocab = vocab
	}
	return r.voice, r.vocab, nil
}

// close releases what the voice resolver opened.
func (r *sourceCheckResolvers) close() {
	r.voice.close()
	r.grammar.close()
}

func (a *App) verifySourceChecks(ctx context.Context, cmd Command, u VerifyUnit, gate *verifyGateResult, warnings *voiceWarnings, resolvers *sourceCheckResolvers) error {
	execution := newCheckExecution()
	extractionStart := time.Now()
	format, _ := a.unitFormat(u.SourceFormat, u.SourceConfig)
	blocks, formatterDiags, err := a.readSourceForCheck(ctx, u, execution)
	if err != nil {
		return err
	}
	execution.Timings.ExtractionMS = elapsedMS(extractionStart)
	contextStart := time.Now()
	voice, vocab, err := resolvers.get(a, cmd, warnings)
	if err != nil {
		return err
	}
	g, err := a.governFile(ctx, voice, vocab, u.SourcePath, atPoint{})
	if err != nil {
		return err
	}
	execution.Timings.ContextMS = elapsedMS(contextStart)
	opts := checkRunOptions{execution: execution, grammar: resolvers.grammar}.govern(g)
	opts.maxChars, _ = cmd.Flags().GetInt("max-chars")
	opts.maxWords, _ = cmd.Flags().GetInt("max-words")
	opts.forbid, _ = cmd.Flags().GetStringSlice("forbid")
	opts.require, _ = cmd.Flags().GetStringSlice("require")
	opts.voice, _ = cmd.Flags().GetBool("voice")
	opts.voiceMin, _ = cmd.Flags().GetFloat64("voice-min")
	diagnostics, err := a.collectFileDiagnostics(ctx, blocks, u.DisplayPath, opts)
	if err != nil {
		return err
	}
	diagnostics = append(formatterDiags, diagnostics...)
	opts.stampPoints(diagnostics, blocks)
	if gate.Execution == nil {
		gate.Execution = &check.Execution{Analyzers: []check.AnalyzerExecution{}}
	}
	execution.recordContexts(u.DisplayPath, "", opts, blocks)
	gate.Execution.Contexts = append(gate.Execution.Contexts, execution.Contexts...)
	gate.Execution.PartOfSpeech = resolvers.grammar.partOfSpeechRules()
	gate.Execution.Analyzers = append(gate.Execution.Analyzers, execution.Analyzers...)
	gate.Execution.Timings.AnalyzersMS += execution.Timings.AnalyzersMS
	gate.Execution.Timings.ExtractionMS += execution.Timings.ExtractionMS
	gate.Execution.Timings.ContextMS += execution.Timings.ContextMS
	gate.Execution.Timings.TotalMS += elapsedMS(execution.started)
	gate.Coverage.read(ctx, u.SourcePath, u.DisplayPath, blocks, a.readsCommentsAlone(ctx, u.SourcePath, format, u.OnlyComments))
	gate.Coverage.Blocks += contentBlockCount(blocks)
	for _, run := range execution.Analyzers {
		if run.Status != check.AnalyzerInvalid {
			continue
		}
		gate.Pass = false
		gate.Findings = append(gate.Findings, verifyFinding{Gate: gateChecks, File: u.DisplayPath, Locale: u.Locale, Fails: true,
			Message: fmt.Sprintf("The %s check missed its canary, so its result for this file cannot be trusted. %s", run.ID, run.Reason)})
	}
	for _, d := range diagnostics {
		if d.Fails {
			gate.Pass = false
		}
		gate.Findings = append(gate.Findings, verifyFinding{Gate: gateChecks, File: u.DisplayPath,
			Block: d.Location.Block, Rule: d.Rule, Quote: d.Location.Snippet, Locale: u.Locale, Fails: d.Fails,
			Message: d.Message, Suggestion: d.Suggestion, Point: d.Point})
	}
	return nil
}

// Source terminology judges each occurrence in its own language using the same
// scoped vocabulary matcher as file checks. No synthetic target is introduced.
// Each block is judged against the vocabulary at the point it sits at. governed
// reports whether terms govern either of the file's points, decided before the
// file is read.
func (a *App) verifySourceTerminology(ctx context.Context, vocab *checkTerms, grammar *grammarCheck, u VerifyUnit, gate *verifyGateResult, execution *checkExecution) (governed bool, err error) {
	g, err := a.governFile(ctx, nil, vocab, u.SourcePath, atPoint{})
	if err != nil {
		return false, err
	}
	if g.content.terms == nil && g.comments.terms == nil {
		return false, nil
	}
	format, _ := a.unitFormat(u.SourceFormat, u.SourceConfig)
	blocks, _, err := a.readSourceForCheck(ctx, u, nil)
	if err != nil {
		return true, err
	}
	gate.Coverage.read(ctx, u.SourcePath, u.DisplayPath, blocks, a.readsCommentsAlone(ctx, u.SourcePath, format, u.OnlyComments))
	for _, group := range (checkRunOptions{}).govern(g).pointGroups(blocks, blocks) {
		if group.at.terms == nil {
			continue
		}
		checker := coretools.NewVoiceVocabCheckTool(nil, group.at.terms).InSourceLocale(model.LocaleID(a.SourceLocale())).
			ByPartOfSpeech(grammar.comparesPartOfSpeech())
		gate.Coverage.Blocks += contentBlockCount(group.blocks)
		start, before := time.Now(), len(gate.Findings)
		found, err := wordRuleFindings(ctx, checker, grammar, group.blocks, g.wording)
		if err != nil {
			return true, fmt.Errorf("source terminology %s: %w", u.DisplayPath, err)
		}
		execution.partOfSpeechAt(grammar, atPoint{terms: group.at.terms})
		for i, b := range group.blocks {
			findings, _ := coreprofile.ForSource(found[i], b, model.LocaleID(a.SourceLocale()))
			for _, f := range findings {
				finding := voiceFindingToVerify(u.DisplayPath, blockKey(b), f)
				finding.Gate = gateTerms
				finding.Locale = u.Locale
				finding.Point = clonePoint(group.at.point)
				if finding.Fails {
					gate.Pass = false
				}
				gate.Findings = append(gate.Findings, finding)
			}
		}
		canary, err := vocab.voiceCanary(ctx, checker, nil, group.at.terms, model.LocaleID(a.SourceLocale()))
		if err != nil {
			return true, fmt.Errorf("source terminology %s: %w", u.DisplayPath, err)
		}
		mark := execution.analyzerCount()
		execution.completed("terms.source", u.DisplayPath, len(gate.Findings)-before, start, canary, false)
		if group.apart {
			execution.pointAnalyzers(mark, group.at.point)
		}
	}
	return true, nil
}
