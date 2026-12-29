package host

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sync"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	coretools "github.com/neokapi/neokapi/core/tools"
)

// wordingRules holds a project's source texts to the word rules and the voice in
// force at each one's place, as `kapi check` does. A text that fails one of them
// is not ready to be translated, so what the check fails on never reaches the AI
// service or a translator.
type wordingRules struct {
	app       *App
	cmd       Command
	source    model.LocaleID
	resolvers sourceCheckResolvers

	mu    sync.Mutex
	files map[string]checkRunOptions
}

// newWordingRules opens the wording rules of the project whose recipe is at
// recipe, or answers nil outside a project. The recipe can have another name than
// kapi.yaml, so its directory does not name the project. The caller closes what it
// returns.
func (a *App) newWordingRules(ctx context.Context, recipe, sourceLang string) (*wordingRules, error) {
	if recipe == "" {
		return nil, nil
	}
	cmd := NewEnvCommand(ctx, "source-wording")
	AddProjectFlag(cmd)
	if err := cmd.Flags().Set(projectFlagName, recipe); err != nil {
		return nil, fmt.Errorf("bind project: %w", err)
	}
	w := &wordingRules{app: a, cmd: cmd, source: model.LocaleID(sourceLang), files: map[string]checkRunOptions{}}
	if _, _, err := w.resolvers.get(a, cmd, nil); err != nil {
		return nil, fmt.Errorf("read the wording rules: %w", err)
	}
	return w, nil
}

func (w *wordingRules) close() {
	if w != nil {
		w.resolvers.close()
	}
}

// rulesAt resolves the rules in force in one file, once.
func (w *wordingRules) rulesAt(ctx context.Context, file string) (checkRunOptions, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if opts, ok := w.files[file]; ok {
		return opts, nil
	}
	g, err := w.app.governFile(ctx, w.resolvers.voice, w.resolvers.vocab, file, atPoint{})
	if err != nil {
		return checkRunOptions{}, fmt.Errorf("read the wording rules: %w", err)
	}
	opts := checkRunOptions{sourceLocale: string(w.source)}.govern(g)
	w.files[file] = opts
	return opts, nil
}

// findings is what the rules at the block's place in the file find in its source.
func (w *wordingRules) findings(ctx context.Context, file string, b *model.Block) ([]check.Finding, error) {
	if w == nil {
		return nil, nil
	}
	opts, err := w.rulesAt(ctx, file)
	if err != nil {
		return nil, err
	}
	var out []check.Finding
	one := []*model.Block{b}
	byPartOfSpeech := ReportsByPartOfSpeech(opts.wording, ResolveSourceLocale(string(w.source), ""))
	for _, g := range opts.pointGroups(one, one) {
		found, err := wordingAt(ctx, g.at, b, w.source, byPartOfSpeech)
		if err != nil {
			return nil, fmt.Errorf("check the wording of %q: %w", blockKey(b), err)
		}
		out = append(out, found...)
	}
	return out, nil
}

// wordingAt is what the word rules and the voice in force at a place find in a
// block's source. byPartOfSpeech is set where the grammar check is on, so that a rule
// with a part of speech holds nothing back. No text is parsed for this.
func wordingAt(ctx context.Context, at atPoint, b *model.Block, source model.LocaleID, byPartOfSpeech bool) ([]check.Finding, error) {
	var foreign otherLanguageSkips
	var out []check.Finding
	run := func(t *coretools.VoiceVocabCheckTool) error {
		found, err := runVoiceVocabOnBlock(ctx, t, b)
		b.DelAnno(model.AnnoVoice)
		out = append(out, foreign.keep(found, b, source)...)
		return err
	}
	if words := at.wordRules(); at.terms != nil || len(words) > 0 {
		if err := run(coretools.NewVoiceVocabCheckTool(nil, at.terms).InSourceLocale(source).ByPartOfSpeech(byPartOfSpeech).Holding(words...)); err != nil {
			return nil, err
		}
		own, err := spanLanguageFindings(ctx, at.terms, b, source)
		if err != nil {
			return nil, err
		}
		out = append(out, own...)
	}
	if voice := at.profile.VoiceOnly(); voice != nil {
		if err := run(coretools.NewVoiceVocabCheckTool(voice, nil).InSourceLocale(source)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// wordRules is every word rule in force at a place beside its terms store: the
// rules established across the workspace, a bound starter pack's terms, and the
// wording kept here that is renamed elsewhere.
func (at atPoint) wordRules() []profile.TermRuleSet {
	return slices.Concat(contextop.Resolution{Binding: at.context.Binding}.RuleSets(), profile.CarriedRuleSets(at.profile), at.keep)
}

// sourceHoldHook is what a run that holds texts back does to each text as it is
// read, before the translate-after stage sees it (flow.FileRunnerConfig's
// SeedBlockState). It stamps the approvals people have given, so an approved text
// passes at `established`, and leaves the verdict of the wording rules, so a text
// `kapi check` fails is held. A text whose rules cannot be read is held.
//
// Every runner that can run that stage reads through it: the stage refuses a text
// without a verdict. It is nil for a run without the stage. Files read at the same
// time may share it. release closes the rules.
func (a *App) sourceHoldHook(ctx context.Context, spec *flow.StepsSpec, proj *project.KapiProject, recipe, sourceLang string) (hook func(string, *model.Block), release func(), err error) {
	release = func() {}
	if !holdsSource(spec) {
		return nil, release, nil
	}
	approved, err := a.SourceStateSeeder(ctx, proj, filepath.Dir(recipe), sourceLang)
	if err != nil {
		return nil, release, fmt.Errorf("read source approvals: %w", err)
	}
	w, err := a.newWordingRules(ctx, recipe, sourceLang)
	if err != nil {
		return nil, release, err
	}
	return thenBlockHook(approved, func(file string, b *model.Block) {
		if b == nil || !b.Translatable {
			return
		}
		found, err := w.findings(ctx, file, b)
		if err != nil {
			found = []check.Finding{{Category: "wording", Message: err.Error(), Fails: true}}
		}
		check.SeedSourceWording(b, found)
	}), w.close, nil
}

// FlowReadHook is what a run of a project's flow does to each block as it is read
// (flow.FileRunnerConfig's SeedBlockState), for a runner that gets its own: it
// marks the blocks kept as written, then holds texts back (sourceHoldHook).
// release closes the rules.
func (a *App) FlowReadHook(ctx context.Context, spec *flow.StepsSpec, pctx *project.ProjectContext, recipe, sourceLang string) (hook func(string, *model.Block), release func(), err error) {
	hold, release, err := a.sourceHoldHook(ctx, spec, pctx.Project, recipe, sourceLang)
	return thenBlockHook(keepAsWrittenHook(pctx.Project, pctx.ProjectDir), hold), release, err
}

// holdSource puts sourceHoldHook on the App for a run of the flow, and answers
// what takes it off again. The workers of a convergence run share its hook.
func (a *App) holdSource(ctx context.Context, spec *flow.StepsSpec, proj *project.KapiProject, recipe, sourceLang string) (done func(), err error) {
	hook, release, err := a.sourceHoldHook(ctx, spec, proj, recipe, sourceLang)
	if err != nil {
		return release, err
	}
	a.sourceHold = hook
	return func() {
		a.sourceHold = nil
		release()
	}, nil
}

// readHook is FlowReadHook with the hook holdSource put on the App. A block
// kept as written is marked first: it takes no translation, so nothing has to
// judge it. The last hook takes away the translations that need a new one
// (owedHook).
func (a *App) readHook(root string) func(string, *model.Block) {
	return thenBlockHook(thenBlockHook(a.keepAsWrittenIn(root), a.sourceHold), a.owedHook(root))
}

// holdsSource reports whether a flow has a stage that holds texts back.
func holdsSource(spec *flow.StepsSpec) bool {
	return spec != nil && slices.ContainsFunc(spec.Steps, func(s flow.FlowStep) bool {
		return s.Tool == "translate-after" && s.Config["level"] != string(model.TranslateAfterNone) ||
			slices.ContainsFunc(s.Parallel, func(p flow.FlowStep) bool { return holdsSource(&flow.StepsSpec{Steps: []flow.FlowStep{p}}) })
	})
}
