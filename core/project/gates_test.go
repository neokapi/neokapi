package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/neokapi/neokapi/core/gate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func loadProject(t *testing.T, src string) *KapiProject {
	t.Helper()
	var p KapiProject
	require.NoError(t, yaml.Unmarshal([]byte(src), &p))
	return &p
}

func TestShipGate_SingleMap(t *testing.T) {
	p := loadProject(t, `
version: v1
name: app
ship_gate: { translated: 100, established: 100 }
`)
	require.True(t, p.HasShipGates())
	rs, err := p.BuildShipGates()
	require.NoError(t, err)

	// A catch-all gate applies to any (collection, locale).
	g, ok := rs.Resolve("docs", "nb")
	require.True(t, ok)
	assert.Equal(t, gate.Gate{"translated": {Pct: 100}, "established": {Pct: 100}}, g)
}

func TestShipGates_RuleList_MostSpecificWins(t *testing.T) {
	p := loadProject(t, `
version: v1
name: app
ship_gates:
  - when: { collections: [docs] }
    gate: { translated: 100, established: 50 }
  - when: { locales: [ja] }
    gate: { translated: 100, established: 0 }
  - when: { collections: [legal], locales: [nb] }
    gate: { established: 100 }
  - gate: { translated: 100, established: 100 }
`)
	rs, err := p.BuildShipGates()
	require.NoError(t, err)

	g, _ := rs.Resolve("docs", "nb")
	assert.Equal(t, gate.Gate{"translated": {Pct: 100}, "established": {Pct: 50}}, g)

	g, _ = rs.Resolve("legal", "nb")
	assert.Equal(t, gate.Gate{"established": {Pct: 100}}, g, "2-axis rule wins")

	g, _ = rs.Resolve("ui", "ja")
	assert.Equal(t, gate.Gate{"translated": {Pct: 100}, "established": {Pct: 0}}, g)

	g, _ = rs.Resolve("ui", "de")
	assert.Equal(t, gate.Gate{"translated": {Pct: 100}, "established": {Pct: 100}}, g, "falls to default")
}

func TestShipGates_NamedRegistryReference(t *testing.T) {
	p := loadProject(t, `
version: v1
name: app
gates:
  machine: { translated: 100, established: 0 }
ship_gates:
  - when: { locales: [ja, ko] }
    gate: machine
  - gate: { translated: 100, established: 100 }
`)
	rs, err := p.BuildShipGates()
	require.NoError(t, err)

	g, _ := rs.Resolve("docs", "ja")
	assert.Equal(t, gate.Gate{"translated": {Pct: 100}, "established": {Pct: 0}}, g, "name expands to registry gate")
	g, _ = rs.Resolve("docs", "ko")
	assert.Equal(t, gate.Gate{"translated": {Pct: 100}, "established": {Pct: 0}}, g)
}

func TestShipGates_UnknownRegistryName(t *testing.T) {
	p := loadProject(t, `
version: v1
name: app
ship_gates:
  - gate: missing
`)
	_, err := p.BuildShipGates()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown registry gate")
}

func TestShipGates_InvalidStateRejected(t *testing.T) {
	p := loadProject(t, `
version: v1
name: app
ship_gate: { bogus: 100 }
`)
	_, err := p.BuildShipGates()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown state")
}

func TestShipGates_AbsentIsEmpty(t *testing.T) {
	p := loadProject(t, `
version: v1
name: app
`)
	assert.False(t, p.HasShipGates())
	rs, err := p.BuildShipGates()
	require.NoError(t, err)
	_, ok := rs.Resolve("docs", "nb")
	assert.False(t, ok, "no gate configured")
}

func TestShipGates_RoundTrip(t *testing.T) {
	src := `version: v1
name: app
gates:
    machine: {translated: 100, established: 0}
ship_gates:
    - when: {locales: [ja]}
      gate: machine
    - gate: {translated: 100, established: 100}
`
	p := loadProject(t, src)
	out, err := yaml.Marshal(p)
	require.NoError(t, err)
	// Re-load the round-tripped recipe and confirm the gates still resolve.
	var p2 KapiProject
	require.NoError(t, yaml.Unmarshal(out, &p2))
	rs, err := p2.BuildShipGates()
	require.NoError(t, err)
	g, ok := rs.Resolve("docs", "ja")
	require.True(t, ok)
	assert.Equal(t, gate.Gate{"translated": {Pct: 100}, "established": {Pct: 0}}, g)
}

// A recipe still written in the retired {pct, by} form fails to load and says
// how to write it now.
func TestShipGate_ApproverClassFormFailsWithTheFix(t *testing.T) {
	var p KapiProject
	err := yaml.Unmarshal([]byte(`
version: v1
name: app
ship_gate: { translated: 100, established: { pct: 100, by: human } }
`), &p)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "`established: 100`")
}

// ── Verified gate: the second bar, resolved exactly like the ship gate ──

func TestVerifiedGate_SingleMap(t *testing.T) {
	p := loadProject(t, `
version: v1
name: app
established_gate: { established: 100 }
`)
	require.True(t, p.HasEstablishedGates())
	rs, err := p.BuildEstablishedGates()
	require.NoError(t, err)

	g, ok := rs.Resolve("docs", "nb")
	require.True(t, ok)
	assert.Equal(t, gate.Gate{"established": {Pct: 100}}, g)
}

func TestVerifiedGates_RuleList_MostSpecificWins(t *testing.T) {
	p := loadProject(t, `
version: v1
name: app
established_gates:
  - when: { locales: [ja] }
    gate: { established: 100 }
  - gate: { established: 100 }
`)
	rs, err := p.BuildEstablishedGates()
	require.NoError(t, err)

	g, _ := rs.Resolve("docs", "ja")
	assert.Equal(t, gate.Gate{"established": {Pct: 100}}, g, "locale rule wins over the catch-all")

	g, _ = rs.Resolve("docs", "de")
	assert.Equal(t, gate.Gate{"established": {Pct: 100}}, g, "falls to the catch-all default")
}

func TestVerifiedGates_NamedRegistryReference(t *testing.T) {
	p := loadProject(t, `
version: v1
name: app
gates:
  human: { established: 100 }
established_gates:
  - gate: human
`)
	rs, err := p.BuildEstablishedGates()
	require.NoError(t, err)
	g, ok := rs.Resolve("docs", "ja")
	require.True(t, ok)
	assert.Equal(t, gate.Gate{"established": {Pct: 100}}, g,
		"a verified gate resolves registry names against the shared gates: map")
}

func TestVerifiedGates_UnknownRegistryName(t *testing.T) {
	p := loadProject(t, `
version: v1
name: app
established_gates:
  - gate: missing
`)
	_, err := p.BuildEstablishedGates()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown registry gate")
	assert.Contains(t, err.Error(), "established_gates", "error names the established field")
}

func TestVerifiedGates_InvalidStateRejected(t *testing.T) {
	p := loadProject(t, `
version: v1
name: app
established_gate: { bogus: 100 }
`)
	_, err := p.BuildEstablishedGates()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown state")
}

func TestVerifiedGates_AbsentIsEmpty(t *testing.T) {
	// The default: no verified gate configured → nothing resolves a verified
	// gate → nothing is verified. Ship-gate resolution is untouched.
	p := loadProject(t, `
version: v1
name: app
ship_gate: { translated: 100 }
`)
	assert.False(t, p.HasEstablishedGates())
	require.True(t, p.HasShipGates(), "ship gate is independent of the verified gate")

	vs, err := p.BuildEstablishedGates()
	require.NoError(t, err)
	_, ok := vs.Resolve("docs", "nb")
	assert.False(t, ok, "no verified gate configured — nothing is verified")

	rs, err := p.BuildShipGates()
	require.NoError(t, err)
	_, ok = rs.Resolve("docs", "nb")
	assert.True(t, ok, "the ship gate still resolves")
}

func TestVerifiedGates_RoundTrip(t *testing.T) {
	src := `version: v1
name: app
established_gates:
    - when: {locales: [ja]}
      gate: {established: 100}
    - gate: {established: 100}
`
	p := loadProject(t, src)
	out, err := yaml.Marshal(p)
	require.NoError(t, err)
	var p2 KapiProject
	require.NoError(t, yaml.Unmarshal(out, &p2))
	rs, err := p2.BuildEstablishedGates()
	require.NoError(t, err)
	g, ok := rs.Resolve("docs", "ja")
	require.True(t, ok)
	assert.Equal(t, gate.Gate{"established": {Pct: 100}}, g)
}

// loadManifest loads a kapi.yaml whose gates are the ones given.
func loadManifest(t *testing.T, gates string) (string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kapi.yaml")
	require.NoError(t, os.WriteFile(path, []byte("version: v1\nname: app\n"+gates), 0o600))
	_, err := Load(path)
	return path, err
}

// A gate rule with a key it does not have fails the load, with the file, the
// line, the key and the keys there are. A selector with a key kapi ignores
// matches every language.
func TestGateRules_UnknownKeyFailsTheLoad(t *testing.T) {
	const gate = "\n    gate: {translated: 100}\n"
	tests := map[string]struct{ gates, want string }{
		"ship_gates selector": {
			"ship_gates:\n  - when: {locale: [de]}" + gate,
			`line 4: when: unknown key "locale" (expected locales, collections)`,
		},
		"established_gates selector": {
			"established_gates:\n  - when: {locales: [de], collection: [docs]}\n    gate: {established: 100}\n",
			`line 4: when: unknown key "collection" (expected locales, collections)`,
		},
		"a rule": {
			"ship_gates:\n  - whne: {locales: [de]}" + gate,
			`line 4: gate rule: unknown key "whne" (expected when, gate)`,
		},
		"a selector given by an alias": {
			"x-de: &de {locale: [de]}\nship_gates:\n  - when: *de" + gate,
			`line 3: when: unknown key "locale" (expected locales, collections)`,
		},
		"a selector with a merge key": {
			"x-de: &de {locale: [de]}\nship_gates:\n  - when: {<<: *de}" + gate,
			`line 3: when: unknown key "locale" (expected locales, collections)`,
		},
		"a selector with a list of merges": {
			"x-de: &de {locale: [de]}\nship_gates:\n  - when: {<<: [*de]}" + gate,
			`line 3: when: unknown key "locale" (expected locales, collections)`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			path, err := loadManifest(t, tt.gates)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
			assert.Contains(t, err.Error(), path)
		})
	}
}

// Every form of a rule the manifest takes still loads.
func TestGateRules_KnownKeysLoad(t *testing.T) {
	for name, gates := range map[string]string{
		"no selector":    "ship_gates:\n  - gate: {translated: 100}\n",
		"empty selector": "ship_gates:\n  - when:\n    gate: {translated: 100}\n",
		"both axes":      "ship_gates:\n  - when: {locales: [de], collections: [docs]}\n    gate: {translated: 100}\n",
		"aliases":        "x-de: &de {locales: [de]}\nx-gate: &g {translated: 100}\nship_gates:\n  - {when: *de, gate: *g}\n  - {when: {<<: *de, collections: [docs]}, gate: *g}\n",
		"a merged rule":  "x-rule: &r {when: {locales: [de]}, gate: {translated: 100}}\nship_gates:\n  - {<<: *r}\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadManifest(t, gates)
			require.NoError(t, err)
		})
	}
	path, err := loadManifest(t, "x-de: &de {locales: [de]}\nship_gates:\n  - when: {<<: *de}\n    gate: {translated: 100}\n")
	require.NoError(t, err)
	p, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, []string{"de"}, p.ShipGates[0].When.Locales, "a merge key brings its languages in")
}

// An anchor that holds itself is an error of the file, and not a loop.
func TestGateRules_SelfReferenceIsAnError(t *testing.T) {
	_, err := loadManifest(t, "ship_gates:\n  - when: &a {<<: *a}\n    gate: {translated: 100}\n")
	require.Error(t, err)
}

// A gate key at the level it does not belong to is preserved as an unknown
// extension and gates nothing, so it fails the load.
func TestGateKeys_AtTheWrongLevelFailTheLoad(t *testing.T) {
	path, err := loadManifest(t, "translate_after: established\n")
	require.ErrorContains(t, err, "translate_after: is a key of defaults: in kapi.yaml. Use defaults.translate_after")
	require.ErrorContains(t, err, path)
	for _, key := range projectGateKeys {
		t.Run(key, func(t *testing.T) {
			_, err := loadManifest(t, "defaults:\n  "+key+": {translated: 100}\n")
			require.ErrorContains(t, err, "defaults."+key+": is a key of the top level of kapi.yaml. Move "+key+" out of defaults")
		})
	}
}

// The governance document a venue stores is JSON, and an older kapi may have
// written one with a key this build does not have. It still decodes.
func TestDecodeGovernance_KeepsReadingUnknownGateKeys(t *testing.T) {
	doc := `{"version":1,"recipe":{"version":"v1","name":"app","translate_after":"established",` +
		`"defaults":{"source_language":"en","ship_gates":[]},` +
		`"ship_gates":[{"when":{"locale":["de"]},"whne":{},"gate":{"translated":100}}]}}`
	p, err := DecodeGovernance([]byte(doc))
	require.NoError(t, err)
	assert.Equal(t, "app", p.Name)
}
