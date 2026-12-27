package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/redaction"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/tool"
)

// Detection backend names for RedactConfig.Detectors.
const (
	DetectRules    = "rules"    // literal terms + regex from a rules file/inline
	DetectEntities = "entities" // EntityAnnotations already on the block (from entity-extract)
)

// defaultEntityCategories are the entity categories redacted by default when
// "entities" detection is enabled. Dates, times, currencies and measurements
// are left out: they need the formatting of a language, not hiding.
var defaultEntityCategories = []string{
	redaction.CategoryPerson,
	redaction.CategoryOrg,
	redaction.CategoryProduct,
	redaction.CategoryLocation,
}

// DefaultEntityTypes are the kinds of names a redact step with entity detection
// withholds when its config lists none.
func DefaultEntityTypes() []string { return slices.Clone(defaultEntityCategories) }

// RedactConfig configures the redact tool.
type RedactConfig struct {
	Detectors   []string `json:"detectors,omitempty" schema:"title=Detectors,description=Detection backends to run: rules and/or entities"`
	RulesPath   string   `json:"rules_path,omitempty" schema:"title=Rules File,description=Path to a redaction rules YAML file,path=file"`
	Placeholder string   `json:"placeholder,omitempty" schema:"title=Placeholder Template,description=Visible stand-in template; supports {category} and {n}"`
	EntityTypes []string `json:"entity_types,omitempty" schema:"title=Entity Categories,description=Entity categories to redact: person, org, product, location, date, time, currency, measurement, role, other. Setting any enables 'entities' detection (which needs an upstream NER step such as entity-extract)."`

	// Rules supplies rules inline as an alternative (or addition) to RulesPath.
	Rules []redaction.Rule `json:"rules,omitempty" schema:"-"`

	// PolicyRules are further rules files. A host puts the rules file of the
	// project's redaction policy here when the step has rules of its own, so
	// both sets apply.
	PolicyRules []string `json:"policy_rules,omitempty" schema:"-"`

	// VaultPath, when set, switches to external mode: originals are written
	// to a sidecar [redaction.FileVault] at this path instead of riding on
	// the block as an in-process annotation. Used by extract → merge.
	VaultPath string `json:"vault_path,omitempty" schema:"-"`

	// Document names the document the blocks sit in, as the sidecar vault
	// records it beside each block ID: the project-relative, slash-separated
	// path. Block IDs repeat across files, so a vault that serves several
	// files needs it. Empty when the block IDs name the content alone.
	Document string `json:"document,omitempty" schema:"-"`

	// SourceLocale is recorded with each stored value; informational.
	SourceLocale model.LocaleID `json:"source_locale,omitempty" schema:"-"`

	// WholeBlock redacts every block, translatable or not, and each target
	// locale's runs beside the source. A run whose next tool reads the whole
	// block (term extraction, voice inference, a check that reads the
	// translation) needs it; unredact restores both sides.
	WholeBlock bool `json:"whole_block,omitempty" schema:"-"`
}

// ToolName returns the tool name this config applies to.
func (c *RedactConfig) ToolName() string { return "redact" }

// Reset restores default values.
func (c *RedactConfig) Reset() {
	c.Detectors = []string{DetectRules}
	c.RulesPath = ""
	c.Placeholder = redaction.DefaultPlaceholder
	c.EntityTypes = nil
	c.Rules = nil
	c.PolicyRules = nil
	c.VaultPath = ""
	c.Document = ""
	c.SourceLocale = ""
	c.WholeBlock = false
}

// Validate checks configuration validity.
func (c *RedactConfig) Validate() error {
	for _, d := range c.Detectors {
		switch d {
		case DetectRules, DetectEntities:
		default:
			return fmt.Errorf("redact: unknown detector %q (expected %q or %q)", d, DetectRules, DetectEntities)
		}
	}
	for _, et := range c.EntityTypes {
		if _, ok := redaction.NormalizeEntityCategory(et); !ok {
			return fmt.Errorf("redact: unknown entity category %q (expected one of: %s)", et, strings.Join(redaction.EntityCategories, ", "))
		}
	}
	return nil
}

// DetectsEntities reports whether the config selects the entity detector: by name
// in Detectors, or by naming entity categories to redact (e.g. "redact dates").
// When true, redact needs an upstream entity overlay (see ResolveRedactContract).
// It is the one place that decides, for the tool and for a host.
func (c *RedactConfig) DetectsEntities() bool {
	return slices.Contains(c.Detectors, DetectEntities) || len(c.EntityTypes) > 0
}

// HasRules reports whether the config selects the rule detector, by name or by
// default, and gives it rules: inline or in a rules file. It does not read the
// file, which can be missing or hold no rules (NewRedactFromConfig).
func (c *RedactConfig) HasRules() bool {
	if len(c.Detectors) > 0 && !slices.Contains(c.Detectors, DetectRules) {
		return false
	}
	return c.RulesPath != "" || len(c.Rules) > 0 || len(c.PolicyRules) > 0
}

// ErrNoRedactRules is the error for a redact step that has neither rules nor
// entity detection. It would withhold nothing, and the step after it would
// read every value.
var ErrNoRedactRules = errors.New("the redact step has no rules, so it would withhold nothing. Set rules_path to a rules file, list the rules under rules, or set entity_types to the kinds of names to withhold")

// EmptyRulesError is the error for a redact step whose rules files hold no
// rules.
type EmptyRulesError struct {
	// Paths are the rules files that were read.
	Paths []string
}

func (e *EmptyRulesError) Error() string {
	return "the redaction rules file " + strings.Join(e.Paths, " and ") + " has no rules, so nothing would be withheld. Add at least one entry under rules"
}

// RedactSchema returns the auto-generated schema for the redact tool.
func RedactSchema() *schema.ComponentSchema {
	return schema.FromStruct(&RedactConfig{}, schema.ToolMeta{
		ID:          "redact",
		Category:    schema.CategoryTextProcessing,
		DisplayName: "Redact",
		Description: "Replace sensitive spans with protected placeholders before processing",
		Tags:        []string{"security", "redaction"},
		Cardinality: schema.Monolingual,
		// The redacted content is the result, so `kapi exec redact` needs
		// somewhere to put it. Without WritesOutput the command has no -o.
		WritesOutput: true,
		// Recoverable transformer (AD-006): vaults the originals it removes and
		// restores them via unredact, so the placement pass holds it to the
		// remote-egress rule.
		Recoverable: true,
		// Transformer: rewrites the source. Optionally upgrades on an entity
		// overlay; emits the rewritten source plus the in-process secret
		// annotation that unredact restores from.
		Consumes: []schema.IOPort{{Type: string(model.OverlayEntity), Side: model.SideSource, Optional: true}},
		Produces: []schema.IOPort{
			schema.Port(schema.PortSource, model.SideSource),
			schema.Port(redaction.SecretAnnotationKey, model.SideSource),
		},
	})
}

// ResolveRedactContract refines redact's IO contract from its config. When
// entity detection is enabled (the "entities" detector, or any entityTypes set),
// the upstream entity overlay becomes a required input. A flow that redacts
// entities with no producer of them upstream then fails data-flow validation,
// where it would otherwise redact nothing and send the content on. A producer is
// a step such as entity-extract, or a store or interchange source that carries
// entities. With rule-based detection alone, redact reads no upstream port.
// A config with neither rules nor entity detection withholds nothing, and the
// contract is marked so (ToolInfo.WithholdsNothing).
// Registered via ToolRegistry.SetContractResolver.
func ResolveRedactContract(config map[string]any, base registry.ToolInfo) registry.ToolInfo {
	var cfg RedactConfig
	if err := schema.ApplyConfig(config, &cfg); err != nil {
		return base
	}
	if !cfg.DetectsEntities() {
		base.WithholdsNothing = !cfg.HasRules()
		return base
	}
	consumes := make([]schema.IOPort, len(base.Consumes))
	copy(consumes, base.Consumes)
	for i := range consumes {
		if consumes[i].Type == string(model.OverlayEntity) && consumes[i].Side == model.SideSource {
			consumes[i].Optional = false
		}
	}
	base.Consumes = consumes
	return base
}

// RedactTool replaces sensitive source spans with protected redaction
// placeholders and keeps the originals on this machine: on the block
// (in-process) or in a sidecar vault (external). It never emits the original
// value into the rewritten content.
type RedactTool struct {
	*tool.BaseTool
	cfg         *RedactConfig
	rules       redaction.Detector // compiled rule detector; nil when unused
	ruleCount   int                // rules the detector was compiled from
	useEntities bool
	entityCats  map[string]bool
	opts        redaction.RedactOptions
	vault       *redaction.FileVault // non-nil in external mode
	// egress is the policy the tool applies, for the strings of a provider
	// request beside the block (redaction.Egress).
	egress *redaction.Policy
	// policy is what the tool leaves on each block it reads in-process, so
	// the provider requests that carry the block are redacted the same way.
	// Nil in external mode, where the block goes to a file rather than to a
	// provider.
	policy *redaction.Policy
	// found keeps the values the entity detector withheld, which the policy
	// looks for in the rest of a request. Nil without entity detection.
	found *redaction.FoundValues
	// read counts the texts the tool has read in each document (placeOf).
	readMu sync.Mutex
	read   map[string]int
}

// NewRedactFromConfig builds a redact tool from a config map. A config with
// nothing to withhold is an error (RedactTool.CheckWithholds).
func NewRedactFromConfig(config map[string]any, targetLang string) (tool.Tool, error) {
	var cfg RedactConfig
	if err := schema.ApplyConfig(config, &cfg); err != nil {
		return nil, fmt.Errorf("redact config: %w", err)
	}
	if len(cfg.Detectors) == 0 {
		cfg.Detectors = []string{DetectRules}
	}
	t, err := NewRedactTool(&cfg)
	if err != nil {
		return nil, err
	}
	if err := t.CheckWithholds(); err != nil {
		return nil, err
	}
	return t, nil
}

// CheckWithholds returns an error when the tool has neither rules nor entity
// detection, so it would pass every value on: ErrNoRedactRules, or an
// *EmptyRulesError when its rules files hold no rules.
func (t *RedactTool) CheckWithholds() error {
	if t.useEntities || t.ruleCount > 0 {
		return nil
	}
	if t.cfg.HasRules() {
		return &EmptyRulesError{Paths: t.cfg.rulesFiles()}
	}
	return ErrNoRedactRules
}

// rulesFiles are the rules files the config reads, in order.
func (c *RedactConfig) rulesFiles() []string {
	var files []string
	for _, path := range append([]string{c.RulesPath}, c.PolicyRules...) {
		if path != "" && !slices.Contains(files, path) {
			files = append(files, path)
		}
	}
	return files
}

// NewRedactTool builds a redact tool, compiling rules and opening the sidecar
// vault if configured. It accepts a config without rules; a caller that sends
// the content on or writes it to a file calls CheckWithholds.
func NewRedactTool(cfg *RedactConfig) (*RedactTool, error) {
	if cfg.Placeholder == "" {
		cfg.Placeholder = redaction.DefaultPlaceholder
	}

	t := &RedactTool{
		cfg:         cfg,
		useEntities: cfg.DetectsEntities(),
		entityCats:  map[string]bool{},
		opts:        redaction.RedactOptions{Placeholder: cfg.Placeholder},
	}

	if slices.Contains(cfg.Detectors, DetectRules) {
		rules := slices.Clone(cfg.Rules)
		for _, path := range cfg.rulesFiles() {
			rf, err := redaction.LoadRulesFile(path)
			if err != nil {
				return nil, err
			}
			rules = append(rules, rf.Rules...)
			if t.opts.Placeholder == redaction.DefaultPlaceholder && rf.Placeholder != "" {
				t.opts.Placeholder = rf.Placeholder
			}
		}
		det, err := redaction.NewRuleDetector(rules)
		if err != nil {
			return nil, err
		}
		t.rules, t.ruleCount = det, len(rules)
	}

	cats := cfg.EntityTypes
	if len(cats) == 0 {
		cats = defaultEntityCategories
	}
	for _, c := range cats {
		// Normalize so "Dates"/"organization"/"entity:person" all map to a
		// canonical category; unknown names are rejected by Validate upstream.
		if canon, ok := redaction.NormalizeEntityCategory(c); ok {
			t.entityCats[canon] = true
		}
	}

	t.egress = &redaction.Policy{Options: t.opts, Locale: cfg.SourceLocale, Entities: t.useEntities}
	var dets redaction.Detectors
	if t.rules != nil {
		dets = append(dets, t.rules)
	}
	if t.useEntities {
		t.found = &redaction.FoundValues{}
		dets = append(dets, t.found)
	}
	switch len(dets) {
	case 0:
	case 1:
		t.egress.Detector = dets[0]
	default:
		t.egress.Detector = dets
	}
	if cfg.VaultPath != "" {
		v, err := redaction.OpenFileVault(cfg.VaultPath)
		if err != nil {
			// A caller that knows which vault this is names its own command
			// (redaction.WithRun replaces this sentence).
			return nil, redaction.WithRun(err, "Move it aside and run the redaction again to write a new one.")
		}
		t.vault = v
	} else {
		t.policy = t.egress
	}

	base := &tool.BaseTool{
		ToolName:        "redact",
		ToolDescription: "Replaces sensitive spans with protected placeholders before processing",
		Cfg:             cfg,
	}
	// Transform producer: redact detects sensitive spans and returns an edit
	// plan with the redacted runs, the span mapping and the originals to vault.
	// The framework applier rewrites the source, rebases surviving overlays, and
	// hands the secrets to VaultSecrets atomically. A later unredact restores the
	// originals from the recovery record.
	base.Transform = t.transform
	base.VaultSecrets = t.vaultSecrets
	t.BaseTool = base
	return t, nil
}

// Process runs the streaming transform over each part (ApplyContext), then
// flushes the sidecar vault (if any) once the input is drained.
func (t *RedactTool) Process(ctx context.Context, in <-chan *model.Part, out chan<- *model.Part) error {
	tool.Withholds(ctx)
	if err := t.ValidateHandlers(); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case part, ok := <-in:
			if !ok {
				return t.Flush()
			}
			result, err := t.ApplyContext(ctx, part)
			if err != nil {
				return err
			}
			if result == nil {
				continue
			}
			select {
			case out <- result:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}

// Policy returns the policy the tool applies: its rule detector and its
// placeholder options. A route that redacts blocks into a sidecar vault and
// then sends them to a provider binds it to the blocks itself.
func (t *RedactTool) Policy() *redaction.Policy { return t.egress }

// Apply is ApplyContext with no deadline.
func (t *RedactTool) Apply(part *model.Part) (*model.Part, error) {
	return t.ApplyContext(context.Background(), part)
}

// ApplyContext redacts one part. In-process, it first leaves the tool's
// policy on the block, whether or not the block holds a value to withhold:
// a block with none still travels with term rules, a voice profile or a
// prior version that may hold one.
func (t *RedactTool) ApplyContext(ctx context.Context, part *model.Part) (*model.Part, error) {
	t.bind(ctx, part)
	return t.BaseTool.ApplyContext(ctx, part)
}

// bind leaves the tool's policy on the block part holds, in its redaction
// entry, with the block's place in its document.
func (t *RedactTool) bind(ctx context.Context, part *model.Part) {
	if t.policy == nil || part == nil {
		return
	}
	b, ok := part.Resource.(*model.Block)
	if !ok || b == nil {
		return
	}
	// An entry an earlier redact step left keeps the values it withheld, so
	// unredact still restores them. Its policy keeps the earlier step's rules
	// in force beside this step's, for the rest of every request.
	if ann, ok := model.AnnoAs[*redaction.SecretAnnotation](b, redaction.SecretAnnotationKey); ok && ann != nil {
		ann.Policy = unionPolicy(ann.Policy, t.policy)
		return
	}
	b.SetAnno(redaction.SecretAnnotationKey, &redaction.SecretAnnotation{Policy: t.policy, Place: t.placeOf(ctx)})
}

// placeOf counts the block a call reads in its document. One tool can read
// several documents at once, so it counts each on its own.
func (t *RedactTool) placeOf(ctx context.Context) redaction.Place {
	doc := blockstore.SourceRel(ctx)
	if doc == "" {
		doc = t.cfg.Document
	}
	t.readMu.Lock()
	defer t.readMu.Unlock()
	if t.read == nil {
		t.read = map[string]int{}
	}
	t.read[doc]++
	return redaction.Place{Doc: doc, Number: t.read[doc]}
}

// Flush persists the sidecar vault, if the tool is in external mode. Callers
// that drive the tool via Apply directly (rather than Process) must call Flush
// when done.
func (t *RedactTool) Flush() error {
	if t.vault != nil {
		return t.vault.Flush()
	}
	return nil
}

// transform is the read-only edit producer: it detects sensitive spans and
// returns the redacted runs, the span mapping and the originals to vault. The
// applier rebases the surviving source overlays by that mapping. A term tag
// outside the redacted spans follows the rewrite. A span that overlaps a
// redaction is dropped, the entity spans redact read included.
func (t *RedactTool) transform(v tool.BlockView) (tool.EditPlan, error) {
	// A block the format reads as not translatable is left alone unless the
	// whole block is asked for. A block a context file keeps as written is
	// content all the same: it is not owed a translation, and it is redacted.
	if !v.Translatable() && !t.cfg.WholeBlock && v.Property(model.PropKeptAsWritten) != "1" {
		return tool.EditPlan{}, nil
	}
	var plan tool.EditPlan
	look := t.lookFor(v)
	newRuns, records, edits, err := t.redactRuns(v, v.SourceRuns(), v.SourceLocale(), look, t.opts)
	look.at = nil
	if err != nil {
		return tool.EditPlan{}, err
	}
	if len(records) > 0 {
		plan.NewRuns, plan.Edits = newRuns, edits
		plan.Secrets = appendSecrets(plan.Secrets, records, "")
	}
	if t.cfg.WholeBlock {
		known := records
		for _, locale := range v.TargetLocales() {
			// A token of its own per locale, so a target's originals never
			// share a key with the source's on the block.
			opts := t.opts
			opts.TokenPrefix = tokenPrefix(opts) + string(locale) + "-"
			opts.Known = known
			tr, recs, _, err := t.redactRuns(v, v.TargetRuns(locale), locale, look, opts)
			if err != nil {
				return tool.EditPlan{}, err
			}
			if len(recs) > 0 {
				plan.SetTarget(locale, tr)
				plan.Secrets = appendSecrets(plan.Secrets, recs, locale)
				known = slices.Concat(known, recs)
			}
		}
	}
	return plan, nil
}

func tokenPrefix(opts redaction.RedactOptions) string {
	if opts.TokenPrefix == "" {
		return redaction.DefaultTokenPrefix
	}
	return opts.TokenPrefix
}

// unionPolicy returns a policy that detects what both earlier and later do,
// rendered with later's placeholder options. Either may be nil.
func unionPolicy(earlier, later *redaction.Policy) *redaction.Policy {
	if earlier == nil || earlier == later {
		return later
	}
	if later == nil {
		return earlier
	}
	var dets redaction.Detectors
	for _, d := range []redaction.Detector{earlier.Detector, later.Detector} {
		if d != nil {
			dets = append(dets, d)
		}
	}
	union := &redaction.Policy{Options: later.Options, Locale: later.Locale, Entities: earlier.Entities || later.Entities}
	switch len(dets) {
	case 1:
		union.Detector = dets[0]
	case 2:
		union.Detector = dets
	}
	return union
}

// continueEntry returns opts set to continue the sequence the block's
// redaction entry holds: an earlier redact step over the same block numbered
// its tokens from 1 under the same prefix, and a token that shared a key or a
// visible token with one of its values would overwrite it.
func continueEntry(v tool.BlockView, opts redaction.RedactOptions) redaction.RedactOptions {
	entry, ok := v.Annotations()[redaction.SecretAnnotationKey].(*redaction.SecretAnnotation)
	if !ok || entry == nil || len(entry.Values) == 0 {
		return opts
	}
	prefix := tokenPrefix(opts)
	for tok, val := range entry.Values {
		if rest, ok := strings.CutPrefix(tok, prefix); ok {
			if n, err := strconv.Atoi(rest); err == nil && n > opts.After {
				opts.After = n
			}
		}
		if val.Disp != "" {
			opts.Taken = append(opts.Taken, val.Disp)
		}
	}
	return opts
}

// redactRuns detects the sensitive spans in one run sequence and returns the
// redacted runs with what they withheld, and the edits that map the old text
// to the new. Detection reads the sequence's own text runs, the coordinates
// redaction.Redact carves in, and each plural form and select case is
// redacted the same way under a token prefix of its own. A sequence holding a
// plural or a select reports one edit over its whole text, since the text of
// a form has no position in the sequence's own.
func (t *RedactTool) redactRuns(v tool.BlockView, runs []model.Run, locale model.LocaleID, look lookout, opts redaction.RedactOptions) ([]model.Run, []redaction.Redacted, []model.RunEdit, error) {
	if len(runs) == 0 {
		return nil, nil, nil, nil
	}
	var matches []redaction.Match
	if look.hold != "" {
		if text := redaction.TextOf(runs); strings.TrimSpace(text) != "" {
			matches = []redaction.Match{{End: len(text), Category: look.category, Original: text}}
		}
	} else {
		ms, err := redaction.DetectRuns(v.Context(), look.detector, runs, locale)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("redact: %w", err)
		}
		matches = redaction.NormalizeMatches(slices.Concat(ms, look.at))
	}
	look.at = nil
	out, records, edits := runs, []redaction.Redacted(nil), []model.RunEdit(nil)
	if len(matches) > 0 {
		out, records, edits = redaction.Redact(runs, matches, continueEntry(v, opts))
	}
	if !model.HasStructuredRuns(out) {
		if len(records) == 0 {
			return nil, nil, nil, nil
		}
		return out, records, edits, nil
	}
	tree := slices.Clone(out)
	for i, r := range tree {
		prefix := fmt.Sprintf("%s%d.", tokenPrefix(opts), i)
		switch {
		case r.Plural != nil:
			forms := make(map[model.PluralForm][]model.Run, len(r.Plural.Forms))
			for form, fr := range r.Plural.Forms {
				fopts := opts
				fopts.TokenPrefix = prefix + string(form) + "-"
				nr, recs, _, err := t.redactRuns(v, fr, locale, look, fopts)
				if err != nil {
					return nil, nil, nil, err
				}
				if len(recs) == 0 {
					nr = fr
				}
				forms[form] = nr
				records = append(records, recs...)
			}
			tree[i] = model.Run{Plural: &model.PluralRun{Pivot: r.Plural.Pivot, Forms: forms}}
		case r.Select != nil:
			cases := make(map[string][]model.Run, len(r.Select.Cases))
			for key, cr := range r.Select.Cases {
				copts := opts
				copts.TokenPrefix = prefix + key + "-"
				nr, recs, _, err := t.redactRuns(v, cr, locale, look, copts)
				if err != nil {
					return nil, nil, nil, err
				}
				if len(recs) == 0 {
					nr = cr
				}
				cases[key] = nr
				records = append(records, recs...)
			}
			tree[i] = model.Run{Select: &model.SelectRun{Pivot: r.Select.Pivot, Cases: cases}}
		}
	}
	if len(records) == 0 {
		return nil, nil, nil, nil
	}
	return tree, records, tool.FullSpanEdit(runs, tree), nil
}

// appendSecrets adds the originals redaction withheld from one edition:
// locale names the target, empty for the source.
func appendSecrets(secrets []tool.Secret, records []redaction.Redacted, locale model.LocaleID) []tool.Secret {
	for _, r := range records {
		secrets = append(secrets, tool.Secret{Token: r.Token, Category: r.Category, Disp: r.Disp, Original: r.Original, Whole: r.Whole, Locale: locale})
	}
	return secrets
}

// vaultSecrets is the applier's secret sink: it persists the recovery records
// to the sidecar vault in external mode, or to an in-process SecretAnnotation
// on the block otherwise. The annotation is the on-block recovery record a
// later unredact reads to restore originals, with each edition as redact read
// it, so unredact can put an edition nothing changed back as it was. The
// applier calls it before the rewrite lands, so a vault failure aborts the
// transform fail-closed.
func (t *RedactTool) vaultSecrets(v tool.BlockView, secrets []tool.Secret) error {
	hold := t.lookFor(v).hold
	if t.useEntities {
		// The hold has the place of the mark from here on.
		v.RemoveAnnotation(redaction.EntitiesUnreadKey)
	}
	toValue := func(s tool.Secret) redaction.RedactedValue {
		locale := s.Locale
		if locale.IsEmpty() {
			locale = v.SourceLocale()
		}
		return redaction.RedactedValue{
			Token:    s.Token,
			Category: s.Category,
			Disp:     s.Disp,
			Original: s.Original,
			Whole:    s.Whole,
			Locale:   locale,
			Doc:      t.cfg.Document,
			BlockID:  v.ID(),
		}
	}
	if t.vault != nil {
		for _, s := range secrets {
			if err := t.vault.Put(toValue(s)); err != nil {
				return err
			}
		}
		return nil
	}
	// The entry bind left on the block holds the policy, and any value an
	// earlier redact step withheld. Source keeps the runs the first step read,
	// which is what the block reads once both steps are undone.
	ann, ok := v.Annotations()[redaction.SecretAnnotationKey].(*redaction.SecretAnnotation)
	if !ok || ann == nil {
		ann = &redaction.SecretAnnotation{Policy: t.policy}
	}
	if ann.Values == nil {
		ann.Values = make(map[string]redaction.RedactedValue, len(secrets))
	}
	ann.Hold = cmp.Or(ann.Hold, hold)
	for _, s := range secrets {
		ann.Values[s.Token] = toValue(s)
		if s.Locale.IsEmpty() {
			if ann.Source == nil {
				ann.Source = slices.Clone(v.SourceRuns())
			}
			continue
		}
		if ann.Targets == nil {
			ann.Targets = map[model.LocaleID]model.Edition{}
		}
		if _, seen := ann.Targets[s.Locale]; !seen {
			if ed := v.Target(s.Locale); ed != nil {
				read := *ed
				read.Runs = slices.Clone(ed.Runs)
				ann.Targets[s.Locale] = read
			}
		}
	}
	v.Annotate(redaction.SecretAnnotationKey, ann)
	return nil
}

// A lookout is what the redact step looks for in the texts of one block.
type lookout struct {
	// detector finds the values the rules name, and the names of the block's
	// entities wherever a text of the block writes them.
	detector redaction.Detector
	// at are the entities where the extractor placed them, in the source's own
	// text. Entity overlays anchor to that text, so they hold there only.
	at []redaction.Match
	// hold is set when nothing says which part to withhold: an entity step did
	// not look at the block, or named an entity its source writes in no form.
	// Each text of the block is then withheld whole, under category.
	hold     redaction.HoldReason
	category string
}

// lookFor returns what the redact step looks for in the block: the rules, and
// the block's entities of the configured categories. It adds each entity's name
// to the values the policy looks for in the rest of a request: as the extractor
// writes it, and as the text does.
func (t *RedactTool) lookFor(v tool.BlockView) lookout {
	look := lookout{detector: t.rules}
	if !t.useEntities {
		return look
	}
	runs, named := v.SourceRuns(), &redaction.FoundValues{}
	look.detector = redaction.Detectors{t.rules, named}
	if _, unread := v.Annotations()[redaction.EntitiesUnreadKey]; unread {
		look.hold, look.category = redaction.HoldUnread, redaction.CategoryOther
	}
	for _, span := range v.OverlaySpans(model.OverlayEntity) {
		ea, ok := span.Value.(*model.EntityAnnotation)
		if !ok {
			continue
		}
		cat := entityCategory(ea.Type)
		if !t.entityCats[cat] {
			continue
		}
		from, to := span.Range.ByteSpan(runs)
		name := ea.Text
		if strings.TrimSpace(name) == "" {
			name = model.RunsText(runs)[from:to]
		}
		values := valuesInForms(runs, name)
		if start, end, ok := redaction.LocateNear(runs, name, from, to); ok {
			look.at = append(look.at, redaction.Match{Start: start, End: end, Category: cat, Original: redaction.TextOf(runs)[start:end]})
			values = append(values, redaction.ValuesAt(runs, start, end)...)
		}
		if len(values) == 0 && !withheldEarlier(v, name) {
			look.hold, look.category = redaction.HoldUnplaced, cat
		}
		for _, value := range append(values, name) {
			named.Add(value, cat)
			t.found.Add(value, cat)
		}
	}
	return look
}

// withheldEarlier reports whether an earlier redact step over the block withheld
// value, which is why its text no longer writes it.
func withheldEarlier(v tool.BlockView, value string) bool {
	entry, ok := v.Annotations()[redaction.SecretAnnotationKey].(*redaction.SecretAnnotation)
	if !ok || entry == nil {
		return false
	}
	for _, held := range entry.Values {
		if _, _, ok := redaction.Locate([]model.Run{model.TextR(held.Value())}, value); ok {
			return true
		}
	}
	return false
}

// valuesInForms returns how the plural forms and the select cases of runs write
// value, for those that do.
func valuesInForms(runs []model.Run, value string) []string {
	var out []string
	in := func(form []model.Run) {
		if start, end, ok := redaction.Locate(form, value); ok {
			out = append(out, redaction.ValuesAt(form, start, end)...)
		}
		out = append(out, valuesInForms(form, value)...)
	}
	for _, r := range runs {
		if r.Plural != nil {
			for _, form := range r.Plural.Forms {
				in(form)
			}
		}
		if r.Select != nil {
			for _, form := range r.Select.Cases {
				in(form)
			}
		}
	}
	return out
}

// entityCategory maps a model.EntityType to a bare redaction category.
func entityCategory(t model.EntityType) string {
	bare := strings.TrimPrefix(string(t), model.EntityPrefix)
	if bare == "organization" {
		return redaction.CategoryOrg
	}
	return bare
}
