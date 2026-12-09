package host

import (
	"os"
	"path/filepath"
	"strings"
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

// A selector places blocks by a signal their reader records: the Android
// reader marks a string's tablet variant with `androidxml.product`, and the
// selector puts those variants on the tablet channel. The two variants share
// a key, so only the signal tells them apart.
func TestCheckPlacesBlocksByFormatSignal(t *testing.T) {
	isolateCheckExecution(t)
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	write("kapi.yaml", `version: v1
name: signal-points
defaults:
  source_language: en
profiles:
  phone:
    channels: [app]
  tablet:
    channels: [app]
collections:
  - name: ui
    channel: phone/app
    source_only: true
    content:
      - path: "res/values/strings.xml"
        blocks:
          - signals: {androidxml.product: tablet}
            channels: [tablet/app]
            constraints: {max_chars: 12}
`)
	write(".kapi/profiles/phone/voice.yaml", `id: phone
name: Phone
style:
  prohibited_patterns:
    - regex: '(?i)\btap\b'
      description: write "select", not tap
`)
	write(".kapi/profiles/tablet/voice.yaml", `id: tablet
name: Tablet
style:
  prohibited_patterns:
    - regex: '(?i)\bswipe\b'
      description: write "move", not swipe
`)
	write("res/values/strings.xml", `<?xml version="1.0" encoding="utf-8"?>
<resources>
    <string name="hint" product="default">Tap or swipe to open the list</string>
    <string name="hint" product="tablet">Tap or swipe to open the list</string>
</resources>
`)
	readProjectContext(t, root)

	report := checkProject(t, root)
	assert.NotEqual(t, check.VerdictDidNotRun, report.Verdict, report.DidNotRun)
	type found struct{ rule, point string }
	var got []found
	for _, d := range report.Findings {
		if d.Check != "voice" && d.Check != "length" {
			continue
		}
		require.NotNil(t, d.Point, d.Message)
		rule := d.Rule
		if d.Check == "voice" {
			rule = d.Message
			for _, w := range []string{"tap", "swipe"} {
				if strings.Contains(strings.ToLower(d.Message), `not `+w) {
					rule = w
				}
			}
		}
		got = append(got, found{rule, d.Point.Profile + "/" + d.Point.Channel})
	}
	assert.ElementsMatch(t, []found{
		// The default variant sits at the file's point.
		{"tap", "phone/app"},
		// The tablet variant sits at the tablet point, under its voice and
		// the selector's limit.
		{"swipe", "tablet/app"},
		{"length.max-chars-exceeded", "tablet/app"},
	}, got)
	for _, d := range report.Findings {
		assert.NotEqual(t, RuleSignalUnseen, d.Rule, "the file carries the signal")
	}

	// A misspelt signal name matches no block, and the check says so rather
	// than leaving every variant at the file's point without a word.
	recipe, err := os.ReadFile(filepath.Join(root, "kapi.yaml"))
	require.NoError(t, err)
	write("kapi.yaml", strings.Replace(string(recipe), "androidxml.product:", "androidxml.prodcut:", 1))
	report = checkProject(t, root)
	var unseen []check.Diagnostic
	for _, d := range report.Findings {
		if d.Rule == RuleSignalUnseen {
			unseen = append(unseen, d)
		}
	}
	require.Len(t, unseen, 1)
	assert.Contains(t, unseen[0].Message, `"androidxml.prodcut"`)
	assert.Contains(t, unseen[0].Message, "collections[0].content[0].blocks[0].signals.androidxml.prodcut")
	assert.False(t, unseen[0].Fails, "an unseen signal reports and never fails")
}
