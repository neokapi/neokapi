package redaction

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/model"
)

// A value is found however the request writes it: with an inline code or
// emphasis inside, escaped in JSON, or with character references.
func TestEgress_FindsAValueWithFormattingInside(t *testing.T) {
	p := egressPolicy(t,
		Rule{Term: "Project Nightfall", Category: CategoryProduct},
		Rule{Term: "Project Daybreak", Category: CategoryProduct, Flags: []string{FlagIgnoreCase}},
		Rule{Term: "AT&T", Category: CategoryOrg})
	for name, tc := range map[string]struct{ in, want string }{
		"a tag":                    {`Was: Project <b>Nightfall</b> ships.`, `Was: [REDACTED:Product]</b> ships.`},
		"a numbered tag":           {`Project <g id="1">Night</g>fall ships.`, `[REDACTED:Product] ships.`},
		"emphasis":                 {`See Project **Nightfall**.`, `See [REDACTED:Product]**.`},
		"emphasis inside a word":   {`Project Night_fall_`, `[REDACTED:Product]_`},
		"code marks":               {"Project `Nightfall`", "[REDACTED:Product]`"},
		"emphasis in JSON":         {`{"text":"\"Project **Nightfall**\""}`, `{"text":"\"[REDACTED:Product]**\""}`},
		"a tag escaped in JSON":    {`{"text":"Project \u003cb\u003eNightfall\u003c/b\u003e"}`, `{"text":"[REDACTED:Product]\u003c/b\u003e"}`},
		"a character reference":    {`<b>AT&amp;T</b>`, `<b>[REDACTED:Org]</b>`},
		"a numeric reference":      {`AT&#38;T`, `[REDACTED:Org]`},
		"a tag beside a reference": {`A<i>T&amp;</i>T`, `[REDACTED:Org]`},
		"a key":                    {"launch.project_daybreak.title", "launch.[REDACTED:Product].title"},
		"an address in JSON":       {`{"text":"See https:\/\/x.test\/project-daybreak"}`, `{"text":"See https:\/\/x.test\/[REDACTED:Product]"}`},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := NewEgress(p).Redact(context.Background(), []string{tc.in})
			require.NoError(t, err)
			assert.Equal(t, tc.want, got[0])
		})
	}
}

// A token stands for the value as the text writes it, so a block that writes it
// with formatting inside gets that back.
func TestEgress_ATokenKeepsTheFormattingItReplaces(t *testing.T) {
	p := egressPolicy(t, Rule{Term: "Project Nightfall", Category: CategoryProduct})
	entry := &SecretAnnotation{Policy: p}
	e := NewEgress(p, entry)
	got, err := e.Redact(context.Background(), []string{"Project **Nightfall** and Project **Nightfall**", "Project <b>Nightfall</b>"})
	require.NoError(t, err)
	assert.Equal(t, "[REDACTED:Product]** and [REDACTED:Product]**", got[0], "one form is one token")
	answer := "Le " + got[0] + ", " + got[1]
	restored, n, _ := RestoreTree([]model.Run{model.TextR(answer)}, func(string) (string, bool) { return "", false }, valuesOf(entry))
	assert.Equal(t, 3, n)
	assert.Equal(t, "Le Project **Nightfall** and Project **Nightfall**, Project <b>Nightfall</b>", model.RunsText(restored))
	for _, v := range entry.Values {
		assert.Equal(t, "Project Nightfall", v.Value(), "a search looks for the value as the rule names it")
	}
}

// The text on the two sides of a token belongs to no one value.
func TestEgress_ATokenIsNoFormatting(t *testing.T) {
	det, err := NewRuleDetector([]Rule{
		{Term: "Ada Lovelace", Category: CategoryPerson},
		{Pattern: `Dear [A-Z][a-z]+`, Category: CategoryOther},
	})
	require.NoError(t, err)
	p := &Policy{Detector: det, Locale: "en"}
	runs, entry := entryFor(t, p, "to Dear")
	require.Empty(t, entry.Values)
	entry.Values["rdx1"] = RedactedValue{Token: "rdx1", Category: CategoryPerson, Disp: "[REDACTED:Person]", Original: "Ada Lovelace"}
	tag := model.PhPlaceholderTag("rdx1")
	_ = runs
	got, err := NewEgress(p, entry).Redact(context.Background(), []string{"Dear " + tag + "Smith, " + "Ada Lovelace"})
	require.NoError(t, err)
	assert.Equal(t, "Dear "+tag+"Smith, "+tag, got[0])
}

// Blocks under policies of their own can share one request. Each policy reads all
// of it.
func TestBindCorpus_ReadsUnderEveryPolicy(t *testing.T) {
	ada := egressPolicy(t, Rule{Term: "Ada Lovelace", Category: CategoryPerson})
	org := egressPolicy(t, Rule{Term: "Initech", Category: CategoryOrg})
	ctx := BindCorpus(context.Background(), &SecretAnnotation{Policy: ada}, &SecretAnnotation{Policy: org}, &SecretAnnotation{Policy: ada})
	got, err := EgressFrom(ctx).Redact(ctx, []string{"Ada **Lovelace** at Initech"})
	require.NoError(t, err)
	assert.Equal(t, "[REDACTED:Person]** at [REDACTED:Org]", got[0])
}

// What Redact cannot take out, it does not send. The error names the block by
// its place and never says the value or the block's name.
func TestEgress_RefusesATextThatStillHoldsAValue(t *testing.T) {
	// The second rule reaches from the block's token into the text after it,
	// so no token can be drawn for it.
	p := egressPolicy(t,
		Rule{Term: "Ada", Category: CategoryPerson},
		Rule{Pattern: `Person\] Lovelace`, Category: CategoryOther})
	runs, entry := entryFor(t, p, "Write to Ada Lovelace.")
	entry.Place = Place{Doc: "docs/page.json", Number: 4}
	block, _ := VisibleText(runs)
	_, err := NewEgress(p, entry).Redact(context.Background(), []string{block})
	var held *HeldError
	require.ErrorAs(t, err, &held)
	assert.Equal(t, "docs/page.json, block 4: the request still contains a value a redaction rule withholds, so kapi did not send it", err.Error())

	var left LeftOut
	assert.True(t, left.Take(err))
	assert.False(t, left.Take(context.Canceled))
	assert.False(t, left.Take(nil))
	assert.Len(t, left.All(), 1)
}

func TestHeldError_NamesAFewTexts(t *testing.T) {
	e := &HeldError{}
	for i := range 7 {
		e.Places = append(e.Places, Place{Doc: "a.json", Number: i + 1})
	}
	assert.True(t, strings.HasPrefix(e.Error(), "a.json, block 1, a.json, block 2, "), e.Error())
	assert.Contains(t, e.Error(), "a.json, block 5, and 2 more: ")
}

func TestEgress_Check(t *testing.T) {
	ctx := context.Background()
	p := egressPolicy(t, Rule{Term: "AT&T", Category: CategoryOrg})
	e := NewEgress(p)
	require.NoError(t, e.Check(ctx, "Call us."))
	var held *HeldError
	require.ErrorAs(t, e.Check(ctx, "Call <b>AT&amp;T</b>."), &held)
	var none *Egress
	assert.NoError(t, none.Check(ctx, "AT&T"), "no policy withholds nothing")
}

func TestFoundValues_FindsAShortValueAsAWord(t *testing.T) {
	var f FoundValues
	f.Add("Ann", CategoryPerson)
	f.Add("Ann Lee", CategoryPerson)
	f.Add("Ann", CategoryPerson)
	f.Add("  ", CategoryPerson)
	f.Add("東京", CategoryLocation)
	f.Add("Lovelace", CategoryPerson)
	f.Add("123456", CategoryOther)
	ms, err := f.Detect(context.Background(), "Announcement: Ann Lee, Ann's and Ann. 東京都 JoAnn, Lovelaces Brief, 9123456", "")
	require.NoError(t, err)
	var got []string
	for _, m := range ms {
		got = append(got, m.Original)
	}
	assert.Equal(t, []string{"Ann Lee", "Ann", "Ann", "東京", "Lovelace"}, got)
}
