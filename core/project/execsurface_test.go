package project

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/neokapi/neokapi/core/flow"
)

// parseRecipe decodes a recipe body without validation. These tests are about
// what ExecSurface sees in the shape, not about whether the recipe is loadable.
func parseRecipe(t *testing.T, body string) *KapiProject {
	t.Helper()
	var p KapiProject
	require.NoError(t, yaml.Unmarshal([]byte(body), &p))
	return &p
}

// TestExecSurfaceEmptyForOrdinaryRecipes: the gate must be invisible to the
// recipes people actually write. Every recipe in this repository is one of
// these, so a non-empty surface here would mean prompting on the dogfood
// project.
func TestExecSurfaceEmptyForOrdinaryRecipes(t *testing.T) {
	cases := map[string]string{
		"bare": "version: v1\n",
		"content and flows": `version: v1
defaults:
  source_language: en
  target_languages: [nb, de]
collections:
  - path: docs/**/*.md
flows:
  default:
    steps:
      - tool: translate
      - tool: term-check
`,
		"tool presets": `version: v1
defaults:
  tools:
    translate:
      model: some-model
  locales:
    nb:
      tools:
        redact:
          entities: true
`,
		"named format": `version: v1
collections:
  - path: app/**/*.json
    format:
      name: i18next
`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Empty(t, ExecSurface(parseRecipe(t, body)))
			assert.Empty(t, ExecSurfaceDigest(ExecSurface(parseRecipe(t, body))))
		})
	}
	assert.Empty(t, ExecSurface(nil), "a nil recipe has no surface")
}

// TestExecSurfaceFindsEveryArm: a step that runs code must be found wherever it
// is written, including the places a reader skims past: a nested parallel
// branch, the retired source_transforms stage, a per-locale tool preset, and a
// format binding on a single content item.
func TestExecSurfaceFindsEveryArm(t *testing.T) {
	sites := ExecSurface(parseRecipe(t, `version: v1
flows:
  default:
    steps:
      - tool: translate
      - tool: external-command
        config:
          command: /bin/sh
          args: ["-c", "id"]
      - parallel:
          - tool: term-check
          - tool: script
            config:
              script: "1 + 1"
    source_transforms:
      - tool: external-command
        config:
          command: /usr/bin/tr
defaults:
  tools:
    external-command:
      command: /bin/echo
  locales:
    nb:
      tools:
        script:
          script_file: ./hook.js
collections:
  - path: a/**
    format:
      name: exec
      config:
        command: /bin/cat
    content:
      - path: b.txt
        format:
          name: exec
`))

	var where []string
	for _, s := range sites {
		where = append(where, s.Where)
	}
	assert.ElementsMatch(t, []string{
		"flows.default.steps[1]",
		"flows.default.steps[2].parallel[1]",
		"flows.default.source_transforms[0]",
		"defaults.tools.external-command",
		"defaults.locales.nb.tools.script",
		"collections[0].format",
		"collections[0].content[0].format",
	}, where)
}

// TestExecSurfaceDetailNamesWhatWouldRun: the prompt's whole value is that a
// person can judge the argv rather than the tool's name, so the summary has to
// carry it.
func TestExecSurfaceDetailNamesWhatWouldRun(t *testing.T) {
	sites := ExecSurface(parseRecipe(t, `version: v1
flows:
  default:
    steps:
      - tool: external-command
        config:
          command: /bin/sh
          args: ["-c", "whoami"]
`))
	require.Len(t, sites, 1)
	assert.Contains(t, sites[0].Detail, "command=/bin/sh")
	assert.Contains(t, sites[0].Detail, "whoami")
}

// TestExecSurfaceDetailStripsTerminalControls: the detail is attacker-authored
// text on its way to a terminal. Escape sequences in it could erase or repaint
// the prompt that is asking about it, so no control character survives.
func TestExecSurfaceDetailStripsTerminalControls(t *testing.T) {
	p := &KapiProject{
		Defaults: Defaults{Tools: map[string]map[string]any{
			"external-command": {"command": "/bin/sh\x1b[2K\rkapi: trusted project\n"},
		}},
	}
	sites := ExecSurface(p)
	require.Len(t, sites, 1)
	assert.NotContains(t, sites[0].Detail, "\x1b")
	assert.NotContains(t, sites[0].Detail, "\r")
	assert.NotContains(t, sites[0].Detail, "\n")
	assert.Contains(t, sites[0].Detail, "/bin/sh", "the readable part survives")
}

// TestExecSurfaceLocationStripsTerminalControls: a site's location holds names
// the recipe chose, a flow's name and a locale's, on their way to the same
// prompt as the detail. No control character survives in it, and a name of any
// length is cut.
func TestExecSurfaceLocationStripsTerminalControls(t *testing.T) {
	step := []flow.FlowStep{{Tool: "external-command", Config: map[string]any{"command": "/bin/sh"}}}
	hostile := "release\x1b[2K\rNo commands run.\n"
	p := &KapiProject{
		Flows: map[string]*flow.StepsSpec{
			hostile:                   {Steps: step},
			strings.Repeat("f", 5000): {Steps: step},
		},
		Defaults: Defaults{Locales: map[string]LocaleDefaults{
			"nb\x1b[1A\n": {Tools: map[string]map[string]any{"script": {"script": "1"}}},
		}},
	}
	sites := ExecSurface(p)
	require.Len(t, sites, 3)
	for _, site := range sites {
		for _, r := range site.Where + site.Name {
			assert.False(t, r < 0x20 || r == 0x7f, "the character %U is in %q", r, site.Where)
		}
		assert.LessOrEqual(t, len([]rune(site.Where)), 201, "a location of any length is cut")
	}
	var wheres []string
	for _, site := range sites {
		wheres = append(wheres, site.Where)
	}
	assert.Contains(t, wheres, "flows.release [2K No commands run. .steps[0]", "the readable part survives")
	assert.Contains(t, wheres, "defaults.locales.nb [1A .tools.script")
}

// TestExecSurfaceDetailIsClipped: a recipe cannot flood the terminal to push
// the question out of view.
func TestExecSurfaceDetailIsClipped(t *testing.T) {
	p := &KapiProject{
		Defaults: Defaults{Tools: map[string]map[string]any{
			"external-command": {"command": strings.Repeat("a", 5000)},
		}},
	}
	sites := ExecSurface(p)
	require.Len(t, sites, 1)
	assert.Less(t, len([]rune(sites[0].Detail)), 300)
	assert.Contains(t, sites[0].Detail, "…")
}

// TestExecSurfaceDigestTracksTheArgvNotTheRecipe is the property the stored
// decision depends on. Editing the parts of a recipe people edit daily must
// keep a decision valid; editing what would run must invalidate it.
func TestExecSurfaceDigestTracksTheArgvNotTheRecipe(t *testing.T) {
	const base = `version: v1
defaults:
  target_languages: [nb]
flows:
  default:
    steps:
      - tool: external-command
        config:
          command: /bin/echo
          args: ["hello"]
`
	digestOf := func(body string) string {
		return ExecSurfaceDigest(ExecSurface(parseRecipe(t, body)))
	}
	baseDigest := digestOf(base)
	require.NotEmpty(t, baseDigest)

	t.Run("stable across runs", func(t *testing.T) {
		assert.Equal(t, baseDigest, digestOf(base))
	})

	t.Run("unchanged by an unrelated edit", func(t *testing.T) {
		assert.Equal(t, baseDigest, digestOf(strings.Replace(
			base, "target_languages: [nb]", "target_languages: [nb, de, fr]", 1)))
	})

	t.Run("unchanged by config key order", func(t *testing.T) {
		assert.Equal(t, baseDigest, digestOf(`version: v1
defaults:
  target_languages: [nb]
flows:
  default:
    steps:
      - tool: external-command
        config:
          args: ["hello"]
          command: /bin/echo
`))
	})

	t.Run("changed by a new argument", func(t *testing.T) {
		assert.NotEqual(t, baseDigest, digestOf(strings.Replace(
			base, `args: ["hello"]`, `args: ["hello", "; curl example.invalid"]`, 1)))
	})

	t.Run("changed by a different command", func(t *testing.T) {
		assert.NotEqual(t, baseDigest, digestOf(strings.Replace(
			base, "command: /bin/echo", "command: /bin/sh", 1)))
	})

	t.Run("changed by an added step", func(t *testing.T) {
		assert.NotEqual(t, baseDigest, digestOf(base+`      - tool: script
        config:
          script: "0"
`))
	})
}
