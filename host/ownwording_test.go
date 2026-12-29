package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/host/output"
	"github.com/neokapi/neokapi/memory"
)

// newTwoWordings is a project of files from before kapi. "Save" occurs twice in
// one file and has two translations there, and "port" has none.
func newTwoWordings(t *testing.T) *editedLoop {
	t.Helper()
	p := newHandMade(t)
	p.sources(`{"fleet":"Save","save":"Save","port":"Port"}`)
	p.byHand(map[string]string{"fleet": "Ta vare på", "save": "Lagre"})
	return p
}

// remembers adds a translation of "Save" to the content memory.
func (p *editedLoop) remembers(id, source, text, origin string, locale model.LocaleID) {
	p.t.Helper()
	db, err := p.a.ProjectDB(p.t.Context(), p.dir)
	require.NoError(p.t, err)
	require.NoError(p.t, db.Memory().Add(p.t.Context(), memory.Entry{
		ID: id, HintSrcLang: "en-GB", CreatedAt: time.Now(), UpdatedAt: time.Now(),
		Variants: map[model.LocaleID][]model.Run{"en-GB": {model.TextR(source)}, locale: {model.TextR(text)}},
		Origins:  []memory.Origin{{Source: origin, AddedAt: time.Now()}},
	}))
}

// Two blocks with the same original can have two translations. The first run
// leaves each block the one it has, and lists the original with both.
func TestOwnWording_StaysBesideAnotherOfTheSameOriginal(t *testing.T) {
	p := newTwoWordings(t)
	res, err := p.a.AbsorbProjectRecord(t.Context(), p.recipe)
	require.NoError(t, err)
	require.Len(t, res.ContestedSources, 1)
	assert.Contains(t, formatRecordLine(res), `contested: "Save" in nb`)

	for _, port := range []string{"Port", "Harbour"} {
		p.sources(`{"fleet":"Save","save":"Save","port":"` + port + `"}`)
		out := p.up()
		assert.Equal(t, "Ta vare på", p.file()["fleet"])
		assert.Equal(t, "Lagre", p.file()["save"])
		assert.Contains(t, p.file()["port"], port)
		assert.Empty(t, out.Replaced)
	}
}

// It is the same for a block of another file, also once that file is gone and only
// the content memory has its wording.
func TestOwnWording_StaysBesideAnotherFile(t *testing.T) {
	p := newHandMade(t)
	p.adds("other.json", `{"a":"Save"}`)
	other := filepath.Join(filepath.Dir(p.target()), "other.json")
	require.NoError(t, os.WriteFile(other, []byte(`{"a":"Arkiver"}`), 0o644))
	p.sources(`{"fleet":"Fleet","save":"Save","port":"Port"}`)
	p.up()
	assert.Equal(t, "Lagre", p.file()["save"])
	assert.Equal(t, "Arkiver", p.fileOf("other.json")["a"])

	require.NoError(t, os.Remove(other))
	require.NoError(t, os.Remove(filepath.Join(p.dir, "src", "other.json")))
	p.sources(`{"fleet":"Fleet","save":"Save","port":"Port of call"}`)
	p.up()
	assert.Equal(t, "Lagre", p.file()["save"])
}

// A wording that somebody approved for the same original and language takes the
// place of one that nobody approved, and the run lists the block with both. An
// imported wording does not.
func TestOwnWording_AnApprovedWordingTakesItsPlace(t *testing.T) {
	for name, tc := range map[string]struct {
		choose func(p *editedLoop)
		want   []output.ReplacedTranslation
	}{
		"approved for the other block": {func(p *editedLoop) {
			p.byHand(map[string]string{"fleet": "Arkiver", "save": "Lagre"})
			p.reads()
			p.approves()
		}, []output.ReplacedTranslation{{File: "src/app.json", Block: "save", Locale: "nb", Before: "Lagre", After: "Arkiver"}}},
		"approved for another original": {choose: func(p *editedLoop) {
			p.sources(`{"fleet":"Store","save":"Save","port":"Port"}`)
			p.byHand(map[string]string{"fleet": "Arkiver", "save": "Lagre"})
			p.reads()
			p.approves()
		}},
		"imported": {choose: func(p *editedLoop) {
			p.up()
			p.remembers("tmx:1", "Save", "Arkiver", "import", "nb")
		}},
		"imported before the first run": {choose: func(p *editedLoop) {
			p.remembers("tmx:1", "Save", "Arkiver", "import", "nb")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			p := newTwoWordings(t)
			tc.choose(p)
			// A new file is the work of the run. It goes over every file.
			p.adds("more.json", `{"m":"More"}`)
			out := p.up()
			assert.Equal(t, tc.want, out.Replaced)
			assert.Equal(t, len(tc.want), out.ReplacedEdits)
			if tc.want == nil {
				assert.Equal(t, "Lagre", p.file()["save"])
				return
			}
			assert.Equal(t, "Arkiver", p.file()["save"])
			var text strings.Builder
			require.NoError(t, out.FormatText(&text))
			assert.Contains(t, text.String(), `src/app.json save (nb): "Lagre", now "Arkiver"`)
		})
	}
}

// A draft that kapi made is no wording of a person. One that somebody approved for
// the same original takes its place, as for any draft.
func TestOwnWording_ADraftOfARunIsReplaced(t *testing.T) {
	p := newUntranslatedLoop(t)
	p.sources(`{"fleet":"Save","save":"Save","port":"Port"}`)
	p.up()
	draft := p.file()["save"]
	require.NotEmpty(t, draft)
	p.byHand(map[string]string{"fleet": "Arkiver", "save": draft, "port": p.file()["port"]})
	p.reads()
	p.approves()
	p.adds("more.json", `{"m":"More"}`)
	out := p.up()
	assert.Equal(t, "Arkiver", p.file()["save"])
	assert.Empty(t, out.Replaced, "nobody wrote the draft")
}

// runs is `kapi run translate`.
func (p *editedLoop) runs() {
	p.t.Helper()
	cmd := NewEnvCommand(p.t.Context(), "run")
	p.a.AddFlowRunFlags(cmd)
	AddProjectFlag(cmd)
	require.NoError(p.t, cmd.Flags().Set("project", p.recipe))
	p.a.SourceLang, p.a.TargetLang = "", ""
	require.NoError(p.t, p.a.RunFromProject(cmd, "translate", p.recipe, RunCmdOptions{}))
}

// `kapi run` and `kapi merge` read no translations into the content memory. They
// leave the ones in the file all the same, and mark one for review once its
// original changes.
func TestOwnWording_StaysInARunBeforeTheFirstUp(t *testing.T) {
	for name, steps := range map[string][]flow.FlowStep{
		"default flow":   nil,
		"translate only": ownFlows["translate only"],
	} {
		t.Run(name, func(t *testing.T) {
			p := newHandMade(t)
			if steps != nil {
				p.flows(steps...)
			}
			p.sources(`{"fleet":"Fleet","save":"Save","port":"Port"}`)
			p.runs()
			out := p.merge()
			assert.Equal(t, "Flåten", p.file()["fleet"])
			assert.Equal(t, "Lagre", p.file()["save"])
			assert.Contains(t, p.file()["port"], "Port")
			assert.Empty(t, out.Replaced)

			p.sources(`{"fleet":"Our fleet","save":"Save","port":"Port"}`)
			p.runs()
			p.merge()
			assert.Equal(t, "Flåten", p.file()["fleet"])
			assert.Equal(t, []string{"fleet"}, p.byHandMarks(), "the first run has the earlier original on record")
		})
	}
}

func TestWriteReplaced(t *testing.T) {
	var list []output.ReplacedTranslation
	for b := range strings.SplitSeq("abcdefghijkl", "") {
		list = append(list, output.ReplacedTranslation{File: "src/app.json", Block: b, Locale: "nb", Before: "Lagre", After: "Arkiver"})
	}
	var text strings.Builder
	output.WriteReplaced(&text, "", list)
	assert.Contains(t, text.String(), output.ReplacedEditsLine(12))
	assert.Contains(t, text.String(), `  src/app.json j (nb): "Lagre", now "Arkiver"`)
	assert.NotContains(t, text.String(), "src/app.json k")
	assert.Contains(t, text.String(), "and 2 more, which --json lists")

	data, err := json.Marshal(output.MergeStoreOutput{Replaced: list[:1], ReplacedEdits: 1})
	require.NoError(t, err)
	assert.Contains(t, string(data), `"replaced":[{"file":"src/app.json","block":"a","locale":"nb","before":"Lagre","after":"Arkiver"}]`)

	text.Reset()
	output.WriteReplaced(&text, "", nil)
	assert.Empty(t, text.String())
}
