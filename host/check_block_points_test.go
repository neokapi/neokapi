package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/core/check"
)

// blockPointsProject ships one strings file on desktop. A selector places
// its tab labels on mobile and its shared strings on both. The mobile voice
// prohibits "utilize", and the desktop voice prohibits "click", so each block
// reports what the voice of each point it sits at forbids.
func blockPointsProject(t *testing.T) string {
	t.Helper()
	isolateCheckExecution(t)
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	write("kapi.yaml", `version: v1
name: block-points
defaults:
  source_language: en
profiles:
  mobile:
    channels: [app]
  desktop:
    channels: [app]
collections:
  - name: ui
    channel: desktop/app
    source_only: true
    content:
      - path: "ui/strings.json"
        blocks:
          - keys: ["tabs.*"]
            channels: [mobile/app]
            constraints: {max_chars: 10}
          - keys: ["shared.*"]
            channels: [mobile/app, desktop/app]
`)
	write(".kapi/profiles/mobile/voice.yaml", `id: mobile
name: Mobile
style:
  prohibited_patterns:
    - regex: '(?i)\butilize\b'
      description: write "use", not utilize
`)
	write(".kapi/profiles/desktop/voice.yaml", `id: desktop
name: Desktop
style:
  prohibited_patterns:
    - regex: '(?i)\bclick\b'
      description: write "select", not click
`)
	write("ui/strings.json", `{
  "tabs": {"home": "Utilize home", "settings": "Click the account settings"},
  "shared": {"ok": "Click to utilize"},
  "body": "Click here to utilize it"
}
`)
	readProjectContext(t, root)
	return root
}

// A selector places blocks of one file at points of their own: each block is
// held to the voice of every point it sits at, and its findings name that
// point.
func TestCheckHoldsPlacedBlocksToTheirOwnPoints(t *testing.T) {
	report := checkProject(t, blockPointsProject(t))
	assert.NotEqual(t, check.VerdictDidNotRun, report.Verdict, report.DidNotRun)

	type found struct{ block, rule, point string }
	var got []found
	for _, d := range report.Findings {
		if d.Check != "voice" && d.Check != "length" {
			continue
		}
		point := ""
		if d.Point != nil {
			point = d.Point.Profile + "/" + d.Point.Channel
		}
		rule := d.Rule
		if d.Check == "voice" && d.Rule != RulePointsVoiceConflict {
			rule = caughtWord(d.Message)
			if rule == d.Message {
				rule = "click"
			}
		}
		got = append(got, found{d.Location.Block, rule, point})
	}
	assert.ElementsMatch(t, []found{
		// At mobile only: the mobile voice and the selector's limit of 10.
		{"tabs.home", "utilize", "mobile/app"},
		{"tabs.home", "length.max-chars-exceeded", "mobile/app"},
		{"tabs.settings", "length.max-chars-exceeded", "mobile/app"},
		// At both: each voice reports its own word, and the conflict between
		// the two voices is reported.
		{"shared.ok", "utilize", "mobile/app"},
		{"shared.ok", "click", "desktop/app"},
		{"shared.ok", RulePointsVoiceConflict, "mobile/app"},
		// At the file's own point.
		{"body", "click", "desktop/app"},
	}, got)

	require.NotNil(t, report.Execution)
	assert.Equal(t, map[string][]string{"strings.json": {"desktop/app", "mobile/app"}}, ruleRuns(report.Execution.Analyzers),
		"the voice rules run once at each point the file's blocks sit at")
	for _, d := range report.Findings {
		if d.Rule == RulePointsVoiceConflict {
			assert.False(t, d.Fails, "a conflict between points reports and never fails")
		}
	}
}
