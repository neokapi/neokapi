package host

import (
	"bytes"
	"context"
	"testing"

	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/project"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sinkOf resolves the sink a run with this -o has, outside a project.
func sinkOf(t *testing.T, inputs []string, output string) runSink {
	t.Helper()
	a := &App{}
	a.InitRegistries()
	cmd := NewEnvCommand(context.Background(), "run")
	a.AddFlowRunFlags(cmd)
	if output != "" {
		require.NoError(t, cmd.Flags().Set("output", output))
	}
	sink, err := a.resolveRunSink(cmd, nil, inputs)
	require.NoError(t, err)
	return sink
}

// With no -o and no sink: in the flow, a run in a project keeps its result
// there and a run outside one writes a file. A convergence pass writes files in
// either place, whatever the flow declares.
func TestResolveRunSink(t *testing.T) {
	declared := &flow.StepsSpec{Sink: "none"}
	inProject := &project.ProjectContext{Project: &project.KapiProject{}}
	for _, tt := range []struct {
		name     string
		project  *project.ProjectContext
		spec     *flow.StepsSpec
		output   []string // the values -o is set to, in order
		converge bool
		want     flow.BindingKind
	}{
		{name: "outside a project", want: flow.BindingFile},
		{name: "in a project", project: inProject, want: flow.BindingStore},
		{name: "sink of the flow", project: inProject, spec: declared, want: flow.BindingNone},
		{name: "-o over the sink of the flow", project: inProject, spec: declared, output: []string{"a.json"}, want: flow.BindingFile},
		{name: "empty -o asks for the default file", project: inProject, spec: declared, output: []string{""}, want: flow.BindingFile},
		{name: "convergence pass", project: inProject, spec: declared, converge: true, want: flow.BindingFile},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := &App{}
			a.InitRegistries()
			a.ProjectContext, a.convergeWriteFiles = tt.project, tt.converge
			cmd := NewEnvCommand(context.Background(), "run")
			a.AddFlowRunFlags(cmd)
			for _, out := range tt.output {
				require.NoError(t, cmd.Flags().Set("output", out))
			}
			sink, err := a.resolveRunSink(cmd, tt.spec, []string{"en.json"})
			require.NoError(t, err)
			assert.Equal(t, tt.want, sink.Kind())
		})
	}
}

// A store sink needs a project to keep the result in.
func TestResolveRunSinkStoreOutsideAProject(t *testing.T) {
	a := &App{}
	a.InitRegistries()
	cmd := NewEnvCommand(context.Background(), "run")
	a.AddFlowRunFlags(cmd)
	require.NoError(t, cmd.Flags().Set("output", "store:"))
	_, err := a.resolveRunSink(cmd, nil, []string{"en.json"})
	require.ErrorContains(t, err, "this run has none")
}

func TestExplainBindings(t *testing.T) {
	tests := []struct {
		name   string
		flow   string
		inputs []string
		output string
		want   string
	}{
		{"file to file", "translate", []string{"a.json"}, "b.json", "flow translate: file(a.json) → file(b.json)\n"},
		{"file to default file", "translate", []string{"a.json"}, "", "flow translate: file(a.json) → file\n"},
		{"kpz in place is process-only", "translate", []string{"work.kpz"}, "", "flow translate: store(work.kpz) → store\n"},
		{"no input sources from store", "qa", nil, "", "flow qa: store → store\n"},
		{"store to interchange", "extract", []string{"store:"}, "xliff:hand.xliff", "flow extract: store → interchange(hand.xliff)\n"},
		{"file to none for analysis", "qa", []string{"a.json"}, "none", "flow qa: file(a.json) → none\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := explainBindings(&buf, tt.flow, tt.inputs, sinkOf(t, tt.inputs, tt.output)); err != nil {
				t.Fatalf("explainBindings: %v", err)
			}
			if got := buf.String(); got != tt.want {
				t.Errorf("explainBindings = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExplainProjectFlowRun(t *testing.T) {
	tests := []struct {
		name    string
		flow    string
		inputs  []string
		output  string
		locales []string
		want    string
	}{
		{
			"multi input all locales", "memory-recycle",
			[]string{"a/demo.yaml", "b/demo.yaml"}, "", []string{"nb", "de"},
			"flow memory-recycle: file(a/demo.yaml) → file\n" +
				"flow memory-recycle: file(b/demo.yaml) → file\n" +
				"locales: nb, de\n",
		},
		{
			"single input explicit output", "memory-recycle",
			[]string{"a.json"}, "out.json", []string{"nb"},
			"flow memory-recycle: file(a.json) → file(out.json)\nlocales: nb\n",
		},
		{
			"source-only pass omits empty locale", "lint",
			[]string{"a.json"}, "", []string{""},
			"flow lint: file(a.json) → file\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := explainProjectFlowRun(&buf, tt.flow, tt.inputs, sinkOf(t, tt.inputs, tt.output), tt.locales); err != nil {
				t.Fatalf("explainProjectFlowRun: %v", err)
			}
			if got := buf.String(); got != tt.want {
				t.Errorf("explainProjectFlowRun = %q, want %q", got, tt.want)
			}
		})
	}
}
