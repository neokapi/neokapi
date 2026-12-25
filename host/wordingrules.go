package host

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/profile"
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

// newWordingRules opens the wording rules of the project at root, or answers nil
// outside a project. The caller closes what it returns.
func (a *App) newWordingRules(ctx context.Context, root, sourceLang string) (*wordingRules, error) {
	if root == "" {
		return nil, nil
	}
	cmd := NewEnvCommand(ctx, "source-wording")
	AddProjectFlag(cmd)
	if err := cmd.Flags().Set(projectFlagName, root); err != nil {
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
	for _, g := range opts.pointGroups(one, one) {
		found, err := wordingAt(ctx, g.at, b, w.source)
		if err != nil {
			return nil, fmt.Errorf("check the wording of %q: %w", blockKey(b), err)
		}
		out = append(out, found...)
	}
	return out, nil
}

// wordingAt is what the word rules and the voice in force at a place find in a
// block's source.
func wordingAt(ctx context.Context, at atPoint, b *model.Block, source model.LocaleID) ([]check.Finding, error) {
	var foreign otherLanguageSkips
	var out []check.Finding
	run := func(t *coretools.VoiceVocabCheckTool) error {
		found, err := runVoiceVocabOnBlock(ctx, t, b)
		b.DelAnno(model.AnnoVoice)
		out = append(out, foreign.keep(found, b, source)...)
		return err
	}
	if words := at.wordRules(); at.terms != nil || len(words) > 0 {
		if err := run(coretools.NewVoiceVocabCheckTool(nil, at.terms).InSourceLocale(source).Holding(words...)); err != nil {
			return nil, err
		}
		own, err := spanLanguageFindings(ctx, at.terms, b, source)
		if err != nil {
			return nil, err
		}
		out = append(out, own...)
	}
	if voice := at.profile.VoiceOnly(); voice != nil {
		if err := run(coretools.NewVoiceVocabCheckTool(voice, nil)); err != nil {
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

// sourceWordingHook is the read hook of a run that holds texts back
// (flow.FileRunnerConfig's SeedBlockState): it leaves what the wording rules find
// in a text for the translate-after stage. It is nil for a run without that stage.
// A text whose rules cannot be read is held. release closes the rules.
func (a *App) sourceWordingHook(ctx context.Context, spec *flow.StepsSpec, root, sourceLang string) (hook func(string, *model.Block), release func(), err error) {
	if !slices.ContainsFunc(spec.Steps, func(s flow.FlowStep) bool {
		return s.Tool == "translate-after" && s.Config["level"] != string(model.TranslateAfterNone)
	}) {
		return nil, func() {}, nil
	}
	w, err := a.newWordingRules(ctx, root, sourceLang)
	if w == nil || err != nil {
		return nil, func() {}, err
	}
	return func(file string, b *model.Block) {
		if b == nil || !b.Translatable {
			return
		}
		found, err := w.findings(ctx, file, b)
		if err != nil {
			found = []check.Finding{{Category: "wording", Message: err.Error(), Fails: true}}
		}
		check.SeedSourceWording(b, found)
	}, w.close, nil
}
