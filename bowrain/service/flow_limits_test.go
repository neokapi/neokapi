package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	aitools "github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/schema"
	libtools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/host/flowdef"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newLimitsFixture is a flow service with the tools the platform server
// registers and no store: a refusal comes before anything is read.
func newLimitsFixture() *FlowService {
	reg := registry.NewToolRegistry()
	libtools.RegisterAll(reg)
	aitools.RegisterAll(reg)
	return NewFlowService(nil, nil, reg)
}

func oneStepFlow(tool string, config map[string]any) *flow.FlowDefinition {
	return &flow.FlowDefinition{
		ID: "f", Name: "F",
		Nodes: []flow.FlowNode{{ID: "n", Type: flow.NodeTool, Name: tool, Config: config}},
	}
}

func TestFlowLimitsRefuse(t *testing.T) {
	cases := []struct {
		name, tool string
		config     map[string]any
		want       string
	}{
		{"a program", "external-command", map[string]any{"command": "true"}, `the tool "external-command" cannot run on the server`},
		{"a script", "script", map[string]any{"code": "skip()"}, `the tool "script" cannot run on the server`},
		{"a script from a file", "script", map[string]any{"source": "file", "script_file": "a.js"}, `the tool "script" cannot run on the server`},
		{"a page image", "media-refine", nil, `the tool "media-refine" cannot run on the server`},
		{"a tool nobody registered", "nope", nil, `unknown tool "nope"`},
		{"a rules file for redaction", "redact", map[string]any{"rules_path": "rules.yaml"}, `the setting "rules_path" of the tool "redact" is a file`},
		{"a rules file for segmentation", "segmentation", map[string]any{"rules_path": "rules.srx"}, `the setting "rules_path" of the tool "segmentation" is a file`},
		{"a file to write", "recycle", map[string]any{"tmx_path": "out.tmx"}, `the setting "tmx_path" of the tool "recycle" is a file`},
		{"a vault file", "redact", map[string]any{"vault_path": "vault.json"}, `the tool "redact" has no setting "vault_path" on the server`},
		{"a vault file to restore from", "unredact", map[string]any{"vault_path": "vault.json"}, `the tool "unredact" has no setting "vault_path" on the server`},
		{"an address", "translate", map[string]any{"provider": "openai", "base_url": "https://example.com"}, `the tool "translate" has no setting "base_url" on the server`},
		{"an address for the check with AI", "qa", map[string]any{"mode": "ai", "base_url": "https://example.com"}, `the tool "qa" has no setting "base_url" on the server`},
		{"an address for the segmenter", "segmentation", map[string]any{"engine": "llm", "base_url": "https://example.com"}, `the tool "segmentation" has no setting "base_url" on the server`},
		{"a setting nobody knows", "translate", map[string]any{"endpoint": "https://example.com"}, `the tool "translate" has no setting "endpoint" on the server`},
		{"a provider that starts a program", "translate", map[string]any{"provider": "claude-code"}, `cannot use the provider "claude-code"`},
		{"a provider on this machine", "translate", map[string]any{"provider": "ollama"}, `cannot use the provider "ollama"`},
		{"the server's cloud account", "review", map[string]any{"provider": "bedrock", "model": "m"}, `cannot use the provider "bedrock"`},
		{"a provider with an address", "term-extract", map[string]any{"provider": "azureopenai", "api_key": "k"}, `cannot use the provider "azureopenai"`},
		{"a segmenter that asks a model", "segmentation", map[string]any{"engine": "llm"}, `the setting "engine" of the tool "segmentation" cannot be "llm" on the server`},
		{"a provider for the segmenter", "segmentation", map[string]any{"provider": "openai"}, `the tool "segmentation" has no setting "provider" on the server`},
		{"a model that leaves its address", "translate", map[string]any{"model": "../../v1/files"}, `"../../v1/files" is not the name of a model`},
		{"a model with a path above", "translate", map[string]any{"model": "a/../b"}, `"a/../b" is not the name of a model`},
		{"a model with a query", "translate", map[string]any{"model": "gemini?x=1"}, `"gemini?x=1" is not the name of a model`},
		{"a padding without end", "pseudo-translate", map[string]any{"expansion_percent": float64(100000000)}, `the setting "expansion_percent" of the tool "pseudo-translate" is a number up to 1000`},
		{"a padding that is a text", "pseudo-translate", map[string]any{"expansion_percent": "100000000"}, `is a number up to 1000`},
		{"a long stand-in", "redact", map[string]any{"placeholder": strings.Repeat("x", 101)}, `the setting "placeholder" of the tool "redact" is longer than 100 characters`},
		{"a long text", "translate", map[string]any{"instruction": strings.Repeat("x", maxSettingText+1)}, `the setting "instruction" of the tool "translate" is longer than 20000 characters`},
		{"a pattern of many groups", "search-replace", map[string]any{"pairs": []any{map[string]any{"Search": strings.Repeat("()", 21)}}}, `a text in the setting "pairs" of the tool "search-replace" is too long`},
		{"a long pattern", "segmentation", map[string]any{"rules": []any{map[string]any{"BeforeBreak": strings.Repeat("x", 1001)}}}, `a text in the setting "rules" of the tool "segmentation" is too long`},
		{"a provider that is no text", "translate", map[string]any{"provider": []any{"ollama"}}, `the setting "provider" of the tool "translate" is a text`},
	}
	fs := newLimitsFixture()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := oneStepFlow(tc.tool, tc.config)
			for route, err := range map[string]error{
				"save": fs.CheckFlow(def),
				"run":  second(fs.storeFlowToolNodes(def)),
				"tool": second(fs.newTool(context.Background(), nil, registry.ToolID(tc.tool), tc.config, "fr")),
			} {
				require.ErrorContains(t, err, tc.want, route)
				_, shown := refusal.Of(err)
				assert.True(t, shown, "%s: the person who wrote the flow reads why", route)
			}
		})
	}
}

func second[T any](_ T, err error) error { return err }

// A step that comes after an allowed one is judged as well.
func TestFlowLimitsJudgeEveryStep(t *testing.T) {
	def := oneStepFlow("pseudo-translate", nil)
	def.Nodes = append(def.Nodes, flow.FlowNode{ID: "n2", Type: flow.NodeTool, Name: "external-command"})
	require.ErrorContains(t, newLimitsFixture().CheckFlow(def), "external-command")
}

func TestFlowLimitsAllow(t *testing.T) {
	cases := []struct {
		name, tool string
		config     map[string]any
	}{
		{"a key of the step's own", "translate", map[string]any{"provider": "openai", "api_key": "k", "model": "m", "instruction": "Be brief."}},
		{"an empty provider", "translate", map[string]any{"provider": "", "model": ""}},
		{"a tuned model", "translate", map[string]any{"model": "ft:gpt-4o-mini:acme::9xQ"}},
		{"a model of a collection", "review", map[string]any{"model": "models/gemini-3.5-pro"}},
		{"a segmenter", "segmentation", map[string]any{"engine": "uax29", "segment_target": true}},
		{"a padding", "pseudo-translate", map[string]any{"expansion_percent": 30}},
		{"a language", "pseudo-translate", map[string]any{"target_locale": "fr", "prefix": "["}},
		{"replacements", "search-replace", map[string]any{"pairs": []any{map[string]any{"search": "a", "replace": "b"}}, "regex": true}},
		{"redaction rules in the step", "redact", map[string]any{"rules": []any{map[string]any{"term": "Acme", "category": "org"}}}},
		{"word rules", "term-check", map[string]any{"term_rules": []any{map[string]any{"term": "Login", "replacement": "Sign in"}}}},
		{"checks with rules", "qa", map[string]any{"mode": "rules", "max_words": 20}},
	}
	fs := newLimitsFixture()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, fs.CheckFlow(oneStepFlow(tc.tool, tc.config)))
		})
	}
}

func TestFlowLimitsCountTheSteps(t *testing.T) {
	fs := newLimitsFixture()
	def := &flow.FlowDefinition{ID: "f", Name: "F"}
	for range maxFlowSteps {
		def.Nodes = append(def.Nodes, flow.FlowNode{Type: flow.NodeTool, Name: "tag-protect"})
	}
	require.NoError(t, fs.CheckFlow(def))
	def.Nodes = append(def.Nodes, flow.FlowNode{Type: flow.NodeTool, Name: "tag-protect"})
	require.ErrorContains(t, fs.CheckFlow(def), "at most 50 steps")
}

// The step form of the flow editor is drawn from the schema the server sends,
// so what a flow may not use is not in it.
func TestServerToolSchemaOffersWhatAFlowMayUse(t *testing.T) {
	fs := newLimitsFixture()
	offered := 0
	for name := range serverTools {
		sch := fs.toolReg.Schema(name)
		if sch == nil {
			continue
		}
		raw := sch.RawJSON
		if len(raw) == 0 {
			var err error
			raw, err = json.Marshal(sch)
			require.NoError(t, err)
		}
		data, err := ServerToolSchema(name, sch, raw)
		require.NoError(t, err)
		var got schema.ComponentSchema
		require.NoError(t, json.Unmarshal(data, &got))
		for key, prop := range got.Properties {
			for _, o := range prop.Options {
				offered++
				require.NoError(t, fs.CheckFlow(oneStepFlow(string(name), map[string]any{key: o.Value})), "%s.%s", name, key)
			}
			assert.Nil(t, prop.PathInfo, "%s.%s", name, key)
			assert.NotContains(t, serverTools[name].without, key, "%s", name)
		}
		for _, g := range got.Groups {
			for _, key := range g.Fields {
				if _, was := sch.Properties[key]; was {
					assert.Contains(t, got.Properties, key, "%s: the group %q", name, g.ID)
				}
			}
		}
	}
	assert.Positive(t, offered)

	data, err := ServerToolSchema("external-command", fs.toolReg.Schema("external-command"), nil)
	require.NoError(t, err)
	assert.Nil(t, data)
}

func TestFlowLimitsAllowTheBuiltInFlows(t *testing.T) {
	fs := newLimitsFixture()
	for _, def := range flowdef.BuiltInFlows() {
		assert.NoError(t, fs.CheckFlow(&def), def.ID)
	}
}

// Each registered tool is on the server's list or here, with the reason. A
// tool that is added to the framework fails this test until somebody has
// decided.
func TestFlowLimitsCoverEveryTool(t *testing.T) {
	refused := map[registry.ToolID]string{
		"external-command": "starts a program",
		"script":           "runs code with no limit on time or memory",
		"layer-processor":  "takes tools, which no stored flow can give",
		"media-refine":     "reads the picture of a page from a file",
	}
	fs := newLimitsFixture()
	for _, name := range fs.toolReg.Names() {
		_, no := refused[name]
		assert.NotEqual(t, RunsOnServer(name), no, "%s: allow it in serverTools, or refuse it here with a reason", name)
	}
	for name := range serverTools {
		assert.True(t, fs.toolReg.Has(name), "%s is on the list and does not exist", name)
	}
}

// A setting the schema shows as a file is refused for every tool, whatever it
// is called.
func TestFlowLimitsRefuseEveryFileSetting(t *testing.T) {
	fs := newLimitsFixture()
	files := 0
	for name := range serverTools {
		sch := fs.toolReg.Schema(name)
		if sch == nil {
			continue
		}
		for key, prop := range sch.Properties {
			if prop.PathInfo == nil {
				continue
			}
			files++
			require.ErrorContains(t, fs.CheckFlow(oneStepFlow(string(name), map[string]any{key: "x"})), "is a file")
		}
	}
	assert.Positive(t, files)
}
