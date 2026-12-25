package contextop_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/pinned"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// writtenKinds is every operation kind the projector, the context ledger and
// the workspace write into a project's log.
func writtenKinds() []string {
	kinds := append([]string{}, projector.Kinds...)
	kinds = append(kinds, projector.KindCheckpoint,
		workspace.OpRegisterProject, workspace.OpForgetProject, workspace.OpCreateProject, workspace.OpContextReset, workspace.OpGateVerdict)
	for _, k := range contextop.Kinds {
		kinds = append(kinds, contextop.OpKindPrefix+string(k))
	}
	return kinds
}

// Every kind a writer can put into a log has a registry entry, so a new kind
// without one fails here before any admission path meets it.
func TestRegistry_EveryWrittenKindHasAnEntry(t *testing.T) {
	for _, kind := range writtenKinds() {
		_, err := contextop.RuleOf(kind)
		assert.NoError(t, err, "kind %s has no registry entry", kind)
	}
}

// opKindValue is the shape of an operation kind: two lowercase words joined
// by a dot.
var opKindValue = regexp.MustCompile(`^[a-z]+\.[a-z]+$`)

// A constant declaring an operation kind in the packages that write the log
// is in the registry, whether or not a list above names it.
func TestRegistry_EveryDeclaredKindHasAnEntry(t *testing.T) {
	found := 0
	for _, dir := range []string{"../projector", "../workspace"} {
		fset := token.NewFileSet()
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		require.NoError(t, err)
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			f, err := parser.ParseFile(fset, path, nil, 0)
			require.NoError(t, err)
			for _, decl := range f.Decls {
				gen, ok := decl.(*ast.GenDecl)
				if !ok || gen.Tok != token.CONST {
					continue
				}
				for _, spec := range gen.Specs {
					vs := spec.(*ast.ValueSpec)
					for i, name := range vs.Names {
						if !strings.HasPrefix(name.Name, "Kind") && !strings.HasPrefix(name.Name, "Op") {
							continue
						}
						if i >= len(vs.Values) {
							continue
						}
						lit, ok := vs.Values[i].(*ast.BasicLit)
						if !ok || lit.Kind != token.STRING {
							continue
						}
						value, err := strconv.Unquote(lit.Value)
						require.NoError(t, err)
						if !opKindValue.MatchString(value) {
							continue
						}
						found++
						_, err = contextop.RuleOf(value)
						require.NoError(t, err, "%s (%s, %s) declares an operation kind with no registry entry", name.Name, value, path)
					}
				}
			}
		}
	}
	assert.Greater(t, found, 10, "the scan finds the declared kinds")
}

// The registry lists nothing beyond what some writer writes, so an entry for a
// retired kind cannot linger.
func TestRegistry_ListsOnlyWrittenKinds(t *testing.T) {
	written := map[string]bool{}
	for _, k := range writtenKinds() {
		written[k] = true
	}
	for _, r := range contextop.Rules() {
		assert.True(t, written[r.Kind], "registry entry %s names a kind no writer writes", r.Kind)
	}
}

func TestRegistry_UnknownKindIsRefused(t *testing.T) {
	_, err := contextop.RuleOf("termbase.write")
	require.ErrorIs(t, err, contextop.ErrUnknownKind)
	_, err = contextop.NeedOf(workspace.Op{Kind: "context.decide"}, nil)
	require.ErrorIs(t, err, contextop.ErrUnknownKind)
}

func TestRegistry_Effects(t *testing.T) {
	for kind, want := range map[string]contextop.Effect{
		"context.observe":   contextop.EffectSuggestion,
		"context.keep":      contextop.EffectGoverns,
		"context.establish": contextop.EffectGoverns,
		"context.signal":    contextop.EffectNone,
		"terms.write":       contextop.EffectGoverns,
		"settings.write":    contextop.EffectGoverns,
		"memory.write":      contextop.EffectNone,
		"gate.verdict":      contextop.EffectGoverns,
	} {
		r, err := contextop.RuleOf(kind)
		require.NoError(t, err)
		assert.Equal(t, want, r.Effect, kind)
	}
	verdict, _ := contextop.RuleOf(workspace.OpGateVerdict)
	assert.True(t, verdict.System, "only the venue records a verdict")
	assert.False(t, verdict.Judged())
	settings, _ := contextop.RuleOf(projector.KindSettings)
	assert.True(t, settings.Judged(), "a setting its author may not change stands as a suggestion")
	voice, _ := contextop.RuleOf(projector.KindVoice)
	assert.Equal(t, contextop.ReachWorkspace, voice.Reach)
	terms, _ := contextop.RuleOf(projector.KindTerms)
	assert.Equal(t, contextop.ReachShared, terms.Reach)
}

// op builds a context operation of kind with a payload.
func op(id, kind, payload string) workspace.Op {
	return workspace.Op{ID: id, Kind: contextop.OpKindPrefix + kind, Payload: []byte(payload)}
}

func TestNeedOf(t *testing.T) {
	note := op("01A", "observe", `{"subject":{"kind":"note","text":"x"}}`)
	term := op("01B", "observe", `{"subject":{"kind":"term","term":{"term":"a"}}}`)
	pair := op("01C", "observe", `{"subject":{"kind":"memory"}}`)
	keep := op("01D", "keep", `{"target":"01A"}`)
	ofVoice := op("01E", "attest", `{"attest":{"item":{"kind":"voice_rule","id":"a"}}}`)
	ofNote := op("01F", "attest", `{"target":"01A","attest":{"item":{"kind":"op","id":"01A"}}}`)
	declares := op("01G", "attest", `{"target":"01A","subject":{"kind":"term"},"attest":{"item":{"kind":"op","id":"01A"}}}`)
	byID := map[string]workspace.Op{}
	for _, o := range []workspace.Op{note, term, pair, keep, ofVoice, ofNote, declares} {
		byID[o.ID] = o
	}

	for _, tt := range []struct {
		name string
		op   workspace.Op
		want contextop.Need
		err  error
	}{
		{"an observation needs nothing", note, contextop.NeedNothing, nil},
		{"keeping a note is voice", op("02", "keep", `{"target":"01A"}`), contextop.NeedVoice, nil},
		{"keeping a term is terms", op("03", "keep", `{"target":"01B"}`), contextop.NeedTerms, nil},
		{"dropping a pair is memory", op("04", "drop", `{"target":"01C"}`), contextop.NeedMemory, nil},
		{"an edit decides its own subject", op("05", "edit", `{"subject":{"kind":"note"}}`), contextop.NeedVoice, nil},
		{"a reset decides no subject", op("06", "reset", `{"before":"01A"}`), contextop.NeedTerms, nil},
		{"reviewing a rule of a voice is voice", op("061", "attest", `{"attest":{"item":{"kind":"voice_rule","id":"a"}}}`), contextop.NeedVoice, nil},
		{"reviewing a concept is terms", op("062", "attest", `{"attest":{"item":{"kind":"concept","id":"a"}}}`), contextop.NeedTerms, nil},
		{"reviewing a note is voice", op("063", "attest", `{"target":"01A","attest":{"item":{"kind":"op","id":"01A"}}}`), contextop.NeedVoice, nil},
		{"reviewing a term rule is terms", op("064", "attest", `{"target":"01B","subject":{"kind":"term"},"attest":{"item":{"kind":"op","id":"01B"}}}`), contextop.NeedTerms, nil},
		{"reviewing a keep is what it keeps", op("065", "attest", `{"target":"01D","attest":{"item":{"kind":"op","id":"01D"}}}`), contextop.NeedVoice, nil},
		{"withdrawing a review of a voice's rule is voice", op("066", "withdraw", `{"target":"01E"}`), contextop.NeedVoice, nil},
		{"withdrawing a review of a note is voice", op("067", "withdraw", `{"target":"01F"}`), contextop.NeedVoice, nil},
		{"a review in the log is about its item, not what it declares", op("068", "withdraw", `{"target":"01G"}`), contextop.NeedVoice, nil},
		{"a withdrawal that declares another subject than the review's", op("0680", "withdraw", `{"target":"01E","subject":{"kind":"term"}}`), "", contextop.ErrUnreadable},
		{"a review of a voice's rule that declares a term", op("069", "attest", `{"subject":{"kind":"term"},"attest":{"item":{"kind":"voice_rule","id":"a"}}}`), "", contextop.ErrUnreadable},
		{"a review of a voice's rule that acts on a term", op("0691", "attest", `{"target":"01B","attest":{"item":{"kind":"voice_rule","id":"a"}}}`), "", contextop.ErrUnreadable},
		{"a review of a concept that declares a note", op("0692", "attest", `{"subject":{"kind":"note"},"attest":{"item":{"kind":"concept","id":"a"}}}`), "", contextop.ErrUnreadable},
		{"a review of a note that declares a term", declares, "", contextop.ErrUnreadable},
		{"a review of a note that acts on a term", op("0693", "attest", `{"target":"01B","attest":{"item":{"kind":"op","id":"01A"}}}`), "", contextop.ErrUnreadable},
		{"a review of a note that acts on nothing", op("0694", "attest", `{"attest":{"item":{"kind":"op","id":"01A"}}}`), "", contextop.ErrUnreadable},
		{"a review of nothing", op("0695", "attest", `{"subject":{"kind":"term"}}`), "", contextop.ErrUnreadable},
		{"a review of an item nobody declares", op("0696", "attest", `{"attest":{"item":{"kind":"rule","id":"a"}}}`), "", contextop.ErrUnreadable},
		{"a target the log does not hold", op("07", "keep", `{"target":"09Z"}`), "", contextop.ErrUnreadable},
		{"a keep of nothing", op("08", "keep", `{}`), "", contextop.ErrUnreadable},
		{"a declared kind other than the target's", op("09", "keep", `{"target":"01A","subject":{"kind":"term"}}`), "", contextop.ErrUnreadable},
		{"a subject kind nobody declares", op("10", "edit", `{"subject":{"kind":"rule"}}`), "", contextop.ErrUnreadable},
		{"an edit with no subject", op("11", "edit", `{}`), "", contextop.ErrUnreadable},
		{"a payload that does not decode", op("12", "keep", `{"target":`), "", contextop.ErrUnreadable},
		{"a store write takes its kind's need", workspace.Op{Kind: projector.KindVoice}, contextop.NeedVoice, nil},
		{"a settings write is decided by name", workspace.Op{Kind: projector.KindSettings}, contextop.NeedSetting, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := contextop.NeedOf(tt.op, byID)
			if tt.err != nil {
				require.ErrorIs(t, err, tt.err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestSettingRuleOf(t *testing.T) {
	assert.Equal(t, pinned.Prefix, contextop.SettingRules()[0].Prefix, "the registry spells the pinned prefix as core/pinned does")
	assert.True(t, contextop.SettingRuleOf(pinned.Prefix+"c1").Routed)
	for _, name := range []string{"converge_policy", "filters", "anything.else"} {
		r := contextop.SettingRuleOf(name)
		assert.False(t, r.Routed, name)
		assert.Equal(t, contextop.NeedProject, r.Need, name)
	}
}
