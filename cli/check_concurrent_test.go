package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCheck_ConcurrentReportMatchesSerial: a check of a whole project reads
// and analyzes its files concurrently, and the report is the one a check of
// the files one at a time produces, finding for finding and analyzer for
// analyzer, in the same order. Only the timings differ.
func TestCheck_ConcurrentReportMatchesSerial(t *testing.T) {
	t.Setenv("KAPI_NO_PROJECT", "")
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "docs"), 0o755))
	recipe := `version: v1
name: concurrent
defaults:
  source_language: en
collections:
  - name: docs
    content:
      - path: "docs/*.md"
`
	require.NoError(t, os.WriteFile(filepath.Join(root, "kapi.yaml"), []byte(recipe), 0o644))
	profile := `name: concurrent
description: One pattern, so some files fail.
tone:
  personality: [plain]
  formality: formal
style:
  prohibited_patterns:
    - regex: '\bseamless\b'
      description: Marketing superlative
`
	require.NoError(t, os.WriteFile(layoutVoicePath(t, root), []byte(profile), 0o644))
	for i := range 60 {
		body := fmt.Sprintf("# Page %d\n\nA plain paragraph about page %d.\n", i, i)
		if i%3 == 0 {
			body += "\nA seamless  paragraph with a doubled space.\n"
		}
		require.NoError(t, os.WriteFile(filepath.Join(root, "docs", fmt.Sprintf("p%02d.md", i)), []byte(body), 0o644))
	}
	t.Chdir(root)

	run := func(procs int) map[string]any {
		defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(procs))
		a := &App{}
		report, err := a.ComputeCheck(NewCheckCmd(a), nil)
		require.NoError(t, err)
		raw, err := json.Marshal(report)
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, json.Unmarshal(raw, &out))
		return withoutTimings(out).(map[string]any)
	}
	serial := run(1)
	concurrent := run(8)
	require.NotEmpty(t, serial["findings"])
	assert.Equal(t, serial, concurrent)
}

// withoutTimings drops the fields of a report that measure the run rather
// than describe the content: durations and the evaluation's instant.
func withoutTimings(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for _, k := range []string{"duration_ms", "timings", "at"} {
			delete(v, k)
		}
		for k, x := range v {
			v[k] = withoutTimings(x)
		}
	case []any:
		for i, x := range v {
			v[i] = withoutTimings(x)
		}
	}
	return v
}
