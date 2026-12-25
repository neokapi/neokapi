package connector_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/venue/connector"
)

func version(entry, value, by string) connector.ConflictVersion {
	v := connector.ConflictVersion{Entry: entry, By: by}
	if value != "" {
		v.Value = json.RawMessage(value)
	}
	return v
}

func TestWriteConflicts(t *testing.T) {
	const mine, theirs = "0wsv3m38zdabcdefghjkmnpq", "0wsv3p9c2tabcdefghjkmnpq"
	tests := []struct {
		name     string
		conflict connector.ContextConflict
		want     string
	}{
		{
			name: "one field of a term",
			conflict: connector.ContextConflict{Kind: connector.ConflictTerm, ID: "c-1", Name: "encryption", Fields: []connector.ConflictField{{
				Field: "definition", Yours: version(mine, `"Keeps your work."`, ""), Theirs: version(theirs, `"Writes your changes."`, "Maria Schmidt"),
			}}},
			want: `You and Maria Schmidt both changed the term "encryption".
  definition
    yours   0wsv3m38zd  Keeps your work.
    theirs  0wsv3p9c2t  Writes your changes.
  Keep yours:   kapi context review --choose 0wsv3m38zd
  Keep theirs:  kapi context review --choose 0wsv3p9c2t
`,
		},
		{
			name: "a term of the list, and nobody could say who",
			conflict: connector.ContextConflict{Kind: connector.ConflictTerm, ID: "c-1", Name: "save", Fields: []connector.ConflictField{{
				Field: "terms", Yours: version(mine, `{"text":"Sichern","locale":"de","status":"forbidden","note":"in menus"}`, ""), Theirs: version(theirs, "", ""),
			}}},
			want: `You and another member both changed the term "save".
  terms
    yours   0wsv3m38zd  Sichern (de, forbidden): in menus
    theirs  0wsv3p9c2t  (removed)
  Keep yours:   kapi context review --choose 0wsv3m38zd
  Keep theirs:  kapi context review --choose 0wsv3p9c2t
`,
		},
		{
			name: "a voice the other one removed",
			conflict: connector.ContextConflict{Kind: connector.ConflictVoice, ID: "house", Name: "House\nvoice", Removed: connector.SideTheirs, Fields: []connector.ConflictField{{
				Field: "locales", Key: "de", Yours: version(mine, `{"formality":"formal"}`, ""), Theirs: version(theirs, "", "Ben"),
			}}},
			want: `You changed the voice "House voice", and Ben removed it.
  locales (de)
    yours   0wsv3m38zd  {"formality":"formal"}
    theirs  0wsv3p9c2t  (removed)
  Keep yours:   kapi context review --choose 0wsv3m38zd
  Keep theirs:  kapi context review --choose 0wsv3p9c2t
`,
		},
		{
			name: "a voice you removed",
			conflict: connector.ContextConflict{Kind: connector.ConflictVoice, ID: "house", Name: "House", Removed: connector.SideYours, Fields: []connector.ConflictField{{
				Field: "tone.formality", Yours: version(mine, "null", ""), Theirs: version(theirs, `""`, "Ben"),
			}}},
			want: `You removed the voice "House", and Ben changed it.
  tone: formality
    yours   0wsv3m38zd  (removed)
    theirs  0wsv3p9c2t  (empty)
  Keep yours:   kapi context review --choose 0wsv3m38zd
  Keep theirs:  kapi context review --choose 0wsv3p9c2t
`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var b strings.Builder
			connector.WriteConflicts(&b, []connector.ContextConflict{tt.conflict})
			assert.Equal(t, tt.want, b.String())
		})
	}
}

// An entry of yours can have changed several terms, so each command names its
// own. The id may be a colleague's words, and nothing in it reaches the
// terminal as it is.
func TestWriteConflicts_OneEntryChangedSeveral(t *testing.T) {
	const mine = "0wsv3m38zdabcdefghjkmnpq"
	conflict := func(id, name, theirs string) connector.ContextConflict {
		return connector.ContextConflict{Kind: connector.ConflictTerm, ID: id, Name: name, Fields: []connector.ConflictField{{
			Field: "domain", Yours: version(mine, `"a"`, ""), Theirs: version(theirs, `"b"`, ""),
		}}}
	}
	all := []connector.ContextConflict{
		conflict("open it", "open it", "0wsv3p9c2tabcdefghjkmnpq"),
		conflict("x\x1b[2K\n", "x\x1b[2K\n", "0wsv3p9c2uabcdefghjkmnpq"),
	}
	var b strings.Builder
	connector.WriteConflicts(&b, all)
	assert.Contains(t, b.String(), "Keep yours:   kapi context review --choose 0wsv3m38zd --of 'open it'\n")
	assert.Contains(t, b.String(), "Keep theirs:  kapi context review --choose 0wsv3p9c2t\n")
	assert.Contains(t, b.String(), `--choose 0wsv3m38zd --of $'x\x1b[2K\x0a'`+"\n")
	assert.NotContains(t, b.String(), "\x1b")

	assert.Equal(t, `Both changed: you and another member changed the term "open it", the term "x [2K ". kapi push sends nothing until you choose. Next: kapi context review`,
		connector.ConflictsLine(all))
	assert.Contains(t, connector.ConflictsLine(append(all, all...)), `the term "open it" and 1 more. kapi push`)
}

// A script reads what a person reads: the code, and both versions of each
// field.
func TestBothChangedError_Fields(t *testing.T) {
	err := &connector.BothChangedError{Conflicts: []connector.ContextConflict{{
		Kind: connector.ConflictTerm, ID: "c-1", Name: "save", Fields: []connector.ConflictField{{
			Field: "domain", Yours: version("a", `"port"`, ""), Theirs: version("b", "", "Ben"),
		}},
	}}}
	got, jerr := json.Marshal(err.ErrorFields())
	require.NoError(t, jerr)
	assert.JSONEq(t, `{"code":"both_changed","records":[{"kind":"term","id":"c-1","name":"save","fields":[
		{"field":"domain","yours":{"entry":"a","value":"port"},"theirs":{"entry":"b","value":null,"by":"Ben"}}]}]}`, string(got))
	assert.NotContains(t, err.Error(), "\n", "the message is one line, and the report stands above it")
}
