package change_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// messages are the findings of a result, each as its message. Every one must
// have the rule of removed formatting and only report.
func messages(t *testing.T, r change.OpResult) []string {
	t.Helper()
	var out []string
	for _, f := range r.Findings {
		assert.Equal(t, change.RuleFormattingRemoved, f.Rule)
		assert.False(t, f.Fails)
		out = append(out, f.Message)
	}
	return out
}

const (
	linkGone = `hyperlink on "shop guide" is no longer in the text (<x id="1"/>)`
	boldGone = `bold on "order" is no longer in the text (<x id="2"/>)`
)

// An edit that leaves out a code lands, and its result lists the code.
func TestApplyBlock_AnEditReportsTheFormattingItRemoves(t *testing.T) {
	const kept = `Read the <x id="1"/>handbook<x id="/1"/> before you <x id="2"/>order<x id="/2"/>.`
	for _, tc := range []struct {
		name string
		op   func(rev string) change.Op
		want []string
	}{
		{name: "plain text over a link and bold",
			op:   func(rev string) change.Op { return setText("", rev, "Read the shop guide before you order.") },
			want: []string{linkGone, boldGone}},
		{name: "text that keeps the link", op: func(rev string) change.Op {
			return setText("", rev, `Read the <x id="1"/>handbook<x id="/1"/> before you order.`)
		}, want: []string{boldGone}},
		{name: "text that keeps every code", op: func(rev string) change.Op { return setText("", rev, kept) }},
		{name: "runs without the bold", op: func(rev string) change.Op {
			return setRuns("", rev, append(guideRuns()[:5:5], model.TextR("order.")))
		}, want: []string{boldGone}},
		{name: "a replacement that spells the pair and leaves it out", op: func(rev string) change.Op {
			return replace("", rev, find(`<x id="2"/>order<x id="/2"/>`, "order"))
		}, want: []string{boldGone}},
		{name: "a replacement of the words alone",
			op: func(rev string) change.Op { return replace("", rev, find("shop guide", "handbook")) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, env := range []change.BlockEnv{person, agent} {
				b := guideBlock()
				res := apply(t, b, env, tc.op(sourceRev(b)))
				requireApplied(t, res)
				assert.Equal(t, tc.want, messages(t, res[0]))
			}
		})
	}
}

// A preview lists the same findings as the edit.
func TestApplyBlock_APreviewReportsRemovedFormatting(t *testing.T) {
	b := guideBlock()
	env := agent
	env.Preview = true
	res := apply(t, b, env, setText("", sourceRev(b), "Read the shop guide before you order."))
	require.Equal(t, change.OpPreviewed, res[0].Status)
	assert.Equal(t, []string{linkGone, boldGone}, messages(t, res[0]))
}

// Formatting that a later operation of the change set puts back is no loss,
// and neither is bold that moves to other words.
func TestApplyBlock_FormattingThatComesBackIsNotReported(t *testing.T) {
	b := guideBlock()
	env := agent
	env.Format = boldCaps
	rev := sourceRev(b)
	res := apply(t, b, env,
		setText("", rev, `Read the <x id="1"/>shop guide<x id="/1"/> before you order.`),
		change.Op{Kind: change.KindMark, At: ref(""), IfMatch: rev, Body: &change.Mark{Range: change.Selection{Find: new("before")}, Type: "fmt:bold"}})
	requireApplied(t, res)
	assert.Empty(t, res[0].Findings)
	assert.Empty(t, res[1].Findings)
}

// The operation that leaves a code out has the finding, not the one after it.
func TestApplyBlock_TheOperationThatRemovesFormattingHasTheFinding(t *testing.T) {
	b := guideBlock()
	rev := sourceRev(b)
	res := apply(t, b, agent,
		replace("", rev, find(`<x id="2"/>order<x id="/2"/>`, "order")),
		replace("", rev, find("shop guide", "handbook")))
	requireApplied(t, res)
	assert.Equal(t, []string{boldGone}, messages(t, res[0]))
	assert.Empty(t, res[1].Findings)
}

// A translation set whole is made from the source, whose codes the checks of a
// translation compare it with. A replacement in a translation is an edit.
func TestApplyBlock_ATranslationMadeAnewReportsNoRemovedFormatting(t *testing.T) {
	b := guideBlock()
	res := apply(t, b, agent, setText("nb", editionRev(b, "nb"), "Les butikkguiden før du bestiller."))
	requireApplied(t, res)
	assert.Empty(t, res[0].Findings)

	b = guideBlock()
	res = apply(t, b, agent, setText("de", model.AbsentRevision, "Lies das Handbuch."))
	requireApplied(t, res)
	assert.Empty(t, res[0].Findings)

	b = guideBlock()
	res = apply(t, b, agent, replace("nb", editionRev(b, "nb"), find(`<x id="2"/>bestiller<x id="/2"/>`, "bestiller")))
	requireApplied(t, res)
	assert.Equal(t, []string{`bold on "bestiller" is no longer in the text (<x id="2"/>)`}, messages(t, res[0]))
}

// A tool in a flow has checks of its own for the codes of its drafts.
func TestApplyBlock_AToolReportsNoRemovedFormatting(t *testing.T) {
	b := guideBlock()
	res := apply(t, b, tool, setText("", sourceRev(b), "Read the shop guide before you order."))
	requireApplied(t, res)
	assert.Empty(t, res[0].Findings)
}

// Formatting in a plural form, an image and words longer than a message quotes.
func TestApplyBlock_RemovedFormattingInAPluralAndAnImage(t *testing.T) {
	bold := func(words string) []model.Run {
		return []model.Run{
			model.PcOpenR(model.PcOpenRun{ID: "1", Type: "fmt:bold", Data: "<b>"}), model.TextR(words),
			model.PcCloseR(model.PcCloseRun{ID: "1", Type: "fmt:bold", Data: "</b>"}),
		}
	}
	form := func(runs []model.Run) *model.Block {
		return model.NewRunsBlock("p", []model.Run{model.PluralR(model.PluralRun{Pivot: "count", Forms: map[model.PluralForm][]model.Run{model.PluralOther: runs}})})
	}
	b := form(bold("many items"))
	other := model.RunPath{{Kind: model.StepIndex, Index: 0}, {Kind: model.StepPlural, PluralForm: model.PluralOther}}
	res := apply(t, b, agent, change.Op{Kind: change.KindSetContent, At: ref(""), IfMatch: sourceRev(b), Body: &change.SetContent{Path: other, Text: new("many items")}})
	requireApplied(t, res)
	assert.Equal(t, []string{`bold on "many items" is no longer in the text (<x id="1"/>)`}, messages(t, res[0]))

	b = model.NewRunsBlock("p", []model.Run{model.PhR(model.PlaceholderRun{ID: "1", Type: "media:image", Data: "<img>"}), model.TextR(" Prices rose.")})
	res = apply(t, b, agent, setText("", sourceRev(b), "Prices rose."))
	requireApplied(t, res)
	assert.Equal(t, []string{`image is no longer in the text (<x id="1/"/>)`}, messages(t, res[0]))

	b = model.NewRunsBlock("p", bold("One two three four five six seven eight nine ten eleven twelve thirteen"))
	res = apply(t, b, agent, setText("", sourceRev(b), "One."))
	requireApplied(t, res)
	assert.Equal(t, []string{`bold on "One two three four five six seven eight nine ten eleven twel…" is no longer in the text (<x id="1"/>)`}, messages(t, res[0]))
}
