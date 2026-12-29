package check

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/model"
)

// reword is an edit of the text of one block of a document.
func reword(block, before, after string) change.EditionChange {
	return change.EditionChange{
		Ref: change.Ref{Doc: "launch.docx", Block: block}, Role: change.RoleAuthoritative,
		Before: textRuns(before), After: textRuns(after),
	}
}

func textRuns(text string) []model.Run {
	if text == "" {
		return nil
	}
	return []model.Run{{Text: &model.TextRun{Text: text}}}
}

// factLines are the findings of each change, as rule and message.
func factLines(changes []change.EditionChange, source model.LocaleID) [][]string {
	outcomes := make([]change.CheckOutcome, len(changes))
	AddFactFindings(change.Actor{Kind: change.ActorAgent, Name: "claude"}, source, changes, outcomes)
	out := make([][]string, len(changes))
	for i, o := range outcomes {
		for _, f := range o.After {
			out[i] = append(out[i], f.Rule+" "+f.Message)
		}
	}
	return out
}

func TestAddFactFindings(t *testing.T) {
	for _, c := range []struct {
		name    string
		source  model.LocaleID
		changes []change.EditionChange
		want    [][]string
	}{
		{
			name:    "a value that is another one now",
			changes: []change.EditionChange{reword("p7", "Check in takes 40 seconds.", "You check in within 30 seconds.")},
			want:    [][]string{{`facts.number "40 seconds" is now "30 seconds"`}},
		},
		{
			name:    "a value that is gone and one that is new",
			changes: []change.EditionChange{reword("p9", "It starts on 12 January 2027.", "It starts in winter and costs €12.")},
			want:    [][]string{{`facts.date "12 January 2027" is gone`, `facts.number "€12" is new`}},
		},
		{
			name:    "two values of one unit in their order",
			changes: []change.EditionChange{reword("p1", "3 rooms for 2 days or 4 weeks.", "3 rooms for 5 days or 6 weeks.")},
			want:    [][]string{{`facts.number "2 days" is now "5 days"`, `facts.number "4 weeks" is now "6 weeks"`}},
		},
		{
			name:    "a unit that changed",
			changes: []change.EditionChange{reword("p1", "It takes 40 seconds.", "It takes 40 minutes.")},
			want:    [][]string{{`facts.number "40 seconds" is now "40 minutes"`}},
		},
		{
			name: "a value that moved to another block",
			changes: []change.EditionChange{
				reword("p1", "It costs €12 and takes 40 seconds.", "It takes 40 seconds."),
				reword("p2", "Try it.", "Try it for €12."),
			},
			want: [][]string{nil, nil},
		},
		{
			name: "a value that moved to a block that the change set adds",
			changes: []change.EditionChange{
				reword("p1", "It costs €12 and takes 40 seconds.", "It takes 40 seconds."),
				reword("p2", "", "It costs €12."),
			},
			want: [][]string{nil, nil},
		},
		{
			name:    "a block that the change set adds or removes has no other version",
			changes: []change.EditionChange{reword("p1", "", "It costs €12."), reword("p2", "It takes 40 seconds.", "")},
			want:    [][]string{nil, nil},
		},
		{
			name: "a translation is not compared",
			changes: []change.EditionChange{{
				Ref: change.Ref{Doc: "launch.docx", Block: "p1", Edition: model.EditionKey{Locale: "nb"}}, Role: change.RoleDerived,
				Before: textRuns("Det tar 40 sekunder."), After: textRuns("Det tar 30 sekunder."),
			}},
			want: [][]string{nil},
		},
		{
			name: "an edition for a channel in the same language is compared",
			changes: []change.EditionChange{{
				Ref: change.Ref{Doc: "launch.docx", Block: "p1", Edition: model.EditionKey{Locale: "en", Channel: "sms"}}, Role: change.RoleDerived,
				Before: textRuns("It takes 40 seconds."), After: textRuns("It takes 30 seconds."),
			}},
			want: [][]string{{`facts.number "40 seconds" is now "30 seconds"`}},
		},
		{
			name:    "a small number can be a word in a language without a word list",
			source:  "de",
			changes: []change.EditionChange{reword("p1", "Sie haben 3 Zimmer.", "Sie haben drei Zimmer."), reword("p2", "Sie haben 3 Zimmer.", "Sie haben 4 Zimmer.")},
			want:    [][]string{nil, {`facts.number "3" is now "4"`}},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.source == "" {
				c.source = "en"
			}
			assert.Equal(t, c.want, factLines(c.changes, c.source))
		})
	}
}

// Who sent the change set determines whether the values are compared.
func TestAddFactFindings_Sender(t *testing.T) {
	for kind, want := range map[change.ActorKind]int{change.ActorPerson: 0, change.ActorAgent: 1, change.ActorTool: 1} {
		outcomes := make([]change.CheckOutcome, 1)
		AddFactFindings(change.Actor{Kind: kind}, "en", []change.EditionChange{reword("p1", "3 rooms", "4 rooms")}, outcomes)
		assert.Len(t, outcomes[0].After, want, "%s", kind)
	}
}

// A finding only reports, and it marks the new value in the text.
func TestAddFactFindings_Finding(t *testing.T) {
	ch := reword("p1", "It takes 40 seconds.", "")
	ch.After = []model.Run{
		{Text: &model.TextRun{Text: "It takes "}},
		{PcOpen: &model.PcOpenRun{ID: "1", Type: "fmt:bold"}},
		{Text: &model.TextRun{Text: "30"}},
		{PcClose: &model.PcCloseRun{ID: "1", Type: "fmt:bold"}},
		{Text: &model.TextRun{Text: " seconds."}},
	}
	outcomes := make([]change.CheckOutcome, 1)
	AddFactFindings(change.Actor{Kind: change.ActorAgent}, "en", []change.EditionChange{ch}, outcomes)
	require.Len(t, outcomes[0].After, 1)
	f := outcomes[0].After[0]
	assert.False(t, f.Fails)
	assert.Equal(t, `"40 seconds" is now "30 seconds"`, f.Message)
	require.NotNil(t, f.Range)
	at := model.SpanAnchor(f.Range.Start.RunPos(), f.Range.End.RunPos())
	assert.Equal(t, "30 seconds", at.TextIn(ch.After))
}

// Every form of a plural is read.
func TestAddFactFindings_Plural(t *testing.T) {
	forms := func(one, other string) []model.Run {
		return []model.Run{{Plural: &model.PluralRun{Pivot: "count", Forms: map[model.PluralForm][]model.Run{
			model.PluralOne: textRuns(one), model.PluralOther: textRuns(other),
		}}}}
	}
	ch := reword("p1", "", "")
	ch.Before = forms("Your room is free for 2 hours.", "Your rooms are free for 2 hours.")
	ch.After = forms("Your room is free for 3 hours.", "Your rooms are free for 2 hours.")
	assert.Equal(t, [][]string{{`facts.number "3 hours" is new`}}, factLines([]change.EditionChange{ch}, "en"))
}

func TestChangedValues(t *testing.T) {
	for _, c := range []struct {
		name          string
		before, after string
		language      model.LocaleID
		want          []ValueChange
	}{
		{"another value", "Check in takes 40 seconds.", "You check in within 30 seconds.", "en",
			[]ValueChange{{Kind: FactNumber, Was: "40 seconds", Now: "30 seconds"}}},
		{"gone and new", "It starts on 12 January 2027.", "It costs €12.", "en",
			[]ValueChange{{Kind: FactDate, Was: "12 January 2027"}, {Kind: FactNumber, Now: "€12"}}},
		{"the same values", "It takes three days.", "You need 3 days.", "en", []ValueChange{}},
		{"no value", "It takes some days.", "You need some days.", "en", nil},
		{"a small number that can be a word", "Du har 3 rom.", "Du har tre rom.", "xx", nil},
		{"a translation", "Det tar 40 sekunder.", "Det tar 30 sekunder.", "nb",
			[]ValueChange{{Kind: FactNumber, Was: "40", Now: "30"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, ChangedValues(textRuns(c.before), textRuns(c.after), c.language))
		})
	}
}
