package host

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An embedded run (the desktop app, the `up` agent tool) reads a server run's
// result out of the plugin's document. What the record says about the run,
// the watch and the translations the pull could not write reaches that caller:
// a run that wrote all but one translation must not read as one that wrote
// them all.
func TestParseUpResultStream_CarriesWhatAServerRunSaysOnTop(t *testing.T) {
	out, err := parseUpResultStream([]byte(
		`{"type":"run_started","id":"r1"}` + "\n" +
			`{"type":"watch_ended","id":"r1","reason":"timeout","stage":"settle_source"}` + "\n" +
			`{"type":"result","flow":"default (server)","passes":1,"converged":false,` +
			`"run":{"id":"r1","state":"running","passes":1,"stage":"ai_translate"},` +
			`"watch":{"complete":false,"reason":"timeout","stage":"settle_source","detail":"d"},` +
			`"unwritten":[{"file":"site/fr.json","block":"body","language":"fr","reason":"unsupported: the block is marked as code"}],` +
			`"pull_skipped":true}` + "\n"))
	require.NoError(t, err)

	require.NotNil(t, out.Run, "the result names the run")
	assert.Equal(t, ServerRun{ID: "r1", State: "running", Passes: 1, Stage: "ai_translate"}, *out.Run)
	require.NotNil(t, out.Watch, "and says whether the caller saw all of it")
	assert.Equal(t, RunWatch{Complete: false, Reason: "timeout", Stage: "settle_source", Detail: "d"}, *out.Watch)
	require.Len(t, out.Unwritten, 1, "and lists the translations the pull could not write")
	assert.Equal(t, "site/fr.json", out.Unwritten[0].File)
	assert.Equal(t, "body", out.Unwritten[0].Block)
	assert.Equal(t, "fr", out.Unwritten[0].Language)
	assert.Contains(t, out.Unwritten[0].Reason, "marked as code")
	assert.True(t, out.PullSkipped)
}

// A local run, and a server run that says nothing on top, carry none of it.
func TestParseUpResultStream_ALocalResultCarriesNoRun(t *testing.T) {
	out, err := parseUpResultStream([]byte(`{"type":"result","flow":"default","passes":1,"converged":true}` + "\n"))
	require.NoError(t, err)
	assert.Nil(t, out.Run)
	assert.Nil(t, out.Watch)
	assert.Empty(t, out.Unwritten)
	assert.False(t, out.PullSkipped)

	raw, err := json.Marshal(out)
	require.NoError(t, err)
	for _, key := range []string{`"run"`, `"watch"`, `"unwritten"`, `"pull_skipped"`} {
		assert.NotContains(t, string(raw), key, "a result with none of it does not carry the key")
	}
}

// The embedded caller shows the result to a person. A block's name, a run's
// id and a reason are the server's text, and reach it through the rule a
// terminal line gets: no control character, and a bounded length.
func TestParseUpResultStream_TextFromTheServerIsMadePlain(t *testing.T) {
	out, err := parseUpResultStream([]byte(
		`{"type":"result","flow":"default (server)",` +
			`"run":{"id":"r1\u001b[2K\nforged","state":"running\u202e","stage":"later\r\nline"},` +
			`"watch":{"complete":false,"reason":"timeout\u0007","stage":"s\u001b[1A","detail":"gateway\nsaid"},` +
			`"unwritten":[{"file":"site/fr.json\u001b[2K","block":"body\r\nforged","language":"fr\u0007","reason":"refused\nEvery translation was written."}]}` + "\n"))
	require.NoError(t, err)

	texts := []string{
		out.Run.ID, out.Run.State, out.Run.Stage,
		out.Watch.Reason, out.Watch.Stage, out.Watch.Detail,
		out.Unwritten[0].File, out.Unwritten[0].Block, out.Unwritten[0].Language, out.Unwritten[0].Reason,
	}
	for _, text := range texts {
		for _, r := range text {
			assert.False(t, r < 0x20 || r == 0x7f || r == 0x202e, "the character %U is in %q", r, text)
		}
	}
	assert.Equal(t, "r1 [2K forged", out.Run.ID)
	assert.Equal(t, "body  forged", out.Unwritten[0].Block)
}
