package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/neokapi/neokapi/core/check"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/partjoin"
	"github.com/neokapi/neokapi/core/plugin/manifest"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host/pluginhost"
	"github.com/neokapi/neokapi/terms"
)

// The grammar check sends English texts to the kapi-check plugin, which returns
// the grammar of each sentence. The rule in core/check/grammar.go reads the parse,
// and so does the search for the forms that no word rule lists
// (profile.UnlistedForms). It is off by default: `kapi check --grammar` turns it
// on for one run, and `defaults.wording.grammar` in kapi.yaml for every check of
// the project. Its findings only report. A parse is kept in the check cache, so
// the plugin starts only for a text that it has not parsed before.

// grammarModelPurpose is the purpose of the model in the plugin's manifest.
const grammarModelPurpose = "grammar"

const (
	// grammarBatch is the number of texts in one request, and grammarBatchBytes
	// the length of these texts. Both keep a response below the longest line of
	// the protocol.
	grammarBatch      = 64
	grammarBatchBytes = 32 << 10
	// maxGrammarText is the longest text the rule reads, in bytes, before and
	// after the codes in it become words. A longer one is a dump and no prose.
	maxGrammarText = 128 << 10
)

// grammarTransport is the parse round trip of the kapi-check plugin. A test
// gives a fixed parse instead of a process.
type grammarTransport interface {
	parse(texts []string, model string) ([][]check.GrammarWord, error)
}

// grammarParser is the installed plugin with its model, or why there is none.
type grammarParser struct {
	version string
	model   string
	// key is the version of the plugin and of its model, for the caches.
	key string
	// missing is what is not installed, with the command that installs it.
	missing string
	// start starts the plugin and returns its transport and the function that
	// stops it.
	start func(ctx context.Context) (grammarTransport, func(), error)
}

// findGrammarParser returns the installed kapi-check plugin and its model for
// the grammar rule. A test replaces it.
var findGrammarParser = func() grammarParser {
	plugin := findCheckPlugin()
	if plugin == nil {
		return grammarParser{missing: "the kapi-check plugin is not installed; install it with `kapi plugins install check`"}
	}
	asset, ok := plugin.Manifest.ModelFor(grammarModelPurpose)
	if !ok {
		return grammarParser{version: plugin.Version(), missing: "version " + plugin.Version() +
			" of the kapi-check plugin has no model for this rule; update it with `kapi plugins update check`"}
	}
	p := grammarParser{version: plugin.Version(), model: asset.ID, missing: missingModel(plugin, asset)}
	fingerprint, err := plugin.Fingerprint()
	if err != nil {
		fingerprint = unfingerprinted
	}
	p.key = partjoin.NUL(fingerprint, asset.ID, asset.Version)
	p.start = func(ctx context.Context) (grammarTransport, func(), error) {
		proc, err := startCheckPlugin(ctx, plugin)
		if err != nil {
			return nil, nil, err
		}
		return proc, proc.close, nil
	}
	return p
}

// missingModel is the message for a model that is not on this computer.
func missingModel(plugin *pluginhost.Plugin, asset manifest.ModelAsset) string {
	if status, _ := modelStatus(plugin.Name(), asset); status == "cached" || status == "bundled" {
		return ""
	}
	return fmt.Sprintf("its model is not installed; download it with `kapi models pull %s/%s`", plugin.Name(), asset.ID)
}

// grammarCheck is the grammar check of one run. The files of the run share one
// plugin process, which starts with the first text that has no parse in the
// cache, because it takes half a second to load its model.
type grammarCheck struct {
	ctx context.Context
	// asked is set for `--grammar`. A run that asks for the check fails when
	// the check cannot run. In a project that turns it on, the report states
	// that the rule did not run, and the verdict is the one without the rule.
	asked bool
	// source is the language of the content of the run.
	source model.LocaleID
	parser grammarParser
	parses *grammarParses

	mu    sync.Mutex
	forms map[string]*profile.UnlistedForms
	// reportOnly has the word rules that only report because of their part of
	// speech, and counted the terms stores they were read from.
	reportOnly, counted map[string]bool

	transport grammarTransport
	stop      func()
	canary    *check.CanaryOutcome
	// broken is the first error of a run in a project that turns the check on.
	broken error
}

// newGrammarCheck returns the grammar check of a run, or nil when neither the
// run nor the project asks for it. ctx is the context of the run, which outlives
// the check of one file, recipe is its project, or "", and source is the language
// of its content.
func newGrammarCheck(ctx context.Context, asked bool, wording project.WordingDefaults, recipe, source string) (*grammarCheck, error) {
	if !asked && !grammarTurnedOn(wording) {
		return nil, nil
	}
	g := &grammarCheck{ctx: ctx, asked: asked, source: model.LocaleID(source), parser: findGrammarParser()}
	if g.parser.missing == "" {
		g.parses = openGrammarParses(ctx, recipe, g.parser.key)
		return g, nil
	}
	if asked {
		return nil, errors.New("the grammar check cannot run: " + g.parser.missing)
	}
	return g, nil
}

// grammarTurnedOn reports whether a project turns the grammar check on.
func grammarTurnedOn(wording project.WordingDefaults) bool { return wording.Grammar && !wording.Off }

// grammarCheckFor returns the grammar check of a run of cmd over the project at
// recipe, which voice and vocab resolved, or nil when nothing turns it on. source is
// the language of the content.
func grammarCheckFor(cmd Command, recipe, source string, voice *checkVoice, vocab *checkTerms) (*grammarCheck, error) {
	asked := false
	if cmd != nil {
		asked, _ = cmd.Flags().GetBool("grammar")
	}
	return newGrammarCheck(CmdContext(cmd), asked, projectWording(voice, vocab), recipe, source)
}

// projectWording is `defaults.wording` of the project that a run checks.
func projectWording(voice *checkVoice, vocab *checkTerms) project.WordingDefaults {
	switch {
	case vocab != nil && vocab.proj != nil:
		return vocab.proj.Defaults.Wording
	case voice != nil && voice.proj != nil:
		return voice.proj.Defaults.Wording
	}
	return project.WordingDefaults{}
}

// close stops the plugin process, if a file started it, and keeps the parses.
func (g *grammarCheck) close() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stop != nil {
		g.stop()
		g.stop, g.transport = nil, nil
	}
	g.parses.close()
}

// key is what the findings of the run depend on, for the check cache.
func (g *grammarCheck) key() string {
	if g == nil {
		return ""
	}
	return partjoin.NUL(strconv.FormatBool(g.asked), g.parser.key, g.parser.missing)
}

// failed reports a run in which the check stopped with an error, so a file may
// lack its findings.
func (g *grammarCheck) failed() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.broken != nil
}

const grammarStopped = "the kapi-check plugin stopped with an error: "

// grammarCheckStopped reports a check in which the plugin stopped with an error,
// so the report may lack findings and is not served again.
func grammarCheckStopped(report check.Report) bool {
	return report.Execution != nil && slices.ContainsFunc(report.Execution.Analyzers, func(run check.AnalyzerExecution) bool {
		return run.ID == check.FamilyGrammar && strings.HasPrefix(run.Reason, grammarStopped)
	})
}

// GrammarNotRun returns a warning when the project turns the grammar check on and
// it did not run, for a surface that does not show the analyzers of a report.
func GrammarNotRun(report check.Report) (check.Warning, bool) {
	if report.Execution == nil {
		return check.Warning{}, false
	}
	for _, run := range report.Execution.Analyzers {
		if run.ID == check.FamilyGrammar && run.Status == check.AnalyzerDidNotRun {
			return check.Warning{
				Code: check.WarningGrammarNotRun, Source: project.RecipeFileName, Key: "defaults.wording.grammar",
				Message: "The grammar rule did not run: " + run.Reason,
			}, true
		}
	}
	return check.Warning{}, false
}

// grammarState is what the grammar check of a project depends on outside the
// project: the plugin and its model. It is empty for a manifest that does not
// turn the check on.
func grammarState(manifest []byte) string {
	if !bytes.Contains(manifest, []byte("grammar")) {
		return ""
	}
	var p struct {
		Defaults struct {
			Wording project.WordingDefaults `yaml:"wording"`
		} `yaml:"defaults"`
	}
	if err := yaml.Unmarshal(manifest, &p); err != nil || !p.Defaults.Wording.Grammar {
		return ""
	}
	parser := findGrammarParser()
	return partjoin.NUL(parser.key, parser.missing)
}

// notRun is why the check gives no findings in this run, or "".
func (g *grammarCheck) notRun() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.broken != nil {
		return grammarStopped + g.broken.Error()
	}
	return g.parser.missing
}

// grammarPoint is a point of a file, for the forms that its word rules do not
// list.
type grammarPoint struct {
	forms  *profile.UnlistedForms
	blocks map[*model.Block]bool
	// point is set when the blocks of the file are at several points.
	point *check.Point
	// source is the language of the blocks.
	source model.LocaleID
}

// grammarFinding is a finding with the point whose word rule it is about, or nil.
type grammarFinding struct {
	check.Finding
	point *check.Point
}

// pointsOf returns the points of a file whose word rules can have unlisted forms,
// or none when the check does not run.
func (g *grammarCheck) pointsOf(ctx context.Context, groups []pointGroup, source model.LocaleID) ([]grammarPoint, error) {
	if g.notRun() != "" {
		return nil, nil
	}
	var out []grammarPoint
	for _, group := range groups {
		forms, err := g.unlistedForms(ctx, group.at, source)
		if err != nil {
			return nil, err
		}
		if forms == nil {
			continue
		}
		p := grammarPoint{forms: forms, blocks: map[*model.Block]bool{}, source: source}
		for _, b := range group.blocks {
			p.blocks[b] = true
		}
		if group.apart {
			p.point = group.at.point
		}
		out = append(out, p)
	}
	return out, nil
}

// unlistedForms returns the search for the forms that the word rules at a point
// do not list. The files at one point share it.
func (g *grammarCheck) unlistedForms(ctx context.Context, at atPoint, source model.LocaleID) (*profile.UnlistedForms, error) {
	sets := at.wordRules()
	state, err := json.Marshal(sets)
	if err != nil {
		return nil, err
	}
	key := partjoin.NUL(fmt.Sprintf("%p", at.terms), string(source), string(state))
	g.mu.Lock()
	forms, known := g.forms[key]
	g.mu.Unlock()
	if known {
		return forms, nil
	}
	if at.terms != nil {
		concepts, err := at.terms.Concepts(ctx)
		if err != nil {
			return nil, fmt.Errorf("read the terms: %w", err)
		}
		sets = append(sets, profile.TermRuleSet{Rules: terms.SourceWordRules(concepts, source)})
	}
	forms = profile.NewUnlistedForms(sets)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.forms == nil {
		g.forms = map[string]*profile.UnlistedForms{}
	}
	g.forms[key] = forms
	return forms, nil
}

// grammarOptions is what the grammar rule takes from `defaults.wording`.
func grammarOptions(wording project.WordingDefaults) check.WordingOptions {
	return check.WordingOptions{People: wording.People, Things: wording.Things, Verbs: wording.Verbs}
}

// fileParses has the parse of each text of a file, so that the grammar check and
// the part of speech of the word rules need one parse of it.
type fileParses map[string][]check.GrammarWord

// check returns the findings in each block, with the outcome of the canary.
// When the check does not run, reason is why.
func (g *grammarCheck) check(blocks []*model.Block, o check.WordingOptions, points []grammarPoint, parsed fileParses) (found [][]grammarFinding, canary check.CanaryOutcome, reason string, err error) {
	canary, reason, err = g.run(o, func() error {
		found, err = g.findings(blocks, o, points, parsed)
		return err
	})
	if reason != "" || err != nil {
		return nil, canary, reason, err
	}
	return found, canary, "", nil
}

// run calls read after the canary, for a check that needs the parser. When the
// check does not run, reason is why.
func (g *grammarCheck) run(o check.WordingOptions, read func() error) (canary check.CanaryOutcome, reason string, err error) {
	if reason := g.notRun(); reason != "" {
		return canary, reason, nil
	}
	canary, err = g.probe(o)
	if err == nil && canary.Status != check.CanaryCaught && !g.asked {
		err = fmt.Errorf("it returned no finding for %q", canary.Input)
	}
	if err == nil {
		err = read()
	}
	if err == nil || g.asked || g.ctx.Err() != nil {
		return canary, "", err
	}
	g.mu.Lock()
	if g.broken == nil {
		g.broken = err
	}
	g.mu.Unlock()
	return canary, g.notRun(), nil
}

// parse returns the parse of each text, from the plugin.
func (g *grammarCheck) parse(texts []string) ([][]check.GrammarWord, error) {
	g.mu.Lock()
	if g.transport == nil {
		t, stop, err := g.parser.start(g.ctx)
		if err != nil {
			g.mu.Unlock()
			return nil, err
		}
		g.transport, g.stop = t, stop
	}
	t := g.transport
	g.mu.Unlock()
	parses, err := t.parse(texts, g.parser.model)
	if err == nil && len(parses) != len(texts) {
		err = fmt.Errorf("the plugin returned %d parses for %d blocks", len(parses), len(texts))
	}
	return parses, err
}

// probe gives the rule its canary, once for a run.
func (g *grammarCheck) probe(o check.WordingOptions) (check.CanaryOutcome, error) {
	g.mu.Lock()
	known := g.canary
	g.mu.Unlock()
	if known != nil {
		return *known, nil
	}
	outcome, err := check.Probe(check.GrammarCanaries(), "", func(b *model.Block) ([]check.Finding, error) {
		found, err := g.findings([]*model.Block{b}, o, nil, fileParses{})
		if err != nil {
			return nil, err
		}
		var out []check.Finding
		for _, f := range found[0] {
			out = append(out, f.Finding)
		}
		return out, nil
	})
	if err != nil {
		return outcome, err
	}
	g.mu.Lock()
	g.canary = &outcome
	g.mu.Unlock()
	return outcome, nil
}

// findings returns the findings in each block.
func (g *grammarCheck) findings(blocks []*model.Block, o check.WordingOptions, points []grammarPoint, parsed fileParses) ([][]grammarFinding, error) {
	rule := check.NewGrammarRule(o)
	out := make([][]grammarFinding, len(blocks))
	needsParse := func(i int, text *check.GrammarText) bool {
		return rule.Applies(text) || slices.ContainsFunc(points, func(p grammarPoint) bool { return p.blocks[blocks[i]] && p.forms.CanOccur(text) })
	}
	err := g.parseEach(blocks, needsParse, parsed, func(i int, text *check.GrammarText, words []check.GrammarWord) {
		b := blocks[i]
		for _, f := range rule.Findings(text, words) {
			out[i] = append(out[i], grammarFinding{Finding: f})
		}
		for _, p := range points {
			if !p.blocks[b] {
				continue
			}
			for _, f := range p.forms.Findings(text, b.SourceRuns(), words) {
				if _, other := profile.InOtherLanguage(b, f.Position, p.source); !other {
					out[i] = append(out[i], grammarFinding{Finding: f, point: p.point})
				}
			}
		}
	})
	return out, err
}

// parseEach calls read with the parse of each block whose text needs one, in any
// order. A text that parsed has, or an earlier run, is not parsed again.
func (g *grammarCheck) parseEach(blocks []*model.Block, needsParse func(i int, text *check.GrammarText) bool, parsed fileParses,
	read func(i int, text *check.GrammarText, words []check.GrammarWord),
) error {
	var at []int
	var texts []*check.GrammarText
	size := 0
	send := func() error {
		if len(texts) == 0 {
			return nil
		}
		request := make([]string, len(texts))
		for i, text := range texts {
			request[i] = text.Text
		}
		parses, err := g.parse(request)
		if err != nil {
			return err
		}
		for i, words := range parses {
			if err := texts[i].Check(words); err != nil {
				return fmt.Errorf("the parse does not fit the text: %w", err)
			}
			parsed[request[i]] = words
			read(at[i], texts[i], words)
		}
		g.parses.put(request, parses)
		at, texts, size = nil, nil, 0
		return nil
	}
	for i, b := range blocks {
		if !check.GrammarBlock(b) || len(model.RunsHygieneText(b.SourceRuns())) > maxGrammarText {
			continue
		}
		text := check.NewGrammarText(b.SourceRuns())
		if len(text.Text) > maxGrammarText || !needsParse(i, text) {
			continue
		}
		words, known := parsed[text.Text]
		if !known {
			words, known = g.parses.get(text.Text)
		}
		if known && text.Check(words) == nil {
			parsed[text.Text] = words
			read(i, text, words)
			continue
		}
		at, texts, size = append(at, i), append(texts, text), size+len(text.Text)
		if len(texts) == grammarBatch || size >= grammarBatchBytes {
			if err := send(); err != nil {
				return err
			}
		}
	}
	return send()
}

// grammarDiagnostics are the findings of the grammar check in one file, without
// those on words that the wording check or a word rule reports already. The other
// finding stays, because it can fail a check.
func grammarDiagnostics(found [][]grammarFinding, blocks []*model.Block, file string, reported []check.Diagnostic) []check.Diagnostic {
	var out []check.Diagnostic
	for i, findings := range found {
		for _, f := range findings {
			d := check.DiagnosticFrom(f.Finding, check.FamilyGrammar, check.Location{File: DisplayName(file), Block: blockKey(blocks[i])})
			d.Point = clonePoint(f.point)
			other := check.FamilyWording
			if f.Category == check.CategoryUnlistedForm {
				other = "terms"
			}
			if !slices.ContainsFunc(reported, func(r check.Diagnostic) bool {
				return r.Check == other && r.Location.Block == d.Location.Block && sameWords(r.Location.Anchor, d.Location.Anchor) &&
					(d.Point == nil || r.Point == nil || samePoint(r.Point, d.Point))
			}) {
				out = append(out, d)
			}
		}
	}
	return out
}

func sameWords(a, b *model.Anchor) bool {
	return a != nil && b != nil && a.Start == b.Start && a.End == b.End
}
