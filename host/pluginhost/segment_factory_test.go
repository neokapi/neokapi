//go:build !js

package pluginhost

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/plugin/manifest"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/segment"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const segSchemaJSON = `{
  "title": "Test SaT",
  "type": "object",
  "properties": {
    "sat_model": { "type": "string", "title": "SaT Model", "ui:order": 10 },
    "threshold": { "type": "number", "title": "Threshold", "minimum": 0, "maximum": 1, "ui:order": 20 }
  }
}`

// makeSegmenterPlugin assembles a plugin install dir whose manifest declares a
// single segmenter (with a parameter schema) and whose binary is the fakedaemon.
func makeSegmenterPlugin(t *testing.T, daemonBin, pluginName, engineName string) *Plugin {
	t.Helper()
	dir := t.TempDir()
	binDest := filepath.Join(dir, "fakedaemon")
	linkFakeDaemon(t, daemonBin, binDest)

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "segment"), 0o755))
	schemaPath := filepath.Join("segment", "engine.json")
	require.NoError(t, os.WriteFile(filepath.Join(dir, schemaPath), []byte(segSchemaJSON), 0o644))

	m := &manifest.Manifest{
		ManifestVersion: manifest.CurrentVersion,
		Plugin:          pluginName,
		Version:         "0.0.1",
		Binary:          "fakedaemon",
		Capabilities: manifest.Capabilities{
			Segmenters: []manifest.Segmenter{{
				Name:        engineName,
				DisplayName: "Test ML segmenter",
				Description: "deterministic test segmenter",
				Schema:      schemaPath,
			}},
		},
		Daemon: &manifest.DaemonConfig{StartupTimeoutSeconds: 5},
	}
	require.NoError(t, m.Validate())

	enc, err := json.MarshalIndent(m, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.json"), enc, 0o644))

	return &Plugin{
		Dir:        dir,
		BinaryPath: binDest,
		Manifest:   m,
		Source:     Source{Order: 1, Label: "test", Path: dir},
	}
}

var engineNameSeq atomic.Int64

// uniqueEngineName mints an engine name no earlier test has used.
//
// core/segment's registry is process-global and offers no unregister, and
// RegisterModeCSegmenters registers through segment.RegisterIfAbsent. A fixed
// engine name therefore only registers on the first pass: under `go test
// -count=N` (N>1) the same test body runs again in the same process, the name
// is already taken, RegisterIfAbsent returns false, and the assertion that a
// new engine was registered fails — deterministically, independent of load or
// ordering.
func uniqueEngineName(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, engineNameSeq.Add(1))
}

func TestRegisterModeCSegmenters_RegistersEngineWithSchema(t *testing.T) {
	bin := buildFakeDaemon(t)
	engine := uniqueEngineName("test-seg-schema")
	plugin := makeSegmenterPlugin(t, bin, "seg-plugin", engine)
	host := NewHost([]*Plugin{plugin}, nil)
	pool := daemonPoolWithBridgeEnv(t)
	t.Cleanup(pool.Shutdown)

	require.True(t, RegisterModeCSegmenters(host, pool), "a new engine was registered")

	desc, ok := segment.Lookup(engine)
	require.True(t, ok, "engine registered into the segment registry")
	assert.Equal(t, "Test ML segmenter", desc.Label)
	require.NotNil(t, desc.Schema, "engine carries the manifest schema")
	assert.Contains(t, desc.Schema.Properties, "sat_model")
	assert.Contains(t, desc.Schema.Properties, "threshold")

	// Idempotent: re-registering the same plugin does not add it again.
	assert.False(t, RegisterModeCSegmenters(host, pool), "re-scan adds nothing new")
}

// An engine counts as sending text to a service unless its manifest states
// otherwise.
func TestSegmenterSideEffects(t *testing.T) {
	const call, sends, runs = schema.SideEffectAPICall, schema.SideEffectRemoteSourceEgress, schema.SideEffectProcessExec
	for name, tc := range map[string]struct {
		states []string
		want   []schema.SideEffect
	}{
		"no statement":           {nil, []schema.SideEffect{sends}},
		"nothing":                {[]string{}, nil},
		"a service":              {[]string{"remote-source-egress"}, []schema.SideEffect{sends}},
		"a model":                {[]string{"api-call"}, []schema.SideEffect{call, sends}},
		"a model on the machine": {[]string{"api-call", "local-model"}, []schema.SideEffect{call}},
		"only local-model":       {[]string{"local-model"}, []schema.SideEffect{call}},
		"a model on the machine and a service": {
			[]string{"local-model", "remote-source-egress"}, []schema.SideEffect{call, sends},
		},
		"a program": {[]string{"process-exec"}, []schema.SideEffect{runs}},
	} {
		t.Run(name, func(t *testing.T) {
			desc := segment.EngineDescriptor{SideEffects: segmenterSideEffects(manifest.Segmenter{SideEffects: tc.states})}
			assert.Equal(t, tc.want, desc.SideEffectsWith(nil))
		})
	}
}

func TestRegisterModeCSegmenters_SegmentOverDaemon(t *testing.T) {
	bin := buildFakeDaemon(t)
	engine := uniqueEngineName("test-seg-run")
	plugin := makeSegmenterPlugin(t, bin, "seg-plugin-run", engine)
	host := NewHost([]*Plugin{plugin}, nil)
	pool := daemonPoolWithBridgeEnv(t)
	t.Cleanup(pool.Shutdown)
	require.True(t, RegisterModeCSegmenters(host, pool))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	runs := []model.Run{{Text: &model.TextRun{Text: "Hello world. How are you?"}}}

	// The fake daemon returns an interior boundary after each '.', so this text
	// yields two segments.
	seg, err := segment.Build(engine, segment.BaseConfig{}, map[string]any{"sat_model": "sat-3l-sm"})
	require.NoError(t, err)
	spans, err := seg.Segment(ctx, runs, model.LocaleID("en"))
	require.NoError(t, err)
	assert.Len(t, spans, 2, "one interior boundary → two segments")

	// The error path surfaces the daemon's in-band error.
	failSeg, err := segment.Build(engine, segment.BaseConfig{}, map[string]any{"fail": "1"})
	require.NoError(t, err)
	_, err = failSeg.Segment(ctx, runs, model.LocaleID("en"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "forced failure")
}
