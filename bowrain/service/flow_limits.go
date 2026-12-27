package service

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/schema"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
)

// A flow on the server is written by a member of a workspace and runs in the
// server's process, beside every other workspace. The tools come from the
// framework, where the person who writes a flow and the machine it runs on are
// the same, so some of them start a program, read a file or call an address
// that the flow gives. The limits below hold for each step of a flow here:
//
//   - the tool is on the list,
//   - each setting is one the tool's schema shows, and no file, or one listed
//     beside the tool, and its value is within the tool's limits,
//   - a provider the step chooses is a public service that takes a key.
//
// Everything else is refused, a tool or a setting added later included, until
// somebody puts it on the list. CheckFlow applies the limits when a flow is
// saved and before a run reads content, and newTool to every tool that is
// built.

// toolLimits are the limits of one tool's settings.
type toolLimits struct {
	// extra are settings a step may give besides those the schema shows.
	extra []string
	// without are settings the schema shows and the server does not take.
	without []string
	// values are the only values a setting takes. The empty text is the tool's
	// own default.
	values map[string][]string
	// most is the largest value a setting takes.
	most map[string]float64
	// length is the largest number of bytes of a setting's text, where the
	// tool writes the text again and again.
	length map[string]int
}

// maxSettingText is the largest number of bytes of a text in a setting, and
// maxPatternText and maxPatternGroups the largest pattern in a list of rules. A
// match keeps the place of each group, so a pattern of many groups takes much
// memory in a long text.
const (
	maxSettingText   = 20_000
	maxPatternText   = 1000
	maxPatternGroups = 20
)

// serverTools are the tools a flow may use on the server.
var serverTools = map[registry.ToolID]toolLimits{
	"batch":               {},
	"case-transform":      {},
	"create-target":       {},
	"diff-leverage":       {},
	"dnt-check":           {extra: []string{"term_rules"}},
	"encoding-detect":     {},
	"entity-extract":      {},
	"inline-codes-remove": {},
	"placeholder-check":   {},
	"properties-set":      {},
	"pseudo-translate":    {extra: []string{"term_rules"}, most: map[string]float64{"expansion_percent": 1000}},
	"qa":                  {extra: []string{"check_placeholders", "patterns"}},
	"recycle":             {extra: []string{"term_rules"}},
	"redact":              {extra: []string{"rules", "whole_block"}, length: map[string]int{"placeholder": 100}},
	"remove-target":       {},
	"review":              {extra: []string{"term_rules"}},
	"search-replace":      {extra: []string{"pairs"}},
	// The engine that asks a model gets no provider from the platform, so a run
	// here could neither pay for it nor count it.
	"segmentation": {
		extra:   []string{"rules"},
		without: []string{"credential", "instruction", "max_chunk_runes", "model", "provider"},
		values:  map[string][]string{"engine": {"", "srx", "uax29"}},
	},
	"span-classify":      {},
	"tag-protect":        {},
	"term-check":         {extra: []string{"term_rules"}},
	"term-extract":       {},
	"translate":          {extra: []string{"batch_size", "dnt", "term_rules"}},
	"translate-after":    {},
	"unredact":           {},
	"voice-check":        {},
	"voice-infer":        {},
	"voice-vocab-check":  {},
	"whitespace-correct": {},
	"xml-validation":     {},
}

// languageSettings are the settings any step may give.
var languageSettings = []string{"source_locale", "target_locale"}

// stepProviders are the AI providers a step may choose for itself, with a key
// of its own. The others start a program (claude-code), call the machine they
// run on (ollama), need an address (azureopenai) or use the server's own cloud
// account (bedrock). A step without a provider uses the one the platform or
// the workspace has set up, whichever that is.
var stepProviders = []aiprovider.ProviderID{
	aiprovider.Anthropic,
	aiprovider.OpenAI,
	aiprovider.Gemini,
	aiprovider.Demo,
	aiprovider.PseudoAI,
}

// modelName is the shape of a model's name. Some providers put the name into
// the address they call, so nothing else may stand in it.
var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@-]*$`)

// RunsOnServer reports whether a flow on the server may use the tool.
func RunsOnServer(name registry.ToolID) bool {
	_, ok := serverTools[name]
	return ok
}

// maxFlowSteps is the largest number of tools in a flow on the server. Every
// step of a pass holds content in memory at the same time.
const maxFlowSteps = 50

// CheckFlow refuses a flow with a step that is outside the server's limits.
func (s *FlowService) CheckFlow(def *flow.FlowDefinition) error {
	steps := 0
	for _, n := range def.Nodes {
		if n.Type != flow.NodeTool {
			continue
		}
		if steps++; steps > maxFlowSteps {
			return refusal.Newf("a flow on the server has at most %d steps", maxFlowSteps)
		}
		if err := s.checkStep(registry.ToolID(n.Name), n.Config); err != nil {
			return err
		}
	}
	return nil
}

// checkStep refuses a tool, a setting or a value that is outside the server's
// limits.
func (s *FlowService) checkStep(name registry.ToolID, config map[string]any) error {
	limits, ok := s.tools[name]
	if !ok {
		if s.toolReg != nil && s.toolReg.Has(name) {
			return refusal.Newf("the tool %q cannot run on the server; run it with kapi", name)
		}
		return refusal.Newf("unknown tool %q", name)
	}
	var shown map[string]schema.PropertySchema
	if s.toolReg != nil {
		if sch := s.toolReg.Schema(name); sch != nil {
			shown = sch.Properties
		}
	}
	for _, key := range slices.Sorted(maps.Keys(config)) {
		if slices.Contains(limits.extra, key) || slices.Contains(languageSettings, key) {
			if !patternsFit(config[key]) {
				return refusal.Newf("a text in the setting %q of the tool %q is too long, or a pattern has more than %d groups", key, name, maxPatternGroups)
			}
			continue
		}
		prop, ok := shown[key]
		if !ok || slices.Contains(limits.without, key) {
			return refusal.Newf("the tool %q has no setting %q on the server", name, key)
		}
		if prop.PathInfo != nil {
			return refusal.Newf("the setting %q of the tool %q is a file, and a flow on the server cannot use files", key, name)
		}
		if err := s.checkValue(name, limits, key, config[key]); err != nil {
			return err
		}
	}
	return nil
}

// patternsFit reports whether each text in a list of rules, as a request gives
// it, is within the limits of a pattern.
func patternsFit(value any) bool {
	switch v := value.(type) {
	case string:
		return len(v) <= maxPatternText && strings.Count(v, "(") <= maxPatternGroups
	case []any:
		return !slices.ContainsFunc(v, func(e any) bool { return !patternsFit(e) })
	case map[string]any:
		for _, e := range v {
			if !patternsFit(e) {
				return false
			}
		}
	}
	return true
}

func (s *FlowService) checkValue(name registry.ToolID, limits toolLimits, key string, value any) error {
	if text, ok := value.(string); ok {
		length := maxSettingText
		if n, ok := limits.length[key]; ok {
			length = n
		}
		if len(text) > length {
			return refusal.Newf("the setting %q of the tool %q is longer than %d characters", key, name, length)
		}
	}
	if most, ok := limits.most[key]; ok {
		n, isNumber := number(value)
		if !isNumber || n > most {
			return refusal.Newf("the setting %q of the tool %q is a number up to %v", key, name, most)
		}
		return nil
	}
	allowed, limited := limits.values[key]
	if !limited && key != "provider" && key != "model" {
		return nil
	}
	text, ok := value.(string)
	if !ok {
		return refusal.Newf("the setting %q of the tool %q is a text", key, name)
	}
	switch {
	case limited:
		if !slices.Contains(allowed, text) {
			return refusal.Newf("the setting %q of the tool %q cannot be %q on the server", key, name, text)
		}
	case text == "":
		// The provider and the model of the workspace.
	case key == "provider":
		if !slices.Contains(s.stepProviders, aiprovider.ProviderID(text)) {
			return refusal.Newf("a flow on the server cannot use the provider %q; leave the provider out to use the one of your workspace", text)
		}
	case !modelName.MatchString(text) || strings.Contains(text, ".."):
		return refusal.Newf("%q is not the name of a model", text)
	}
	return nil
}

// number is a setting's value as a number: a JSON number of a request, or a Go
// one of a definition built in code.
func number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}

// ServerToolSchema returns the JSON schema of a tool, as raw, without the
// settings and the choices a flow on the server cannot use. The step form of
// the flow editor is drawn from it. It returns nil for a tool the server does
// not run.
func ServerToolSchema(name registry.ToolID, sch *schema.ComponentSchema, raw []byte) ([]byte, error) {
	limits, ok := serverTools[name]
	if !ok {
		return nil, nil
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("schema of %s: %w", name, err)
	}
	hidden := func(key string) bool {
		return sch.Properties[key].PathInfo != nil || slices.Contains(limits.without, key)
	}
	props, _ := doc["properties"].(map[string]any)
	for key, p := range props {
		if hidden(key) {
			delete(props, key)
			continue
		}
		prop, ok := p.(map[string]any)
		if !ok {
			continue
		}
		if most, ok := limits.most[key]; ok {
			prop["maximum"] = most
		}
		if values, ok := limits.values[key]; ok {
			keepOptions(prop, values)
		} else if key == "provider" {
			values := make([]string, len(stepProviders))
			for i, id := range stepProviders {
				values[i] = string(id)
			}
			keepOptions(prop, append(values, ""))
		}
	}
	groups, _ := doc["ui:groups"].([]any)
	for _, g := range groups {
		if group, ok := g.(map[string]any); ok {
			if fields, ok := group["fields"].([]any); ok {
				group["fields"] = slices.DeleteFunc(fields, func(f any) bool {
					key, _ := f.(string)
					return hidden(key)
				})
			}
		}
	}
	return json.Marshal(doc)
}

// keepOptions leaves the choices of a setting that are in values.
func keepOptions(prop map[string]any, values []string) {
	options, _ := prop["options"].([]any)
	if options == nil {
		return
	}
	prop["options"] = slices.DeleteFunc(options, func(o any) bool {
		item, _ := o.(map[string]any)
		value, _ := item["value"].(string)
		return !slices.Contains(values, value)
	})
}
