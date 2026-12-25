package host

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/neokapi/neokapi/core/plugin/manifest"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/project/projecttest"
	"github.com/neokapi/neokapi/host/pluginhost"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The MCP `up` tool ran the loop in-process whatever the recipe said. In a
// server-connected project a human's `kapi up` pushes, converges on the org's
// keys and pulls the results; the agent's `up` did none of that: it spent the
// user's own provider on a local loop and left the server holding the state the
// team reviews from. The venue is one decision now, and both surfaces make it.

// newVenueTestProject writes a recipe that binds a convergence venue (or does
// not) and returns the recipe path. The venue is registered as an extension,
// exactly as a platform plugin registers it, so this exercises the registered
// venue rather than a key name the framework would have to know.
func newVenueTestProject(t *testing.T, connected bool) string {
	t.Helper()
	// Dogfood isolation contract (CLAUDE.md): pin every root this could inherit.
	t.Setenv("KAPI_CONFIG_DIR", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("KAPI_PLUGINS_DIR_ONLY", "1")
	t.Setenv("KAPI_PLUGINS_DIR", t.TempDir())
	t.Setenv("KAPI_NO_PROJECT", "1")

	projecttest.ResetExtensions()
	t.Cleanup(projecttest.ResetExtensions)
	project.RegisterExtensionGroup("platform", []project.Extension{
		{Name: "server", Scope: project.ScopeProject, Venue: true},
	})

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "src"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "en.json"),
		[]byte(`{"greeting":"Hello world"}`), 0o644))

	recipe := filepath.Join(dir, project.RecipeFileName)
	// The local venue really runs: the flow translates with the deterministic
	// demo provider, so a local fallback costs no key, no network and no spend.
	body := `version: v1
name: VenueTest
defaults:
  source_language: en
  target_languages: [nb]
  translate_after: none
  flow: translate
collections:
  - name: app
    path: src/en.json
    target: src/{lang}.json
flows:
  translate:
    steps:
      - tool: translate
        config:
          provider: demo
`
	if connected {
		body += `server:
  url: https://bowrain.example/ws/venue-test
  converge: manual
`
	}
	require.NoError(t, os.WriteFile(recipe, []byte(body), 0o644))
	layout, err := project.LayoutFor(recipe)
	require.NoError(t, err)
	require.NoError(t, project.EnsureLayout(layout))
	return recipe
}

// serverUpStub is a stub plugin owning the `server-up` plumbing. It records the
// argv kapi dispatched and answers with the NDJSON document the real plumbing
// writes under --json, so a caller that dispatches gets a result and a caller
// that does not leaves no trace.
type serverUpStub struct {
	host     *pluginhost.Host
	argsFile string
}

func newServerUpStub(t *testing.T) *serverUpStub {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script plugin stub is not portable to Windows")
	}
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "argv")
	binPath := filepath.Join(dir, "kapi-venue-stub")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > " + argsFile + "\n" +
		`echo '{"type":"locale","locale":"nb"}'` + "\n" +
		`echo '{"type":"result","flow":"server-venue","passes":2,"converged":true,"materialized_files":3}'` + "\n"
	require.NoError(t, os.WriteFile(binPath, []byte(script), 0o755))

	m := &manifest.Manifest{
		ManifestVersion: manifest.CurrentVersion,
		Plugin:          "venue-stub",
		Version:         "0.0.1",
		Binary:          filepath.Base(binPath),
		Capabilities: manifest.Capabilities{
			Commands: []manifest.Command{{Name: serverUpCommand, Hidden: true, Flags: serverUpStubFlags}},
		},
	}
	require.NoError(t, m.Validate())

	p := &pluginhost.Plugin{
		Dir:        dir,
		BinaryPath: binPath,
		Manifest:   m,
		Source:     pluginhost.Source{Order: 1, Label: "test", Path: dir},
	}
	return &serverUpStub{host: pluginhost.NewHost([]*pluginhost.Plugin{p}, nil), argsFile: argsFile}
}

// dispatchedArgs returns the argv the stub was run with, or nil when it was
// never run.
func (s *serverUpStub) dispatchedArgs(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(s.argsFile)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	var args []string
	for line := range strings.SplitSeq(string(raw), "\n") {
		if line != "" {
			args = append(args, line)
		}
	}
	return args
}

// Under a redaction rule no run goes to the plumbing, since both of its runs
// push. A plan and a project with no server send nothing, so they run here.
func TestResolveUpVenue_RefusesToPushARedactedProject(t *testing.T) {
	for _, tc := range []struct {
		name      string
		connected bool
		opts      UpVenueOptions
		refused   bool
	}{
		{name: "at the server", connected: true, refused: true},
		{name: "here, then pushed", connected: true, opts: UpVenueOptions{Local: true}, refused: true},
		{name: "server demanded", connected: true, opts: UpVenueOptions{ForceServer: true}, refused: true},
		{name: "a plan", connected: true, opts: UpVenueOptions{Plan: true}},
		{name: "no server"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recipe := newVenueTestProject(t, tc.connected)
			data, err := os.ReadFile(recipe)
			require.NoError(t, err)
			data = bytes.Replace(data, []byte("defaults:\n"), []byte("defaults:\n  redaction: {enabled: true, rules: no-such-file.yaml}\n"), 1)
			require.NoError(t, os.WriteFile(recipe, data, 0o644))

			dec, err := (&App{PluginHost: newServerUpStub(t).host}).ResolveUpVenue(recipe, tc.opts)
			if !tc.refused {
				require.NoError(t, err)
				assert.Equal(t, UpVenueLocal, dec.Venue)
				return
			}
			var refused *project.RedactedPushError
			require.ErrorAs(t, err, &refused)
			assert.Nil(t, dec.Route, "nothing to dispatch to")
		})
	}
}

// TestResolveUpVenue is the decision table both surfaces share.
func TestResolveUpVenue(t *testing.T) {
	cases := []struct {
		name       string
		connected  bool
		plumbing   bool
		opts       UpVenueOptions
		wantVenue  UpVenue
		wantErr    string
		wantServer bool
	}{
		{name: "no venue bound runs here", wantVenue: UpVenueLocal},
		{name: "venue bound but no plumbing fails", connected: true, wantErr: "kapi plugin install bowrain", wantServer: true},
		{
			name: "local without plumbing runs here", connected: true,
			opts: UpVenueOptions{Local: true}, wantVenue: UpVenueLocal, wantServer: true,
		},
		{name: "venue bound with plumbing dispatches", connected: true, plumbing: true, wantVenue: UpVenueServer, wantServer: true},
		{
			name: "local still dispatches so the server is pushed", connected: true, plumbing: true,
			opts: UpVenueOptions{Local: true}, wantVenue: UpVenueServer, wantServer: true,
		},
		{
			name: "plan never dispatches", connected: true, plumbing: true,
			opts: UpVenueOptions{Plan: true}, wantVenue: UpVenueLocal, wantServer: true,
		},
		{
			name: "server demanded without a venue fails", plumbing: true,
			opts: UpVenueOptions{ForceServer: true}, wantErr: "needs a project connected",
		},
		{
			name: "server demanded without plumbing fails", connected: true,
			opts: UpVenueOptions{ForceServer: true}, wantErr: "kapi plugin install bowrain", wantServer: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recipe := newVenueTestProject(t, tc.connected)
			a := &App{}
			if tc.plumbing {
				a.PluginHost = newServerUpStub(t).host
			}

			dec, err := a.ResolveUpVenue(recipe, tc.opts)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantVenue, dec.Venue)
			assert.Equal(t, tc.wantServer, dec.HasServer)
			if tc.wantVenue == UpVenueServer {
				require.NotNil(t, dec.Route, "the server venue must carry the route it dispatches to")
				assert.Equal(t, "https://bowrain.example/ws/venue-test", dec.ServerURL)
			} else {
				assert.Nil(t, dec.Route)
			}
		})
	}
}

// toolErrorFrom turns an MCP tool error result into a Go error so a caller can
// assert on the message.
func toolErrorFrom(res *mcp.CallToolResult) error {
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return &mcpToolError{msg: strings.Join(parts, "")}
}

type mcpToolError struct{ msg string }

func (e *mcpToolError) Error() string { return e.msg }

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}

// TestRunUpDispatch_ServerVenueForwardsTheEmbeddedOptions pins the option
// mapping: what an embedded caller asks for must reach the plumbing as the
// flags it parses, or the agent's knobs silently stop working at the venue.
func TestRunUpDispatch_ServerVenueForwardsTheEmbeddedOptions(t *testing.T) {
	recipe := newVenueTestProject(t, true)
	stub := newServerUpStub(t)
	a := &App{PluginHost: stub.host}

	out, err := a.RunUpDispatch(context.Background(), recipe, "", UpOptions{
		UntilGate:   true,
		MaxPasses:   3,
		Jobs:        2,
		NoChecks:    true,
		Materialize: true,
		Local:       true,
	})
	require.NoError(t, err)
	require.NotNil(t, out)

	args := stub.dispatchedArgs(t)
	for _, want := range []string{"--passes=3", "--jobs=2", "--no-checks=true", "--materialize=true", "--local=true"} {
		assert.Contains(t, args, want)
	}
}

// TestRunUpDispatch_LocalVenueRunsTheLoopHere: with the plumbing absent, a
// connected recipe converges on this machine when the caller asks for that.
func TestRunUpDispatch_LocalVenueRunsTheLoopHere(t *testing.T) {
	recipe := newVenueTestProject(t, true)
	a := &App{}
	a.SourceLang = "en"

	out, err := a.RunUpDispatch(context.Background(), recipe, "", UpOptions{
		UntilGate: false,
		MaxPasses: 1,
		NoChecks:  true,
		Local:     true,
	})
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.NotEqual(t, "server-venue", out.Flow)
}

// TestParseUpResultStream reads the venue's document the way the dispatcher
// does: progress lines are skipped and the closing record is the result.
func TestParseUpResultStream(t *testing.T) {
	t.Run("the closing record is the result", func(t *testing.T) {
		out, err := parseUpResultStream([]byte(
			"{\"type\":\"locale\",\"locale\":\"nb\"}\n" +
				"{\"type\":\"result\",\"flow\":\"remote\",\"converged\":true}\n"))
		require.NoError(t, err)
		assert.Equal(t, "remote", out.Flow)
		assert.True(t, out.Converged)
	})

	t.Run("a document with no result is an error", func(t *testing.T) {
		_, err := parseUpResultStream([]byte("{\"type\":\"locale\"}\n"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no result record")
	})

	t.Run("plugin noise between records is tolerated", func(t *testing.T) {
		out, err := parseUpResultStream([]byte(
			"Pushing local changes...\n{\"type\":\"result\",\"flow\":\"remote\"}\n"))
		require.NoError(t, err)
		assert.Equal(t, "remote", out.Flow)
	})

	// The proposal is made in the push phase and reported on its own line, long
	// before the result is known. Folding it onto the result is what carries the
	// review link past the venue boundary: to the host's own summary, to the
	// `up` MCP tool, and to a CI job summary built from either.
	t.Run("a proposed change-set is folded onto the result with its review link", func(t *testing.T) {
		out, err := parseUpResultStream([]byte(
			`{"type":"changeset","concepts_proposed":57,"changeset_id":"EMezX9AS",` +
				`"changeset_url":"https://bowrain.cloud/acme/context/changes/EMezX9AS"}` + "\n" +
				`{"type":"result","flow":"remote","converged":true}` + "\n"))
		require.NoError(t, err)
		assert.Equal(t, 57, out.ConceptsProposed)
		assert.Equal(t, "EMezX9AS", out.ChangesetID)
		assert.Equal(t, "https://bowrain.cloud/acme/context/changes/EMezX9AS", out.ChangesetURL)
	})

	// A venue that cannot name a review surface still names the change-set. The
	// id is the handle every other surface takes, so it travels on its own
	// rather than being withheld for want of a link.
	t.Run("a proposal with no review link keeps its id", func(t *testing.T) {
		out, err := parseUpResultStream([]byte(
			`{"type":"changeset","concepts_proposed":3,"changeset_id":"EMezX9AS"}` + "\n" +
				`{"type":"result","flow":"remote"}` + "\n"))
		require.NoError(t, err)
		assert.Equal(t, "EMezX9AS", out.ChangesetID)
		assert.Empty(t, out.ChangesetURL)
	})

	t.Run("a run that proposed nothing carries no change-set", func(t *testing.T) {
		out, err := parseUpResultStream([]byte(`{"type":"result","flow":"remote"}` + "\n"))
		require.NoError(t, err)
		assert.Zero(t, out.ConceptsProposed)
		assert.Empty(t, out.ChangesetID)
		assert.Empty(t, out.ChangesetURL)
	})
}

// TestConvergeOutputReportsWhereToReviewAProposal covers the text summary a
// person reads at the end of `kapi up`.
//
// The run said "proposed 57 governed terminology edit(s) in change-set
// EMezX9AS" and stopped there, which names something the reader has no way to
// reach: finding the review surface meant grepping the frontend's route table.
func TestConvergeOutputReportsWhereToReviewAProposal(t *testing.T) {
	tests := []struct {
		name       string
		out        ConvergeOutput
		wantsLink  bool
		wantsCount bool
	}{
		{
			name: "a proposal with a review link prints it",
			out: ConvergeOutput{
				Flow: "converge", Passes: 1, Converged: true,
				ConceptsProposed: 57,
				ChangesetID:      "EMezX9AS",
				ChangesetURL:     "https://bowrain.cloud/acme/context/changes/EMezX9AS",
			},
			wantsLink: true, wantsCount: true,
		},
		{
			name: "a proposal with no review link degrades to the id alone",
			out: ConvergeOutput{
				Flow: "converge", Passes: 1, Converged: true,
				ConceptsProposed: 57,
				ChangesetID:      "EMezX9AS",
			},
			wantsLink: false, wantsCount: true,
		},
		{
			name: "a monolingual run reports its proposal too",
			out: ConvergeOutput{
				Flow: "converge", Passes: 1, Monolingual: true,
				ConceptsProposed: 2,
				ChangesetID:      "EMezX9AS",
				ChangesetURL:     "https://bowrain.cloud/acme/context/changes/EMezX9AS",
			},
			wantsLink: true, wantsCount: true,
		},
		{
			name:      "a run that proposed nothing says nothing",
			out:       ConvergeOutput{Flow: "converge", Passes: 1, Converged: true},
			wantsLink: false, wantsCount: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			require.NoError(t, tc.out.FormatText(&buf))
			got := buf.String()

			if tc.wantsCount {
				assert.Contains(t, got, "change-set EMezX9AS",
					"a proposed change-set must be named in the summary")
			} else {
				assert.NotContains(t, got, "change-set")
			}
			if tc.wantsLink {
				assert.Contains(t, got, "Review it at https://bowrain.cloud/acme/context/changes/EMezX9AS",
					"the review link is the whole point: an id with no link is a surface the reader has to go and find")
			} else {
				assert.NotContains(t, got, "Review it at")
			}
		})
	}
}

// TestConvergeAISetup_FollowsTheVenue pins the setup check to the dispatch: a
// run whose loop the server executes uses the server's provider and keys, so
// it needs no model and no key on this machine. The same project run here,
// under --local or with no plumbing to dispatch to, still needs them.
func TestConvergeAISetup_FollowsTheVenue(t *testing.T) {
	const (
		noProvider = "provider: demo"
		anthropic  = "provider: anthropic"
	)
	cases := []struct {
		name      string
		connected bool
		plumbing  bool
		local     bool
		step      string
		want      AISetupKind
	}{
		{name: "server run needs no model", connected: true, plumbing: true, step: noProvider, want: AISetupNone},
		{name: "server run needs no key", connected: true, plumbing: true, step: anthropic, want: AISetupNone},
		{name: "local run in a connected project needs a model", connected: true, plumbing: true, local: true, step: noProvider, want: AISetupChooseModel},
		{name: "local run in a connected project needs the key", connected: true, plumbing: true, local: true, step: anthropic, want: AISetupMissingCredential},
		{name: "local run without plumbing needs a model", connected: true, local: true, step: noProvider, want: AISetupChooseModel},
		{name: "project with no venue needs a model", plumbing: true, step: noProvider, want: AISetupChooseModel},
		{name: "project with no venue needs the key", plumbing: true, step: anthropic, want: AISetupMissingCredential},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recipe := newVenueTestProject(t, tc.connected)
			clearProviderEnv(t)
			raw, err := os.ReadFile(recipe)
			require.NoError(t, err)
			step := tc.step
			if step == noProvider {
				// A translate step that names no provider: only a model
				// choice answers it.
				step = "{}"
				raw = bytes.Replace(raw, []byte("config:\n          provider: demo"), []byte("config: "+step), 1)
			} else {
				raw = bytes.Replace(raw, []byte(noProvider), []byte(step), 1)
			}
			require.NoError(t, os.WriteFile(recipe, raw, 0o644))
			proj, err := project.Load(recipe)
			require.NoError(t, err)

			a := &App{}
			a.SourceLang = "en"
			if tc.plumbing {
				a.PluginHost = newServerUpStub(t).host
			}
			need, err := a.ConvergeAISetup(context.Background(), proj, recipe, UpOptions{Local: tc.local}.VenueOptions(), nil)
			require.NoError(t, err)
			assert.Equal(t, tc.want, need.Kind)
		})
	}
}

// A recycle-only pass, a pre-review and a run with its own AI settings run on
// this machine. In a connected project the embedded dispatch refuses them for
// a server run, and with Local it forwards them to the plumbing, which runs
// this machine's loop.
func TestRunUpDispatch_LocalRunsTheLocalOnlyOptions(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts UpOptions
		flag string
	}{
		{"recycle-only", UpOptions{RecycleOnly: true}, "--recycle-only=true"},
		{"pre-review", UpOptions{PreReview: true}, "--pre-review=true"},
		{"run config", UpOptions{RunConfig: map[string]any{"provider": "demo", "model": "m1"}}, "--provider=demo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recipe := newVenueTestProject(t, true)
			stub := newServerUpStub(t)
			a := &App{PluginHost: stub.host}

			_, err := a.RunUpDispatch(t.Context(), recipe, "", tc.opts)
			require.ErrorContains(t, err, "pass local to run it here")
			assert.Nil(t, stub.dispatchedArgs(t), "a server run is refused before dispatch")

			local := tc.opts
			local.Local = true
			_, err = a.RunUpDispatch(t.Context(), recipe, "", local)
			require.NoError(t, err)
			assert.Contains(t, stub.dispatchedArgs(t), tc.flag)
			assert.Contains(t, stub.dispatchedArgs(t), "--local=true")
			if tc.opts.RunConfig != nil {
				assert.Contains(t, stub.dispatchedArgs(t), "--model=m1")
			}
		})
	}
}

// --server on a recipe that does not load says what is wrong with the recipe,
// where asking it to be connected would send the reader to a block it has.
func TestResolveUpVenue_ServerSaysWhyTheRecipeDoesNotLoad(t *testing.T) {
	recipe := writeRecipe(t, "version: v1\nbowrain:\n  url: https://bowrain.example/acme/p123\n")
	_, loadErr := project.Load(recipe)
	require.Error(t, loadErr)

	_, err := (&App{}).ResolveUpVenue(recipe, UpVenueOptions{ForceServer: true})
	require.EqualError(t, err, loadErr.Error())
}
