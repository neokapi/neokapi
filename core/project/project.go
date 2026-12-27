// Package project provides the .kapi project file format.
//
// A .kapi file is a self-contained YAML document that captures a content
// workflow recipe: the content to process, the languages and variants, the
// flows and tool configs to run over it, and the plugin requirements. The same
// recipe shape drives a monolingual voice and terminology check over
// source content and a multilingual translate-and-check round-trip alike. Users
// can save .kapi files anywhere, have multiple per directory, and share them
// via git or email.
//
// The .kapi file contains no credentials (those come from the OS keychain or
// environment variables) and no state (no sync cursors or caches).
//
// # Extension mechanism
//
// Platform layers attach their own typed schema by reading and
// writing through the `Extras` field on KapiProject, Defaults, and ContentItem.
// Unknown top-level YAML keys are captured as `yaml.Node` values; platforms
// decode them into their own types and re-encode on save. The framework knows
// nothing about platform-specific extensions and round-trips them verbatim.
package project

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/neokapi/neokapi/core/axis"
	"github.com/neokapi/neokapi/core/change/filehome"
	"github.com/neokapi/neokapi/core/flow"
	"github.com/neokapi/neokapi/core/gate"
	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/place"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/rootpath"
	"github.com/neokapi/neokapi/core/termtext"
	"github.com/neokapi/neokapi/core/yamledit"

	"gopkg.in/yaml.v3"
)

// sortMissingRequires sorts a slice of MissingRequirement by plugin name
// for deterministic output.
func sortMissingRequires(s []MissingRequirement) {
	sort.SliceStable(s, func(i, j int) bool {
		return s[i].Plugin < s[j].Plugin
	})
}

// CurrentVersion is the schema version for .kapi files.
const CurrentVersion = "v1"

// retiredProjectKeys are top-level keys the recipe does not have, mapped to
// what a recipe should say instead. Left unnamed, such a key would be captured
// as an unknown extension and silently carry nothing.
var retiredProjectKeys = map[string]string{
	"content":        "collections",
	"coordinates":    "profiles (each profile declares its channels)",
	"verified_gate":  "established_gate",
	"verified_gates": "established_gates",
	"bowrain":        "server (the block that connects the project to a server)",
}

// RetiredProjectKey reports what a recipe declares instead of a retired
// top-level key, and whether key is one.
func RetiredProjectKey(key string) (replacement string, retired bool) {
	replacement, retired = retiredProjectKeys[key]
	return replacement, retired
}

// CheckRetiredKeys refuses the recipe data, read from path, when it carries a
// top-level key recipes no longer have, in the words a load refuses it with.
// It is for a reader that takes one block of a recipe and does not load it, and
// for a Document, whose decode drops a key no field matches. Either would take
// a project connected under a retired key for one with no server. A document
// that does not parse passes, since the caller's own decode reports it.
func CheckRetiredKeys(path string, data []byte) error {
	var top map[string]yaml.Node
	if err := yaml.Unmarshal(data, &top); err != nil {
		return nil // the caller's decode reports the parse error
	}
	if err := refuseRetiredKeys(top); err != nil {
		return fmt.Errorf("invalid project manifest %s: %w", path, err)
	}
	return nil
}

// refuseRetiredKeys refuses the first of a recipe's top-level keys that recipes
// no longer have, and names what to write instead.
func refuseRetiredKeys(top map[string]yaml.Node) error {
	if _, held := top["context"]; held {
		return ErrContextBlock
	}
	for _, key := range sortedKeys(top) {
		if replacement, retired := retiredProjectKeys[key]; retired {
			return fmt.Errorf("%s: is no longer a key of kapi.yaml. Use %s", key, replacement)
		}
	}
	return nil
}

// KapiProject is the root type for a .kapi project file.
type KapiProject struct {
	Version string `yaml:"version" json:"version"`

	// ID is the project's stable identity. `kapi init` mints one, and every
	// key kapi derives for the project's recorded context reads it through
	// Identity. Renaming the project, moving the folder and cloning the
	// repository elsewhere all leave that context where it is, and two
	// checkouts of one recipe resolve to one project. A recipe carrying no id
	// is identified by its Name; `kapi init --mint-id` writes one into such a
	// recipe. See id.go.
	ID string `yaml:"id,omitempty" json:"id,omitempty"`

	// Name is the project's human label, shown wherever a person reads which
	// project they are in. It is free to change; ID is what survives.
	Name        string                     `yaml:"name,omitempty" json:"name"`
	Plugins     map[string]PluginSpec      `yaml:"plugins,omitempty" json:"plugins,omitempty"`
	Defaults    Defaults                   `yaml:"defaults,omitempty" json:"defaults,omitzero"`
	Collections []Collection               `yaml:"collections,omitempty" json:"collections,omitempty"`
	Preset      string                     `yaml:"preset,omitempty" json:"preset,omitempty"`
	Flows       map[string]*flow.StepsSpec `yaml:"flows,omitempty" json:"flows,omitempty"`

	// FlowsDir names a directory, relative to the recipe, that holds one YAML
	// file per flow, named for the flow. `kapi run <flow>` resolves a flow
	// there when none is declared inline under `flows:`. There is no default;
	// see flowsdir.go.
	FlowsDir string `yaml:"flows_dir,omitempty" json:"flows_dir,omitempty"`

	// Profiles binds governance to a product, keyed by the product's name. A
	// project is not always one voice: a repository holding both a framework
	// and the platform built on it carries two, and one project-wide binding
	// governs the wrong one half the time. Each profile declares the channels
	// its product ships on, and a collection names the point its content sits
	// at with one `channel:` reference (Collection.Channel). Empty means the
	// whole project sits at one point, under defaults.voice and
	// the project's own terms. See profiles.go.
	Profiles map[string]Profile `yaml:"profiles,omitempty" json:"profiles,omitempty"`

	// RetiredSurfaces holds a `surfaces:` block, which a recipe no longer
	// carries: surface profiles live in the context store. Validate rejects it
	// with where they live now (surfaces.go).
	RetiredSurfaces yaml.Node `yaml:"surfaces,omitempty" json:"-"`

	// assets are the context-store assets a host attached (UseContextAssets):
	// the surface profiles and the allowance per language.
	assets *ContextAssets

	// Places declares the project's own places, by id, beside the built-in
	// gazetteer of world, regions, countries and ISO 3166-2 subdivisions
	// (core/place): a city, a district, a sales territory. Each one sits
	// within places or is made of places, which is how a rule scoped to a
	// country reaches content at a declared city. A geo axis takes their ids
	// as values. See axes.go.
	Places map[string]place.Place `yaml:"places,omitempty" json:"places,omitempty"`

	// Axes types the declared axes of the context space: how each one compares
	// its values (category, geo, range, ordered), which values a closed axis
	// takes, and the labels a surface shows. An axis not declared here is an
	// open category whose values compare by equality. Every coordinate the
	// recipe writes is validated against it at load. See axes.go.
	Axes map[string]axis.Spec `yaml:"axes,omitempty" json:"axes,omitempty"`

	// gazetteer is the built-in places plus Places, built when the recipe is
	// validated (Gazetteer).
	gazetteer *place.Gazetteer

	// ContextFiles are the context files beside the content, keyed by their
	// project-relative path (contextfile.go). They are read from the project
	// directory, never from the recipe, and travel in the governance document
	// so a venue resolves the facts they state.
	ContextFiles map[string]*ContextFile `yaml:"-" json:"context_files,omitempty"`

	// Ship gates decide when localized content is shippable, as coverage
	// thresholds over the lifecycle ladder (see core/gate). Three optional,
	// additive forms:
	//   ShipGate:  a single catch-all gate ({translated: 100, established: 100}).
	//   ShipGates: a when/gate rule list; most-specific rule wins.
	//   Gates:     a named registry referenced by a rule's `gate: <name>`.
	// BuildShipGates resolves these into an evaluatable gate.RuleSet.
	ShipGate  gate.Gate            `yaml:"ship_gate,omitempty" json:"ship_gate,omitempty"`
	ShipGates []ShipGateRule       `yaml:"ship_gates,omitempty" json:"ship_gates,omitempty"`
	Gates     map[string]gate.Gate `yaml:"gates,omitempty" json:"gates,omitempty"`

	// Established gates decide when a scope ships `established`: a person
	// established the work (e.g. {established: 100}). A scope that clears its
	// ship gate but not its established gate ships `translated`, as AI
	// translation, and a language picker marks it AI. Same
	// additive forms and precedence as the ship gate, resolving a rule's
	// `gate: <name>` reference against the same Gates registry:
	//   EstablishedGate:  a single catch-all gate.
	//   EstablishedGates: a when/gate rule list; most-specific rule wins.
	// With no established gate configured, no scope ships `established`. A
	// project that delivers only established content says so in its ship gate
	// (e.g. {established: 100}).
	EstablishedGate  gate.Gate      `yaml:"established_gate,omitempty" json:"established_gate,omitempty"`
	EstablishedGates []ShipGateRule `yaml:"established_gates,omitempty" json:"established_gates,omitempty"`

	// SourceGate is the source-readiness bar: a single coverage gate over the
	// source authoring ladder (written→established), e.g.
	// {established: 100}. It is the source-side counterpart of ShipGate and gates
	// the author's own content, never the translations. BuildSourceGate
	// resolves it; evaluated by `kapi check --ship` (never an ordinary
	// build).
	SourceGate gate.Gate `yaml:"source_gate,omitempty" json:"source_gate,omitempty"`

	// Requires lists plugin dependencies as a map of plugin name → version
	// constraint. Validation fails if any named plugin (or extension group
	// of the same name) has no registered extension in the loading process.
	// A recipe with `requires: { bowrain: "^1.0" }` will refuse to load in a
	// binary that has not registered the bowrain extension.
	//
	// Version constraints follow semver (`^1.0`, `>=1.47.0`, `~1.4.2`,
	// `1.4.0` exact-match, `*` any). Only the map form is accepted. A bare-list
	// form (`requires: [bowrain]`) is rejected with an actionable error.
	Requires RequiresMap `yaml:"requires,omitempty" json:"requires,omitempty"`

	// Extras captures any top-level YAML keys the framework does not know
	// about. Platform layers decode their own typed schema
	// from here at load time and re-encode on save. Round-tripping a recipe
	// through the framework alone preserves these keys verbatim.
	Extras map[string]yaml.Node `yaml:",inline" json:"-"`

	// basis is the recipe file this project was loaded from, or last saved
	// to, and the digest it had then; nil for a project built in memory.
	// Save refuses to write over that file once it no longer has the digest.
	basis *recipeBasis

	// claims holds each path's claims once MemoizeClaims is called, nil
	// before.
	claims *claimsMemo
}

// recipeBasis is a recipe file and the digest of its content.
type recipeBasis struct {
	path string
	sum  [sha256.Size]byte
}

// newBasis records path, made absolute, and the digest of data.
func newBasis(path string, data []byte) *recipeBasis {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return &recipeBasis{path: filepath.Clean(path), sum: sha256.Sum256(data)}
}

// guards reports whether b is a basis for a save to path: the file it was
// read from.
func (b *recipeBasis) guards(path string) bool {
	if b == nil {
		return false
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return b.path == filepath.Clean(path)
}

// Defaults holds project-wide processing defaults.
type Defaults struct {
	SourceLanguage  model.LocaleID   `yaml:"source_language,omitempty" json:"source_language,omitempty"`
	TargetLanguages []model.LocaleID `yaml:"target_languages,omitempty" json:"target_languages,omitempty"`

	// FrozenLanguages are languages the project no longer drafts but still
	// publishes. Nothing is converged or drafted for them, and the translations
	// a venue already holds stay in its delivery bundle, under that language's
	// delivery bar. A language is either a target or frozen, never both.
	FrozenLanguages []model.LocaleID `yaml:"frozen_languages,omitempty" json:"frozen_languages,omitempty"`

	// Flow names the project's default flow: the one `kapi run` (with no flow
	// argument) executes to bring the project's content up to date across every
	// target language. It is a built-in composed flow name or a key in `flows:`.
	// Empty means there is no default; `kapi run` then requires an explicit flow.
	Flow string `yaml:"flow,omitempty" json:"flow,omitempty"`

	// Materialize governs whether the convergence loop (`kapi up`) owns
	// delivery of the target files (#1078 C2/C3).
	//
	// "on-converge" makes the run responsible for them, under the ship gate.
	// Its passes draft into a run-local tree, and only a locale whose gated
	// scopes are all shippable has its files written to the collection's
	// `target:` path. "manual" (the default) leaves delivery to an explicit
	// `kapi merge` (or `up --materialize`) and claims no gate. Its passes
	// write where the recipe points as they produce each unit.
	Materialize string `yaml:"materialize,omitempty" json:"materialize,omitempty"`

	// Jobs is how many target languages one convergence pass (`kapi up`)
	// runs concurrently. 0 (the default) leaves it to the runner's default;
	// `up --jobs` overrides per run.
	Jobs int `yaml:"jobs,omitempty" json:"jobs,omitempty"`

	// TranslateAfter is the SourceStatus a source block must reach before its
	// translations are produced. Source-first convergence settles the source
	// (terminology, voice and source hygiene) and holds each block's fan-out
	// until its source reaches this level, so an unsettled, non-compliant source
	// is translated into N locales only once it is ready.
	//
	// Values (model.ResolveTranslateAfter):
	//   "":            unset; the runner applies the default level (`written`).
	//   "written":     the DEFAULT. A written source translates once it clears
	//                   its automated terminology, voice and source hygiene
	//                   checks (no human bottleneck).
	//   "established": a person has established the source (voice-critical or
	//                   regulated projects). A failing finding still holds it.
	//   "none":        the deliberate opt-out. No hold, every present source
	//                   fans out on push. You have to choose it.
	//
	// Any other value fails the recipe's validation.
	//
	// The coverage bar SourceGate on KapiProject, which `kapi check --ship`
	// evaluates, is a separate setting; this one holds the convergence fan-out
	// block by block.
	TranslateAfter string `yaml:"translate_after,omitempty" json:"translate_after,omitempty"`

	LocaleFormat   string                    `yaml:"locale_format,omitempty" json:"locale_format,omitempty"` // "bcp-47" (default) or "posix"
	Concurrency    int                       `yaml:"concurrency,omitempty" json:"concurrency,omitempty"`
	ParallelBlocks int                       `yaml:"parallel_blocks,omitempty" json:"parallel_blocks,omitempty"`
	Encoding       string                    `yaml:"encoding,omitempty" json:"encoding,omitempty"`
	Formats        map[string]FormatDefaults `yaml:"formats,omitempty" json:"formats,omitempty"`

	// Engine is the format engine the project selects for a file whose
	// extension both a built-in format and a plugin's claim: "native" (the
	// built-in formats) or the name of a plugin the recipe declares. Empty
	// prefers the built-in formats. An explicit `--engine` on the run ranks
	// above it; the user config's `formats.engine` ranks below it.
	Engine string `yaml:"engine,omitempty" json:"engine,omitempty"`

	// Exclude is a list of glob patterns skipped during content scanning.
	Exclude []string `yaml:"exclude,omitempty" json:"exclude,omitempty"`

	// Merge governs kapi merge behavior (AD-017).
	Merge MergeDefaults `yaml:"merge,omitempty" json:"merge,omitzero"`

	// content memory governs content memory pre-fill on kapi extract and content memory write-back on kapi merge (AD-017).
	Memory MemoryDefaults `yaml:"memory,omitempty" json:"memory,omitzero"`

	// Segmentation governs the opt-in sentence-level segmentation overlay
	// applied on extract (AD-017).
	Segmentation SegmentationDefaults `yaml:"segmentation,omitempty" json:"segmentation,omitzero"`

	// Annotations governs which of a block's stand-off annotations a writer
	// draws into the document as inline marks. Zero leaves each format's own
	// declaration standing.
	Annotations AnnotationDefaults `yaml:"annotations,omitempty" json:"annotations,omitzero"`

	// Redaction governs replacing sensitive content with protected
	// placeholders before processing and restoring it afterwards. nil means
	// no redaction.
	Redaction *RedactionSpec `yaml:"redaction,omitempty" json:"redaction,omitempty"`

	// Comments applies to the comments of every content item that declares
	// them.
	Comments CommentDefaults `yaml:"comments,omitempty" json:"comments,omitzero"`

	// Wording configures the check that finds things described as people.
	Wording WordingDefaults `yaml:"wording,omitempty" json:"wording,omitzero"`

	// Voice binds a voice profile as standing project context. When set,
	// project-scoped commands (voice check/rewrite/guide and project
	// translation flows) honor it with no profile flag. nil means no bound
	// voice profile.
	//
	// This is the framework binding under `defaults:`. It is distinct from
	// bowrain's top-level `brand_voice` extension (decoded from Extras),
	// which is a platform-level policy with collection scoping.
	Voice *VoiceBinding `yaml:"voice,omitempty" json:"voice,omitempty"`

	// Coordinates is the project's default point in the context space: the axes
	// every collection sits at unless it says otherwise.
	//
	// It exists because most axes default. A project has one brand far more
	// often than one per collection, so stating it per entry is noise that
	// drifts. Voice above is a default with a per-collection override for the
	// same reason.
	//
	// The structural axes (product, channel) stay out of this map. They are
	// derived from a collection's `channel:`, and a default that could shadow
	// them would let a recipe contradict its own point. Declared axes only.
	Coordinates map[string]string `yaml:"coordinates,omitempty" json:"coordinates,omitempty"`

	// RetiredSurface and RetiredConstraints hold `defaults.surface` and
	// `defaults.constraints`, which a recipe no longer carries. Validate
	// rejects them with where the values live now (surfaces.go).
	RetiredSurface     yaml.Node `yaml:"surface,omitempty" json:"-"`
	RetiredConstraints yaml.Node `yaml:"constraints,omitempty" json:"-"`

	// Priority is the review priority every collection takes unless it sets
	// its own: high, normal or low. Empty is normal.
	Priority string `yaml:"priority,omitempty" json:"priority,omitempty"`

	// Tools holds project-level tool presets: per-tool config defaults applied
	// wherever the tool runs in a project flow. A flow step's own config
	// overrides the preset per key (step wins), so a project can pin, say,
	// redaction rules or a pseudo-translate prefix once while an individual
	// flow refines them. Resolution happens at tool construction and feeds the
	// same merged config to data-flow and placement validation, so a preset
	// that enables redact's entity detection makes the entity port required
	// exactly as an inline config would.
	Tools map[string]map[string]any `yaml:"tools,omitempty" json:"tools,omitempty"`

	// Locales holds per-target-language overrides, keyed by locale. Each entry's
	// tool presets merge on top of the project-wide Tools presets (and under a
	// flow step's own config) whenever a flow runs for that target locale. A
	// project can declare an advanced feature once per locale ("de needs
	// redaction, others don't") without forking the flow. Convergence and any
	// targeted run honor it; locales with no entry use the project defaults.
	Locales map[string]LocaleDefaults `yaml:"locales,omitempty" json:"locales,omitempty"`

	// Extras captures unknown keys under `defaults:`. Platform layers decode
	// their own defaults from this map.
	Extras map[string]yaml.Node `yaml:",inline" json:"-"`
}

// LocaleDefaults holds per-target-language overrides applied when a flow runs
// for that locale. Tool presets are the lever: they merge on top of the
// project-wide defaults.tools (per-locale wins) and under a flow step's own
// config (the step still wins), the same precedence as the project presets.
type LocaleDefaults struct {
	Tools map[string]map[string]any `yaml:"tools,omitempty" json:"tools,omitempty"`
}

// VoiceBinding binds a voice profile by name: to the project under
// `defaults.voice`, or to a region of the context space under a profile's
// `voice:`. Exactly one source is expected: a profile the project's voice store
// holds (Profile), or a built-in starter pack (Pack). The short form is the
// profile's id alone, `voice: fernwell`, which reads as `voice: {profile:
// fernwell}`.
//
// A recipe never names a file. The store is what every surface answers from,
// and `kapi store import` is what reads a profile file into it, so a binding
// to the file would read as in force while the store held something else.
type VoiceBinding struct {
	// Profile names a profile in the project's voice store, by id or by name.
	Profile string `yaml:"profile,omitempty" json:"profile,omitempty"`
	// Pack names a built-in starter pack.
	Pack string `yaml:"pack,omitempty" json:"pack,omitempty"`

	// namedFile is the path a recipe gave in a form that names a file: the
	// scalar `voice: <path>`, or `profile_file: <path>`. It is kept only so
	// validate can reject the binding with the field it sits under.
	namedFile string
}

// UnmarshalYAML reads the mapping form and the short form, a scalar naming a
// profile. A scalar that is a path (it holds a separator or ends in a YAML
// extension), or a mapping carrying `profile_file:`, names a file; the path is
// kept for validate to reject.
func (b *VoiceBinding) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		if namesFile(node.Value) {
			*b = VoiceBinding{namedFile: node.Value}
		} else {
			*b = VoiceBinding{Profile: node.Value}
		}
		return nil
	}
	var mapping struct {
		Profile     string `yaml:"profile"`
		Pack        string `yaml:"pack"`
		ProfileFile string `yaml:"profile_file"`
	}
	if err := node.Decode(&mapping); err != nil {
		return err
	}
	*b = VoiceBinding{Profile: mapping.Profile, Pack: mapping.Pack, namedFile: mapping.ProfileFile}
	return nil
}

// validate checks that exactly one voice source is set and that none names a
// file. field names the recipe key being validated (`defaults.voice`, or a
// profile's own `profiles.<name>.voice`), so the message points at the binding
// at fault.
func (b *VoiceBinding) validate(field string) error {
	if b == nil {
		return nil
	}
	if b.namedFile != "" {
		then := "then bind the profile in it by name, `voice: {profile: <id>}` with the id `kapi voice profiles` lists"
		if field == DefaultVoiceField {
			then = "which binds the voice it brings here by name"
		}
		return retiredFileBinding(field, b.namedFile, "kapi.yaml binds a voice by name", then)
	}
	switch {
	case b.Profile == "" && b.Pack == "":
		return fmt.Errorf("%s: specify one of profile or pack", field)
	case b.Profile != "" && b.Pack != "":
		return fmt.Errorf("%s: profile and pack are mutually exclusive", field)
	}
	return nil
}

// namesFile reports whether a binding's value is a path to a file rather than a
// name: it holds a path separator or ends in a file extension kapi reads
// context from.
func namesFile(v string) bool {
	if strings.ContainsAny(v, `/\`) {
		return true
	}
	switch strings.ToLower(filepath.Ext(v)) {
	case ".yaml", ".yml", ".json", ".db", ".tbx":
		return true
	}
	return false
}

// renamedDefaultsKeys are `defaults:` keys the recipe spells differently,
// mapped to the current key. Left unnamed, such a key would be captured as an
// unknown extension and silently carry nothing. The top-level `source_gate`
// (the source coverage bar) is a separate key and stays valid.
var renamedDefaultsKeys = map[string]string{
	"source_gate": "translate_after",
}

// projectGateKeys are the gate keys of the top level of kapi.yaml. Under
// `defaults:` such a key would be captured as an unknown extension, and the
// project would have no gate.
var projectGateKeys = []string{"ship_gate", "ship_gates", "gates", "established_gate", "established_gates"}

// retiredDefaultsKeys are `defaults:` keys that named a context file. Each is
// rejected with the fix rather than captured as an unknown extension, where it
// would load and carry nothing.
var retiredDefaultsKeys = map[string]struct{ binds, then string }{
	"terms_source": {
		"kapi.yaml binds no terms file",
		"and the project's own terms govern with nothing bound (a profile binds a named store with `termstore: <name>`)",
	},
	"memory_source": {
		"kapi.yaml binds no content-memory file",
		"and the project's content memory contains it with nothing bound",
	},
}

// retiredFileBinding is the error for a recipe key that names a context file.
// The fix is the same for every kind: take the key out, read the file into the
// store once, and let the store answer from then on. The key goes first,
// because a recipe that still carries it does not load for the import either.
func retiredFileBinding(field, path, binds, then string) error {
	return fmt.Errorf("%s: %q is a file, and %s. Remove it and read the file into the store with `%s`, %s",
		field, path, binds, importCommandFor(path), then)
}

// importCommandFor is the import that reads a file at path: the project's own
// `.kapi/` layout needs no argument, any other directory is named.
func importCommandFor(path string) string {
	dir := filepath.ToSlash(filepath.Dir(filepath.Clean(path)))
	if dir == StateDirName {
		return "kapi store import"
	}
	return "kapi store import " + termtext.ShellArg(dir)
}

// RedactionSpec configures content redaction. The sensitive term list itself
// lives in a dedicated rules file (so it can be gitignored) referenced by
// Rules; this spec only points at it and selects detection backends. Declared
// under defaults for the project, on a collection, or on a content item; the
// most specific declaration governs a file and replaces the others whole
// (RedactionForPath).
type RedactionSpec struct {
	// Enabled turns redaction on for the files the declaration governs.
	Enabled bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	// Rules is the path to a redaction rules YAML file.
	Rules string `yaml:"rules,omitempty" json:"rules,omitempty"`
	// Detectors selects detection backends: "rules" and/or "entities".
	Detectors []string `yaml:"detectors,omitempty" json:"detectors,omitempty"`
	// Placeholder overrides the visible stand-in template, e.g.
	// "[REDACTED:{category}]".
	Placeholder string `yaml:"placeholder,omitempty" json:"placeholder,omitempty"`
}

// validateAt checks a redaction declaration at the recipe key at, such as
// `defaults.redaction` or `collections[1].content[0].redaction`. Every scope
// is checked by this one function.
//
// Detector identifiers mirror the redact tool's constants ("rules",
// "entities"); project keeps them as literals to avoid depending on the tools
// package.
//
// A declaration that names rules, detectors or a placeholder without
// `enabled: true` reads as a policy and redacts nothing: a scoped one replaces
// the defaults whole and so switches redaction off for its files, and the
// defaults' one leaves the project unredacted. It is refused. `enabled: false`
// alone is the way to switch redaction off.
func (r *RedactionSpec) validateAt(at string) error {
	if r == nil {
		return nil
	}
	for _, d := range r.Detectors {
		switch d {
		case "rules", "entities":
		default:
			return fmt.Errorf("%s: unknown detector %q (expected \"rules\" or \"entities\")", at, d)
		}
	}
	if r.Enabled {
		return nil
	}
	var set []string
	if r.Rules != "" {
		set = append(set, "rules")
	}
	if len(r.Detectors) > 0 {
		set = append(set, "detectors")
	}
	if r.Placeholder != "" {
		set = append(set, "placeholder")
	}
	if len(set) > 0 {
		return fmt.Errorf("%s sets %s without enabled: true, so it redacts nothing. Write enabled: true to apply the policy, or enabled: false with no other key to switch redaction off",
			at, strings.Join(set, " and "))
	}
	return nil
}

// FormatDefaults holds project-level default settings for a specific format.
type FormatDefaults struct {
	Preset string         `yaml:"preset,omitempty" json:"preset,omitempty"`
	Config map[string]any `yaml:"config,omitempty" json:"config,omitempty"`
	// Priority ranks this format among the formats of its own engine that
	// claim the same extension; higher wins. It never moves a file to
	// another engine: Engine does that.
	Priority int `yaml:"priority,omitempty" json:"priority,omitempty"`
	// Engine pins the engine that serves the extensions this format claims:
	// "native" or a declared plugin's name. The entry's key names a format
	// (`json`) or an extension (`.json`).
	Engine string `yaml:"engine,omitempty" json:"engine,omitempty"`
}

// Conflict policy values for Defaults.Merge.ConflictPolicy (AD-017).
const (
	ConflictPolicyTranslatorWins = "translator-wins"
	ConflictPolicyExistingWins   = "existing-wins"
	ConflictPolicyNewestWins     = "newest-wins"
)

// Materialize policy values for Defaults.Materialize (#1078 C2/C3).
const (
	// MaterializeManual: delivery stays with the person. Bringing the target
	// files up to date is an explicit `kapi merge` (or `kapi up
	// --materialize`). The default, and the policy that claims no gate.
	MaterializeManual = "manual"
	// MaterializeOnConverge: the run owns delivery under the ship gate. Its
	// passes draft, and the localized files are written at the end for every
	// locale whose gated scopes are all shippable. A parked locale has no
	// files at all.
	MaterializeOnConverge = "on-converge"
)

// ResolvedMaterialize returns the effective materialize policy, applying the
// default (manual) when the recipe does not set one.
func (d Defaults) ResolvedMaterialize() string {
	if d.Materialize == "" {
		return MaterializeManual
	}
	return d.Materialize
}

// validateMaterialize checks Defaults.Materialize.
func (d Defaults) validateMaterialize() error {
	switch d.Materialize {
	case "", MaterializeManual, MaterializeOnConverge:
		return nil
	default:
		return fmt.Errorf("defaults.materialize: unknown value %q (expected %q or %q)",
			d.Materialize, MaterializeOnConverge, MaterializeManual)
	}
}

// AnnotationDefaults narrows which annotation types a writer draws into the
// document as inline marks: a located term as an XLIFF <mrk>, as an HTML
// <span>.
//
// A format declares the ceiling. Its writer names the types it knows how to
// draw (format.InlineAnnotationWriter, recorded on
// registry.FormatInfo.InlineAnnotations), and a recipe can only narrow that
// set. Two things follow, both wanted: a format that gains the capability
// starts projecting without anyone editing a recipe, and a project that wants
// a clean export with no marks in it can still say so.
type AnnotationDefaults struct {
	// Write names the annotation types to draw, out of what the format
	// declares it can carry. Empty means the declaration stands: every type
	// the writer can draw, it draws.
	//
	// Naming a type the format cannot carry asks for nothing rather than
	// failing. The recipe is one document describing many formats, and a
	// project that wants terms marked wherever they can be should not have to
	// enumerate which of its outputs happen to support it.
	Write []string `yaml:"write,omitempty" json:"write,omitempty"`
}

// EffectiveInlineAnnotations is the annotation types a writer draws for this
// project: what the format declared it can carry, narrowed by what the recipe
// asked for, in the format's declared order.
func (a AnnotationDefaults) EffectiveInlineAnnotations(declared []string) []string {
	if len(a.Write) == 0 || len(declared) == 0 {
		return declared
	}
	want := make(map[string]bool, len(a.Write))
	for _, t := range a.Write {
		want[t] = true
	}
	out := make([]string, 0, len(declared))
	for _, t := range declared {
		if want[t] {
			out = append(out, t)
		}
	}
	return out
}

// MergeDefaults governs kapi merge behavior (AD-017).
type MergeDefaults struct {
	// ConflictPolicy governs what merge does with a returned unit whose
	// translation changed in the project since the extraction: the returned
	// one replaces it ("translator-wins", the default), the project's is kept
	// ("existing-wins"), or the newer file wins ("newest-wins").
	ConflictPolicy string `yaml:"conflict_policy,omitempty" json:"conflict_policy,omitempty"`
}

// MemoryDefaults is the recipe's `defaults.memory` block. It takes no keys:
// extract pre-fills a target from an exact match or a cosmetic edit of an
// approved source, as every automatic fill does, with nothing to tune.
type MemoryDefaults struct {
	// RetiredFuzzyThreshold holds `defaults.memory.fuzzy_threshold`, which set
	// the score a near match needed to be pre-filled on extract. A recipe that
	// still carries it does not load (validate).
	RetiredFuzzyThreshold yaml.Node `yaml:"fuzzy_threshold,omitempty" json:"-"`
}

// SegmentationDefaults governs the opt-in SRX segmentation overlay (AD-017).
type SegmentationDefaults struct {
	// Source toggles sentence-level segmentation of source text on extract.
	Source bool `yaml:"source,omitempty" json:"source,omitempty"`

	// SRX optionally points at an SRX rules file. When empty, built-in
	// default rules are used.
	SRX string `yaml:"srx,omitempty" json:"srx,omitempty"`
}

// ResolvedConflictPolicy returns the effective conflict policy, applying the
// default when the recipe does not set one.
func (m MergeDefaults) ResolvedConflictPolicy() string {
	if m.ConflictPolicy == "" {
		return ConflictPolicyTranslatorWins
	}
	return m.ConflictPolicy
}

func (m MergeDefaults) validate() error {
	switch m.ConflictPolicy {
	case "", ConflictPolicyTranslatorWins, ConflictPolicyExistingWins, ConflictPolicyNewestWins:
		return nil
	default:
		return fmt.Errorf("defaults.merge.conflict_policy: unknown value %q (expected one of %q, %q, %q)",
			m.ConflictPolicy,
			ConflictPolicyTranslatorWins,
			ConflictPolicyExistingWins,
			ConflictPolicyNewestWins)
	}
}

func (t MemoryDefaults) validate() error {
	if t.RetiredFuzzyThreshold.Kind != 0 {
		return errors.New("defaults.memory.fuzzy_threshold: is retired. Extract pre-fills only an exact match or a cosmetic edit of an approved source, and a near match for different words reaches the translate step as the block's prior version. Remove the key")
	}
	return nil
}

// PluginSpec describes a plugin dependency with version constraints and settings.
// Supports short form (bare string → version range) and long form (struct).
//
// Short form: okapi: "^1.47.0"
// Long form:
//
//	okapi:
//	  version: "^0.38.0"
//	  framework_version: "^1.47.0"
//	  format_priority: 200
type PluginSpec struct {
	Version          string `yaml:"version,omitempty" json:"version,omitempty"`
	FrameworkVersion string `yaml:"framework_version,omitempty" json:"framework_version,omitempty"`
	// FormatPriority ranks this plugin among the plugins the recipe declares
	// when several claim an extension no built-in format does: higher comes
	// first, and equal ranks fall to name order. The built-in formats come
	// before every plugin unless Defaults.Engine names one.
	FormatPriority int `yaml:"format_priority,omitempty" json:"format_priority,omitempty"`
}

// UnmarshalYAML implements custom YAML unmarshaling for PluginSpec.
// A scalar string is treated as the version range (short form).
// A mapping is decoded as the full struct (long form).
func (s *PluginSpec) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		s.Version = node.Value
		return nil
	}
	type pluginSpecAlias PluginSpec
	var alias pluginSpecAlias
	if err := node.Decode(&alias); err != nil {
		return err
	}
	*s = PluginSpec(alias)
	return nil
}

// Collection is either a bare content entry or a named collection of content
// items.
//
// Bare entry (has path, no content):
//
//   - path: "src/**/*"
//     target: "output/{lang}/**/*"
//
// Named collection (the ordinary form):
//
//   - name: bowrain-docs
//     channel: bowrain/docs
//     base: bowrain/web/docs
//     content:
//   - path: "docs/**/*.mdx"
//     target: "i18n/{lang}/{path}.mdx"
type Collection struct {
	Name            string           `yaml:"name,omitempty" json:"name,omitempty"`
	SourceLanguage  model.LocaleID   `yaml:"source_language,omitempty" json:"source_language,omitempty"`
	TargetLanguages []model.LocaleID `yaml:"target_languages,omitempty" json:"target_languages,omitempty"`
	Content         []ContentItem    `yaml:"content,omitempty" json:"content,omitempty"`

	// Base is the directory this collection lives in: every content path,
	// target and item base below is written relative to it, so a collection
	// reads as the tree it governs rather than as a repeated prefix. Empty
	// means the paths are project-relative.
	Base string `yaml:"base,omitempty" json:"base,omitempty"`

	// Channel places this collection's content at a point in the project's
	// context space, written as the qualified `profile/channel`. A bare channel
	// name is rejected, and the error spells out the qualified form(s) to write
	// (ResolveChannel). The point selects the profile whose governance
	// (voice, terms) a run carries over this content, and the channel then
	// selects the matching override inside that voice. Empty means the
	// project's default point governs it. Named collections only: a point is
	// resolved by collection name, so an unnamed entry has nothing to resolve.
	Channel string `yaml:"channel,omitempty" json:"channel,omitempty"`

	// Coordinates places this collection on the DECLARED axes: the ones a
	// project names for itself, brand among them. It overlays
	// `defaults.coordinates`, per axis, so a collection moves on the one axis
	// it differs on and inherits the rest.
	//
	// The structural axes come from `channel:` above and are not written here.
	Coordinates map[string]string `yaml:"coordinates,omitempty" json:"coordinates,omitempty"`

	// SourceOnly declares that this collection has no target language and is
	// never translated: a run reads it, checks it, and writes nothing back.
	// Package descriptions and installer strings are the usual case.
	//
	// It is an assertion. Naming no target already makes a collection
	// source-only, so the flag adds no behaviour. It records that the missing
	// target is intended. Validate rejects a
	// collection that sets it and also carries a target, so the declaration and
	// the items cannot drift into disagreeing.
	SourceOnly bool `yaml:"source_only,omitempty" json:"source_only,omitempty"`

	// Priority orders this collection's content for review against the
	// project's other collections: high, normal or low. Empty takes
	// defaults.priority. A review surface deals the high collections first and
	// the low ones last.
	Priority string `yaml:"priority,omitempty" json:"priority,omitempty"`

	// Redaction is the redaction policy for the files this collection's items
	// claim, on a named collection and on a bare entry alike. It replaces
	// `defaults.redaction` for those files whole, and an item's own
	// redaction replaces it in turn (RedactionForPath).
	Redaction *RedactionSpec `yaml:"redaction,omitempty" json:"redaction,omitempty"`

	// Bare entry fields (the short form, promoted from ContentItem).
	Path   string      `yaml:"path,omitempty" json:"path,omitempty"`
	Format *FormatSpec `yaml:"format,omitempty" json:"format,omitempty"`
	Target string      `yaml:"target,omitempty" json:"target,omitempty"`

	// Extras captures keys the framework does not know about, both for
	// bare entries and for named-collection wrappers. Platform layers
	// decode their per-collection / per-bare-entry extensions from here.
	Extras map[string]yaml.Node `yaml:",inline" json:"-"`
}

// IsBareEntry reports whether this is a bare entry (has path, no content).
func (c *Collection) IsBareEntry() bool {
	return c.Path != "" && len(c.Content) == 0
}

// validateTargetInside refuses a target template that lies outside the
// project: an absolute path, or one that climbs out of the project directory
// with "..". The template is judged as written, with each token taken as a
// name, so every file it expands to stays beneath the project. A target that a
// symbolic link inside the project leads outside is refused when it is
// written.
func validateTargetInside(field, target string) error {
	if target == "" {
		return nil
	}
	t := filepath.FromSlash(target)
	if filepath.IsAbs(t) || filepath.VolumeName(t) != "" || strings.HasPrefix(target, "/") || !filepath.IsLocal(filepath.Clean(t)) {
		return fmt.Errorf("%s: %q lies outside the project. Move kapi.yaml or the target so the target lies inside the project", field, target)
	}
	return nil
}

// validateInside refuses a path a recipe names that is absolute or climbs out
// of the project, in the wording validateTargetInside uses for a target. what
// names the thing for the remedy ("the directory", "the file").
func validateInside(field, p, what string) error {
	if p == "" {
		return nil
	}
	t := filepath.FromSlash(p)
	if filepath.IsAbs(t) || filepath.VolumeName(t) != "" || strings.HasPrefix(p, "/") || !filepath.IsLocal(filepath.Clean(t)) {
		return fmt.Errorf("%s: %q lies outside the project. Move kapi.yaml or %s so %s lies inside the project", field, p, what, what)
	}
	return nil
}

// validateSourceOnly rejects a collection that declares source_only and then
// contradicts it.
//
// Without the flag, a collection with no target and a collection whose target
// was forgotten are the same recipe, so the mistake reads as a decision and the
// content is quietly never translated. The flag is only worth having if it is
// checked: an unchecked one drifts away from the items under it and becomes a
// second, wrong answer to the question the items already answer.
//
// Both spellings of a target are covered (the collection's own
// target_languages, and each item's target path), because either alone would
// leave a way to declare the contradiction.
func (c *Collection) validateSourceOnly(i int) error {
	if !c.SourceOnly {
		return nil
	}
	where := fmt.Sprintf("collections[%d]", i)
	if c.Name != "" {
		where = fmt.Sprintf("%s (%q)", where, c.Name)
	}
	if len(c.TargetLanguages) > 0 {
		return fmt.Errorf("%s: source_only is set, so target_languages must be empty (found %v)", where, c.TargetLanguages)
	}
	if c.Target != "" {
		return fmt.Errorf("%s: source_only is set, so the entry cannot have a target (found %q)", where, c.Target)
	}
	for j, item := range c.Content {
		if item.Target != "" {
			return fmt.Errorf("%s: source_only is set, so content[%d] cannot have a target (found %q)", where, j, item.Target)
		}
		if len(item.TargetLanguages) > 0 {
			return fmt.Errorf("%s: source_only is set, so content[%d] cannot have target_languages (found %v)", where, j, item.TargetLanguages)
		}
	}
	return nil
}

// EffectiveItems returns the collection's items with Base folded in: every
// path, target and item base joined onto the collection's base, so every
// consumer downstream sees project-relative paths and never has to know a base
// was declared. An item that declares no base of its own keeps none. The
// target tokens then relativize against the joined pattern's own fixed prefix,
// which is what makes `base:` a location and not a second relativization root.
//
// For bare entries it wraps the promoted fields as a single-item slice,
// carrying the bare entry's Extras so platform-specific per-item fields
// survive.
//
// The collection's languages fold in the same way its base does: an item that
// declares none of its own carries the collection's. Every host path resolves
// an item's languages with no collection in hand
// (`ResolvedTargetLanguages(nil, defaults)`), so this fold is what makes a
// collection-level `target_languages:` reach coverage, checks, the plan and
// the convergence fan-out.
func (c *Collection) EffectiveItems() []ContentItem {
	items := make([]ContentItem, c.effectiveLen())
	for j := range items {
		items[j] = c.effectiveItem(j)
	}
	return items
}

// effectiveLen is len(c.EffectiveItems()).
func (c *Collection) effectiveLen() int {
	if c.IsBareEntry() {
		return 1
	}
	return len(c.Content)
}

// effectivePath is c.EffectiveItems()[j].Path, computed without the item.
func (c *Collection) effectivePath(j int) string {
	p := c.Path
	if !c.IsBareEntry() {
		p = c.Content[j].Path
	}
	return JoinBase(c.Base, p)
}

// effectiveItem is c.EffectiveItems()[j], computed alone.
func (c *Collection) effectiveItem(j int) ContentItem {
	var item ContentItem
	if c.IsBareEntry() {
		item = ContentItem{
			Path:   c.Path,
			Format: c.Format,
			Target: c.Target,
			Extras: c.Extras,
		}
	} else {
		item = c.Content[j]
	}
	if item.SourceLanguage == "" {
		item.SourceLanguage = c.SourceLanguage
	}
	if len(item.TargetLanguages) == 0 {
		item.TargetLanguages = c.TargetLanguages
	}
	if c.Base == "" {
		return item
	}
	item.Path = JoinBase(c.Base, item.Path)
	item.Target = JoinBase(c.Base, item.Target)
	item.Base = JoinBase(c.Base, item.Base)
	return item
}

// JoinBase prefixes a collection-relative path with the collection's base.
// An empty path stays empty, since an item with no target has no target under
// a base either. An absolute path is left alone so the escape check
// downstream still sees it.
func JoinBase(base, p string) string {
	if base == "" || p == "" {
		return p
	}
	if strings.HasPrefix(p, "/") {
		return p
	}
	return strings.TrimSuffix(filepath.ToSlash(base), "/") + "/" + p
}

// ContentItem is a single content pattern within a collection.
type ContentItem struct {
	Path            string           `yaml:"path" json:"path"`
	Format          *FormatSpec      `yaml:"format,omitempty" json:"format,omitempty"`
	Target          string           `yaml:"target,omitempty" json:"target,omitempty"`
	Base            string           `yaml:"base,omitempty" json:"base,omitempty"`
	SourceLanguage  model.LocaleID   `yaml:"source_language,omitempty" json:"source_language,omitempty"`
	TargetLanguages []model.LocaleID `yaml:"target_languages,omitempty" json:"target_languages,omitempty"`

	// Channel overrides the collection's `channel:` for the files this item
	// matches. It is the one place a single file, or a sub-pattern, sits at a
	// different point in the context space than the rest of its collection. It
	// takes the same qualified `profile/channel` form and the same validator as
	// a collection's channel; empty inherits the collection's. A run resolves it
	// per file through ResolveGovernanceForPath.
	Channel string `yaml:"channel,omitempty" json:"channel,omitempty"`

	// Redaction is the redaction policy for the files this item claims. It
	// replaces the collection's redaction and `defaults.redaction` for them
	// whole; nil inherits the collection's, then the defaults'.
	Redaction *RedactionSpec `yaml:"redaction,omitempty" json:"redaction,omitempty"`

	// Comments declares the comments in this item's files as content.
	Comments ContentComments `yaml:"comments,omitempty" json:"comments,omitzero"`

	// Coordinates refines the collection's point for the files this item
	// matches, per declared axis, as Channel refines its channel: an item in
	// a campaign at the Oslo market can sit at one district of it. It is
	// validated like a collection's coordinates (CoordinatesAt).
	Coordinates map[string]string `yaml:"coordinates,omitempty" json:"coordinates,omitempty"`

	// RetiredConstraints and RetiredBlocks hold an item's `constraints:` and
	// `blocks:`, which a recipe no longer writes: slot facts and block entries
	// are stated in a context file beside the content (contextfile.go). A
	// recipe that holds either fails to load and names the file.
	RetiredConstraints yaml.Node `yaml:"constraints,omitempty" json:"-"`
	RetiredBlocks      yaml.Node `yaml:"blocks,omitempty" json:"-"`

	// Extras captures unknown keys at the per-item level. Platform layers
	// decode their per-item fields from here.
	Extras map[string]yaml.Node `yaml:",inline" json:"-"`
}

// ResolvedSourceLanguage returns the source language for this item, falling
// back through collection and project defaults.
//
// The answer is canonical BCP-47 whatever style the recipe wrote, because this
// is where a declared locale becomes the identity a run, a store lookup and a
// coverage tally all key on. The recipe itself is left as written.
func (item *ContentItem) ResolvedSourceLanguage(coll *Collection, defaults Defaults) model.LocaleID {
	if item.SourceLanguage != "" {
		return locale.Normalize(item.SourceLanguage)
	}
	if coll != nil && coll.SourceLanguage != "" {
		return locale.Normalize(coll.SourceLanguage)
	}
	return locale.Normalize(defaults.SourceLanguage)
}

// ResolvedTargetLanguages returns the target languages for this item, falling
// back through collection and project defaults, canonicalized as
// ResolvedSourceLanguage is.
func (item *ContentItem) ResolvedTargetLanguages(coll *Collection, defaults Defaults) []model.LocaleID {
	if len(item.TargetLanguages) > 0 {
		return normalizeLocales(item.TargetLanguages)
	}
	if coll != nil && len(coll.TargetLanguages) > 0 {
		return normalizeLocales(coll.TargetLanguages)
	}
	return normalizeLocales(defaults.TargetLanguages)
}

// validateFrozenLanguages refuses a frozen language that is also a target
// language or the source language, or that is listed twice.
func (d Defaults) validateFrozenLanguages() error {
	seen := map[model.LocaleID]bool{}
	for _, l := range normalizeLocales(d.TargetLanguages) {
		seen[l] = true
	}
	src := locale.Normalize(d.SourceLanguage)
	for _, l := range normalizeLocales(d.FrozenLanguages) {
		switch {
		case l == "":
			return errors.New("defaults.frozen_languages: an entry is empty")
		case l == src:
			return fmt.Errorf("defaults.frozen_languages: %s is the source language", l)
		case seen[l]:
			return fmt.Errorf("defaults.frozen_languages: %s is also a target language or listed twice. A language is either drafted (target_languages) or frozen, not both", l)
		}
		seen[l] = true
	}
	return nil
}

// ResolvedFrozenLanguages returns defaults.frozen_languages normalized and
// sorted, nil when the recipe declares none.
func (d Defaults) ResolvedFrozenLanguages() []model.LocaleID {
	if len(d.FrozenLanguages) == 0 {
		return nil
	}
	out := normalizeLocales(d.FrozenLanguages)
	slices.Sort(out)
	return slices.Compact(out)
}

// normalizeLocales canonicalizes a declared list, leaving the caller's slice
// alone. A locale that will not parse is left as written. validateLocales has
// already refused a recipe holding one. A lookup that misses is a better
// answer here than a panic.
func normalizeLocales(in []model.LocaleID) []model.LocaleID {
	if len(in) == 0 {
		return in
	}
	out := make([]model.LocaleID, len(in))
	for i, l := range in {
		out[i] = locale.Normalize(l)
	}
	return out
}

// DeclaresTargetLanguages reports whether the recipe names a target language
// anywhere its content could be written to one: in `defaults.target_languages`,
// or on a collection or item that also declares a target template. False means
// the project is MONOLINGUAL: there is no per-language work to plan, price or
// run, so a caller must not ask for an AI provider or quote a translation cost.
//
// It reads the recipe only: no glob expands, nothing is stat-ed. A caller that
// needs the locales themselves resolves the content instead.
func (p *KapiProject) DeclaresTargetLanguages() bool {
	if len(p.Defaults.TargetLanguages) > 0 {
		return true
	}
	for i := range p.Collections {
		for _, item := range p.Collections[i].EffectiveItems() {
			if item.Target != "" && len(item.TargetLanguages) > 0 {
				return true
			}
		}
	}
	return false
}

// WritesTargets reports whether any collection item names a target path, the
// place a translation is written. A project can declare target languages and
// still write none: every collection without a `target:` is source-only.
func (p *KapiProject) WritesTargets() bool {
	for i := range p.Collections {
		for _, item := range p.Collections[i].EffectiveItems() {
			if item.Target != "" {
				return true
			}
		}
	}
	return false
}

// FormatSpec is the per-item format override.
// Supports short form (scalar string → just the name) and long form (mapping).
//
// Short form: format: okf_html
// Long form:
//
//	format:
//	  name: okf_html
//	  preset: lenient
//	  config: {escapeGT: false}
type FormatSpec struct {
	Name   string         `yaml:"name" json:"name"`
	Preset string         `yaml:"preset,omitempty" json:"preset,omitempty"`
	Config map[string]any `yaml:"config,omitempty" json:"config,omitempty"`
}

// UnmarshalYAML implements custom YAML unmarshaling for FormatSpec.
// A scalar string is treated as the format name (short form).
// A mapping is decoded as the full struct (long form).
func (f *FormatSpec) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		f.Name = node.Value
		return nil
	}
	type formatSpecAlias FormatSpec
	var alias formatSpecAlias
	if err := node.Decode(&alias); err != nil {
		return err
	}
	*f = FormatSpec(alias)
	return nil
}

// LoadOptions tunes Load behavior.
//
// The zero value matches the historical Load semantics (full validation
// including the requires-extension check). Setting SkipRequiresCheck lets
// higher layers (the CLI) intercept missing-plugin failures and offer an
// interactive auto-install before re-validating.
type LoadOptions struct {
	// SkipRequiresCheck disables the "every requires.<plugin> must have
	// a registered extension" check during Validate. The rest of
	// validation still runs (version, content shape, flow shape, extras
	// schema, version-constraint syntax). Callers that set this should
	// run ValidateRequires explicitly once they've taken any
	// remediation actions (e.g. auto-installing the missing plugin).
	SkipRequiresCheck bool
	// SkipContextFiles leaves the context files beside the content unread
	// (KapiProject.ContextFiles stays nil), for a caller that reads only the
	// recipe's own declarations, such as its axes. The result must not
	// resolve slot facts or placements, nor encode governance.
	SkipContextFiles bool
}

// Load reads a .kapi project file from the given path. It is a
// backwards-compatible wrapper around LoadWithOptions that runs full
// validation.
func Load(path string) (*KapiProject, error) {
	return LoadWithOptions(path, LoadOptions{})
}

// LoadWithOptions reads a .kapi project file with the given options.
//
// When opts.SkipRequiresCheck is set, missing extension groups named in
// the recipe's requires: block do NOT fail Validate. The caller is
// expected to call ValidateRequires once it's had a chance to install
// missing plugins.
func LoadWithOptions(path string, opts LoadOptions) (*KapiProject, error) {
	data, err := os.ReadFile(path)
	if data, err = OrDraft(path, data, err); err != nil {
		return nil, fmt.Errorf("read project manifest: %w", err)
	}

	var proj KapiProject
	if err := yaml.Unmarshal(data, &proj); err != nil {
		return nil, fmt.Errorf("parse project manifest %s: %w", path, RecipeYAMLError(err))
	}
	proj.basis = newBasis(path, data)

	if err := proj.validate(opts); err != nil {
		return nil, fmt.Errorf("invalid project manifest %s: %w", path, err)
	}
	if err := proj.checkPlaceShapes(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("invalid project manifest %s: %w", path, err)
	}
	if !opts.SkipContextFiles {
		if err := proj.LoadContextFilesAt(filepath.Dir(path)); err != nil {
			return nil, fmt.Errorf("invalid context file in %s: %w", filepath.Dir(path), err)
		}
	}
	// A key that is nearly a field is preserved like any other unknown one, so
	// nothing above this line catches it. See keywarnings.go and #2223.
	reportKeyWarnings(path, &proj)

	return &proj, nil
}

// Edit reads the recipe at path, applies edit to it, checks the result as
// LoadWithOptions checks a recipe, and writes it back, all under the lock
// every commit of the file takes, so nothing changes the file between the
// read and the write. It returns the project as written.
//
// The recipe is read without the checks a load runs, and checked once the
// edit is applied, so an edit can repair the part of a recipe that fails
// them (a context: block naming no backend this build knows), keeping
// everything else the file holds. A file that cannot be read or parsed, or a
// result that still fails the checks, is returned as an error and nothing is
// written.
func Edit(ctx context.Context, path string, opts LoadOptions, edit func(*KapiProject) error) (*KapiProject, error) {
	var out *KapiProject
	err := filehome.WithLock(ctx, path, func(ctx context.Context) error {
		data, err := readRecipeFile(path)
		if err != nil {
			return fmt.Errorf("read project manifest: %w", err)
		}
		var proj KapiProject
		if err := yaml.Unmarshal(data, &proj); err != nil {
			return fmt.Errorf("parse project manifest %s: %w", path, RecipeYAMLError(err))
		}
		if err := edit(&proj); err != nil {
			return err
		}
		if proj.Version == "" {
			proj.Version = CurrentVersion
		}
		if err := proj.validate(opts); err != nil {
			return fmt.Errorf("invalid project manifest %s: %w", path, err)
		}
		if err := proj.checkPlaceShapes(filepath.Dir(path)); err != nil {
			return fmt.Errorf("invalid project manifest %s: %w", path, err)
		}
		if err := writeRecipeLocked(ctx, path, &proj, &proj); err != nil {
			return err
		}
		if err := proj.LoadContextFilesAt(filepath.Dir(path)); err != nil {
			return fmt.Errorf("invalid context file in %s: %w", filepath.Dir(path), err)
		}
		out = &proj
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// CarryBasis makes p, a new value of the recipe from was read as, saved as
// from would be: only while the file still holds what from was read from.
// A caller that rebuilds a recipe from an edited copy (a snapshot an editor
// sent) calls it before the save.
func (p *KapiProject) CarryBasis(from *KapiProject) {
	if from != nil {
		p.basis = from.basis
	}
}

// ErrRecipeChanged is what Save returns for a recipe whose file changed
// after the project was loaded from it.
var ErrRecipeChanged = errors.New("changed since it was read")

// Save writes a recipe to the given path, keeping the comments and key order of
// whatever recipe is already there and writing nothing at all when the
// serialization is unchanged (core/yamledit).
//
// The save takes the lock every commit of the file takes (filehome.WithLock).
// Under it, a project loaded from a file is written only while the file still
// holds what it was loaded from. Otherwise the save is refused with
// ErrRecipeChanged and writes nothing, so of two saves from one read the
// later is refused rather than lost. A project built in memory, a save to
// another path are written only where no file is (ErrRecipeExists).
//
// A save with nothing new to write leaves the file alone: a convergence run
// that rewrote the recipe with identical content would be refused by the
// erasure gate.
func Save(path string, proj *KapiProject) error {
	return SaveContext(context.Background(), path, proj)
}

// SaveContext is Save, waiting for the file's lock only until ctx is done.
func SaveContext(ctx context.Context, path string, proj *KapiProject) error {
	return save(ctx, path, proj, proj)
}

// Document is a recipe held in a type of its own, such as a platform's view
// of the recipe with fields of its own at the top level. A type is a Document
// by embedding KapiProject; the project it embeds is the one whose basis
// guards the type's save, so a caller cannot pair a document with another
// project.
type Document interface {
	recipeProject() *KapiProject
}

// recipeProject is the project a Document embeds.
func (p *KapiProject) recipeProject() *KapiProject { return p }

// SaveDocument is SaveContext for a Document: doc is what is written, and
// the basis of the project it embeds guards the write as it guards Save.
func SaveDocument(ctx context.Context, path string, doc Document) error {
	return save(ctx, path, doc.recipeProject(), doc)
}

// LoadDocument reads the recipe at path into doc and returns the bytes it
// read. A save of doc is then guarded as a loaded project's is
// (ErrRecipeChanged). The basis of the project doc embeds is the file as this
// read it, and nothing else can set one. The recipe is read
// through its directory, so a link that leads out of the directory is
// refused, as is anything that is not a regular file. The doc is decoded and
// nothing more; the caller checks it.
func LoadDocument(path string, doc Document) ([]byte, error) {
	data, err := readRecipeFile(path)
	if err != nil {
		return nil, fmt.Errorf("read project manifest: %w", err)
	}
	if err := yaml.Unmarshal(data, doc); err != nil {
		return nil, fmt.Errorf("parse project manifest %s: %w", path, RecipeYAMLError(err))
	}
	doc.recipeProject().basis = newBasis(path, data)
	return data, nil
}

// EditDocument is Edit for a Document. It holds the file's lock throughout, so nothing changes
// the file between the read and the write. Under it, the recipe is read into
// doc, which holds nothing yet, and edit is called with the bytes read. The
// project is then checked as LoadWithOptions checks a recipe, and doc is
// written back. The edit function makes the change and checks the fields of
// doc that its project does not hold. An error from it writes nothing.
func EditDocument(ctx context.Context, path string, opts LoadOptions, doc Document, edit func(data []byte) error) error {
	proj := doc.recipeProject()
	return filehome.WithLock(ctx, path, func(ctx context.Context) error {
		data, err := readRecipeFile(path)
		if err != nil {
			return fmt.Errorf("read project manifest: %w", err)
		}
		if err := yaml.Unmarshal(data, doc); err != nil {
			return fmt.Errorf("parse project manifest %s: %w", path, RecipeYAMLError(err))
		}
		if err := edit(data); err != nil {
			return err
		}
		if proj.Version == "" {
			proj.Version = CurrentVersion
		}
		if err := proj.validate(opts); err != nil {
			return fmt.Errorf("invalid project manifest %s: %w", path, err)
		}
		if err := proj.checkPlaceShapes(filepath.Dir(path)); err != nil {
			return fmt.Errorf("invalid project manifest %s: %w", path, err)
		}
		if err := writeRecipeLocked(ctx, path, proj, doc); err != nil {
			return err
		}
		if err := proj.LoadContextFilesAt(filepath.Dir(path)); err != nil {
			return fmt.Errorf("invalid context file in %s: %w", filepath.Dir(path), err)
		}
		return nil
	})
}

// SaveNew writes a new recipe at path where no file is, starting from the
// text template: its comments and key order are kept, and proj, when set,
// says what the recipe holds (yamledit.Marshal). It checks for a file and
// writes under the file's lock, so a recipe that appeared in between is
// refused with ErrRecipeExists and left as it is. proj, when set, is the
// project read from the written file.
func SaveNew(ctx context.Context, path string, template []byte, proj *KapiProject) error {
	return filehome.WithLock(ctx, path, func(ctx context.Context) error {
		if err := refuseExisting(path); err != nil {
			return err
		}
		next := template
		if proj != nil {
			if proj.Version == "" {
				proj.Version = CurrentVersion
			}
			var err error
			if next, err = yamledit.Marshal(template, proj); err != nil {
				return fmt.Errorf("write project manifest: %w", err)
			}
		}
		// What is written is checked as a load checks a recipe, so the
		// template and the project cannot make a recipe nobody meant.
		var check KapiProject
		if err := yaml.Unmarshal(next, &check); err != nil {
			return fmt.Errorf("write project manifest %s: %w", path, RecipeYAMLError(err))
		}
		if err := check.validate(LoadOptions{SkipRequiresCheck: true}); err != nil {
			return fmt.Errorf("write project manifest %s: %w", path, err)
		}
		if err := check.checkPlaceShapes(filepath.Dir(path)); err != nil {
			return fmt.Errorf("write project manifest %s: %w", path, err)
		}
		if err := commitRecipeLocked(ctx, path, "", next); err != nil {
			return err
		}
		if proj != nil {
			proj.basis = newBasis(path, next)
		}
		return nil
	})
}

// refuseExisting is ErrRecipeExists when path holds a file.
func refuseExisting(path string) error {
	_, err := readRecipeFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("read project manifest: %w", err)
	default:
		return fmt.Errorf("write project manifest %s: %w; read it and save that, or choose another path", path, ErrRecipeExists)
	}
}

// ErrRecipeExists is what Save returns for a project that was not read from
// path when path already holds a recipe.
var ErrRecipeExists = errors.New("already contains a kapi.yaml this project was not read from")

// save writes proj to path under the file's lock. A project read from path
// is written only while the file still holds what was read. Any other
// project is written only where no file is.
func save(ctx context.Context, path string, proj *KapiProject, doc any) error {
	if proj.Version == "" {
		proj.Version = CurrentVersion
	}
	return filehome.WithLock(ctx, path, func(ctx context.Context) error {
		if !proj.basis.guards(path) {
			if err := refuseExisting(path); err != nil {
				return err
			}
			return writeRecipeLocked(ctx, path, proj, doc)
		}
		current, err := readRecipeFile(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// The file is gone: there is nothing to lose by writing it.
		case err != nil:
			return fmt.Errorf("read project manifest: %w", err)
		case sha256.Sum256(current) != proj.basis.sum:
			return fmt.Errorf("write project manifest %s: %w; read it again and repeat the change", path, ErrRecipeChanged)
		}
		return writeRecipeLocked(ctx, path, proj, doc)
	})
}

// readRecipeFile reads the recipe at path through its directory
// (rootpath.ReadFile): a link that leads out of the directory, and anything
// that is not a regular file, is refused.
func readRecipeFile(path string) ([]byte, error) {
	return rootpath.ReadFile(filepath.Dir(path), path)
}

// writeRecipeLocked writes proj to path, ctx carrying the file's held lock,
// and records the written file as the project's basis. It keeps the comments
// and key order of the recipe already there (yamledit.Marshal) and writes
// nothing when the bytes would not change. The file is committed through a
// file home rooted at the recipe's directory (filehome.Home.Produce): the new
// bytes go to a temporary file of a fresh name beside the recipe, created
// exclusively, given the mode the recipe has and renamed into place, and the
// temporary file is removed on every failure. A recipe that is a link out of
// its directory is refused.
func writeRecipeLocked(ctx context.Context, path string, proj *KapiProject, doc any) error {
	original, err := readRecipeFile(path)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("read project manifest: %w", err)
	}
	next, err := yamledit.Marshal(original, doc)
	if err != nil {
		return fmt.Errorf("write project manifest: %w", err)
	}
	if exists && bytes.Equal(original, next) {
		removeLeftoverStage(path)
		proj.basis = newBasis(path, original)
		return nil
	}
	before := ""
	if exists {
		if before, err = filehome.Digest(path); err != nil {
			return fmt.Errorf("read project manifest: %w", err)
		}
	}
	if err := commitRecipeLocked(ctx, path, before, next); err != nil {
		return err
	}
	proj.basis = newBasis(path, next)
	return nil
}

// commitRecipeLocked commits next as the file at path through a file home
// rooted at its directory, ctx carrying the file's held lock. before is the
// file's digest as read, empty for a file that is not there.
func commitRecipeLocked(ctx context.Context, path, before string, next []byte) error {
	home := filehome.New(nil, filehome.Options{Root: filepath.Dir(path)})
	produced, err := home.Produce(ctx, path, before, func(w io.Writer) error {
		_, err := w.Write(next)
		return err
	})
	if err != nil {
		return fmt.Errorf("write project manifest: %w", err)
	}
	defer func() { _ = produced.Release() }()
	if err := produced.Commit(ctx); err != nil {
		return fmt.Errorf("write project manifest: %w", err)
	}
	removeLeftoverStage(path)
	return nil
}

// removeLeftoverStage removes <recipe>.tmp beside the recipe at path, the
// name an earlier writer staged the recipe under and could leave behind, so
// nobody commits it by accident. It removes only a regular file of that exact
// name in the recipe's directory, through that directory (os.Root): a link,
// a directory or anything else is left as it is, and no link is followed.
// It runs under the recipe's lock. A removal that fails leaves the file where
// it is and does not fail the save.
func removeLeftoverStage(path string) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return
	}
	defer root.Close()
	name := filepath.Base(path) + ".tmp"
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	_ = root.Remove(name)
}

// Validate checks that the project file is well-formed. Equivalent to
// validate(LoadOptions{}), so it runs the requires-extension check.
func (p *KapiProject) Validate() error {
	return p.validate(LoadOptions{})
}

// validate is the option-driven implementation behind Validate /
// LoadWithOptions. When opts.SkipRequiresCheck is set, it still
// validates the syntax of every requires constraint but does not fail
// when an extension group is missing.
func (p *KapiProject) validate(opts LoadOptions) error {
	if p.Version == "" {
		return errors.New("version is required")
	}
	if p.Version != CurrentVersion {
		return fmt.Errorf("unsupported version %q (expected %q)", p.Version, CurrentVersion)
	}
	if err := ValidateID(p.ID); err != nil {
		return err
	}
	if err := p.validateFlowsDir(); err != nil {
		return err
	}
	if err := refuseRetiredKeys(p.Extras); err != nil {
		return err
	}
	// At the top level the key would be captured as an unknown extension, and
	// the project would translate at the default level.
	if _, misplaced := p.Extras["translate_after"]; misplaced {
		return errors.New("translate_after: is a key of defaults: in kapi.yaml. Use defaults.translate_after")
	}
	for _, key := range sortedKeys(p.Defaults.Extras) {
		if slices.Contains(projectGateKeys, key) {
			return fmt.Errorf("defaults.%s: is a key of the top level of kapi.yaml. Move %s out of defaults", key, key)
		}
		if replacement, renamed := renamedDefaultsKeys[key]; renamed {
			return fmt.Errorf("defaults.%s: is no longer a key of kapi.yaml. Use defaults.%s", key, replacement)
		}
		if r, retired := retiredDefaultsKeys[key]; retired {
			var path string
			node := p.Defaults.Extras[key]
			_ = node.Decode(&path)
			return retiredFileBinding("defaults."+key, path, r.binds, r.then)
		}
	}
	if err := p.Defaults.Merge.validate(); err != nil {
		return err
	}
	if err := p.Defaults.validateMaterialize(); err != nil {
		return err
	}
	if err := p.Defaults.Memory.validate(); err != nil {
		return err
	}
	if err := p.Defaults.Redaction.validateAt("defaults.redaction"); err != nil {
		return err
	}
	if err := p.Defaults.Voice.validate("defaults.voice"); err != nil {
		return err
	}
	if err := p.validateSurfaces(); err != nil {
		return err
	}
	if err := p.Defaults.validateFrozenLanguages(); err != nil {
		return err
	}
	if _, known := model.ResolveTranslateAfter(p.Defaults.TranslateAfter); !known {
		return fmt.Errorf("defaults.translate_after: %q is not a source level. Use written (the default), established or none", p.Defaults.TranslateAfter)
	}
	if err := p.validateEngines(); err != nil {
		return err
	}
	if err := validateDirectives("defaults.comments.directives", p.Defaults.Comments.Directives, nil); err != nil {
		return err
	}
	if err := p.validateContextSpace(); err != nil {
		return err
	}
	if !ValidPriority(p.Defaults.Priority) {
		return fmt.Errorf("defaults.priority: %q is not one of high, normal, low", p.Defaults.Priority)
	}
	for i, c := range p.Collections {
		if err := c.validateSourceOnly(i); err != nil {
			return err
		}
		if !ValidPriority(c.Priority) {
			return fmt.Errorf("collections[%d].priority: %q is not one of high, normal, low", i, c.Priority)
		}
		if err := c.Redaction.validateAt(fmt.Sprintf("collections[%d].redaction", i)); err != nil {
			return err
		}
		if err := validateTargetInside(fmt.Sprintf("collections[%d].target", i), JoinBase(c.Base, c.Target)); err != nil {
			return err
		}
		if c.IsBareEntry() {
			if c.Path == "" {
				return fmt.Errorf("collections[%d]: path is required for bare entries", i)
			}
		} else {
			if c.Path != "" {
				return fmt.Errorf("collections[%d]: collection %q cannot have a path (use content)", i, c.Name)
			}
			if len(c.Content) == 0 {
				return fmt.Errorf("collections[%d]: collection %q must have at least one content item", i, c.Name)
			}
			for j, item := range c.Content {
				if item.Path == "" {
					return fmt.Errorf("collections[%d].content[%d]: path is required", i, j)
				}
				if err := validateTargetInside(fmt.Sprintf("collections[%d].content[%d].target", i, j), JoinBase(c.Base, item.Target)); err != nil {
					return err
				}
				if err := item.validateCommentsOnly(fmt.Sprintf("collections[%d].content[%d]", i, j)); err != nil {
					return err
				}
				if err := item.Redaction.validateAt(fmt.Sprintf("collections[%d].content[%d].redaction", i, j)); err != nil {
					return err
				}
				field := fmt.Sprintf("collections[%d].content[%d].comments.directives", i, j)
				if err := validateDirectives(field, item.Comments.Directives, p.Defaults.Comments.Directives); err != nil {
					return err
				}
			}
		}
	}
	for name, spec := range p.Flows {
		if len(spec.Steps) == 0 {
			return fmt.Errorf("flow %q: at least one step is required", name)
		}
		for j, step := range spec.Steps {
			if step.Tool == "" && len(step.Parallel) == 0 {
				return fmt.Errorf("flow %q step[%d]: tool is required", name, j)
			}
		}
		if err := flow.CheckRenamedTools(spec.Steps); err != nil {
			return fmt.Errorf("flow %q %w", name, err)
		}
	}
	if err := p.validateToolConfigs(); err != nil {
		return err
	}
	if err := p.validateRequiresSyntax(); err != nil {
		return err
	}
	if !opts.SkipRequiresCheck {
		if err := p.validateRequiresExtensionsRegistered(); err != nil {
			return err
		}
	}
	if err := validateExtras(ScopeProject, "", p.Extras); err != nil {
		return err
	}
	if err := validateExtras(ScopeDefaults, "defaults.", p.Defaults.Extras); err != nil {
		return err
	}
	for i, c := range p.Collections {
		prefix := fmt.Sprintf("collections[%d].", i)
		if err := validateExtras(ScopeCollection, prefix, c.Extras); err != nil {
			return err
		}
		for j, item := range c.Content {
			ip := fmt.Sprintf("collections[%d].content[%d].", i, j)
			if err := validateExtras(ScopeItem, ip, item.Extras); err != nil {
				return err
			}
		}
	}
	if err := p.validateLocales(); err != nil {
		return err
	}
	return nil
}

// validateToolConfigs refuses a tool config the recipe may not hold
// (registry.StepConfigError), in every place the recipe writes one: a flow
// step, a `defaults.tools` preset and a per-locale preset under
// `defaults.locales`. Flows, tools and locales are visited in name order, so
// a recipe with two such configs always reports the same one first.
func (p *KapiProject) validateToolConfigs() error {
	for _, name := range sortedKeys(p.Flows) {
		if spec := p.Flows[name]; spec != nil {
			if err := flow.CheckStepConfigs(spec.Steps, fmt.Sprintf("flows.%s.steps", name)); err != nil {
				return err
			}
		}
	}
	presets := func(tools map[string]map[string]any, at string) error {
		for _, id := range sortedKeys(tools) {
			where := at + "." + id
			if err := registry.StepConfigError(registry.ToolID(id), tools[id], where, where); err != nil {
				return err
			}
		}
		return nil
	}
	if err := presets(p.Defaults.Tools, "defaults.tools"); err != nil {
		return err
	}
	for _, loc := range sortedKeys(p.Defaults.Locales) {
		if err := presets(p.Defaults.Locales[loc].Tools, fmt.Sprintf("defaults.locales.%s.tools", loc)); err != nil {
			return err
		}
	}
	return nil
}

// validateEngines checks that every engine the recipe names is the built-in
// one or a plugin the recipe declares. A plugin the recipe leaves out never
// serves its content, so naming it as the engine would select nothing.
func (p *KapiProject) validateEngines() error {
	check := func(field, engine string) error {
		if engine == "" || registry.NormalizeEngine(engine) == registry.SourceBuiltIn {
			return nil
		}
		if _, declared := p.Plugins[engine]; declared {
			return nil
		}
		return fmt.Errorf("%s: %q is not an engine this project can use. Use native, or the name of a plugin kapi.yaml declares under plugins", field, engine)
	}
	if err := check("defaults.engine", p.Defaults.Engine); err != nil {
		return err
	}
	for _, name := range sortedKeys(p.Defaults.Formats) {
		if err := check("defaults.formats."+name+".engine", p.Defaults.Formats[name].Engine); err != nil {
			return err
		}
	}
	return nil
}

// validateLocales rejects a recipe that names something which is not a locale.
//
// The recipe is where a locale is written by hand, so it is where a typo is
// caught. Downstream nothing can tell one apart from a language nobody has
// translated yet: a target of "engish" produces no files, no memory hits and no
// findings, and reports as 0% translated exactly as a real locale would.
//
// It validates and does not rewrite. What the recipe holds stays what the user
// wrote, so a later save round-trips their file rather than restyling it;
// canonicalization happens where a locale becomes internal state instead.
//
// A locale holds printable characters only. A recipe locale reaches terminal
// output, and canonicalization strips a codeset or modifier suffix
// ("en_US.UTF-8", "nb@bokmal") without reading it, so a control character
// there would otherwise pass.
func (p *KapiProject) validateLocales() error {
	check := func(field string, id model.LocaleID) error {
		if id == "" {
			return nil
		}
		if strings.IndexFunc(string(id), func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			return fmt.Errorf("%s: invalid locale %q: it contains a control or non-printing character", field, string(id))
		}
		if _, err := locale.Canonical(string(id)); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		return nil
	}

	if err := check("defaults.source_language", p.Defaults.SourceLanguage); err != nil {
		return err
	}
	for i, l := range p.Defaults.TargetLanguages {
		if err := check(fmt.Sprintf("defaults.target_languages[%d]", i), l); err != nil {
			return err
		}
	}
	for _, key := range sortedKeys(p.Defaults.Locales) {
		if err := check("defaults.locales."+key, model.LocaleID(key)); err != nil {
			return err
		}
	}
	for i, c := range p.Collections {
		prefix := fmt.Sprintf("collections[%d].", i)
		if err := check(prefix+"source_language", c.SourceLanguage); err != nil {
			return err
		}
		for j, l := range c.TargetLanguages {
			if err := check(fmt.Sprintf("%starget_languages[%d]", prefix, j), l); err != nil {
				return err
			}
		}
		for j, item := range c.Content {
			ip := fmt.Sprintf("collections[%d].content[%d].", i, j)
			if err := check(ip+"source_language", item.SourceLanguage); err != nil {
				return err
			}
			for k, l := range item.TargetLanguages {
				if err := check(fmt.Sprintf("%starget_languages[%d]", ip, k), l); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// sortedKeys returns a map's keys in deterministic order, so validation reports
// the same message on every load.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// validateRequiresSyntax checks every Requires entry for non-empty
// plugin name and well-formed version constraint. It does not check
// whether the extension is registered with the framework.
func (p *KapiProject) validateRequiresSyntax() error {
	for name, constraint := range p.Requires {
		if name == "" {
			return errors.New("requires: plugin name cannot be empty")
		}
		if !validVersionConstraint(constraint) {
			return fmt.Errorf("requires.%s: invalid version constraint %q (use semver: ^1.0, >=1.4.0, 1.4.0, ~1.4.2, or *)", name, constraint)
		}
	}
	return nil
}

// validateRequiresExtensionsRegistered checks that every plugin named in
// Requires has at least one Extension registered with the framework.
func (p *KapiProject) validateRequiresExtensionsRegistered() error {
	for name, constraint := range p.Requires {
		if !HasExtensionGroup(name) {
			return fmt.Errorf("kapi.yaml requires plugin %q (%s) but no matching extension is registered (install with `kapi plugin install %s`)", name, constraint, termtext.ShellArg(name))
		}
	}
	return nil
}

// MissingRequires returns the subset of Requires entries for which no
// Extension group is currently registered, in deterministic (sorted)
// order. Higher layers can use this to drive an interactive
// auto-install prompt.
func (p *KapiProject) MissingRequires() []MissingRequirement {
	var missing []MissingRequirement
	for name, constraint := range p.Requires {
		if !HasExtensionGroup(name) {
			missing = append(missing, MissingRequirement{
				Plugin:     name,
				Constraint: constraint,
			})
		}
	}
	// Deterministic order so the prompt UI is stable.
	sortMissingRequires(missing)
	return missing
}

// ValidateRequires re-runs the requires-extension check on its own.
// Useful after LoadWithOptions(SkipRequiresCheck: true) and any
// remediation (e.g. auto-installing the missing plugin) has been
// performed.
func (p *KapiProject) ValidateRequires() error {
	if err := p.validateRequiresSyntax(); err != nil {
		return err
	}
	return p.validateRequiresExtensionsRegistered()
}

// MissingRequirement names one declared dependency for which no
// matching extension group is currently registered.
type MissingRequirement struct {
	// Plugin is the plugin name as it appears in requires:.
	Plugin string
	// Constraint is the version constraint declared in requires:.
	Constraint string
}

// GetFlow returns the StepsSpec for a named flow, or nil if not found.
func (p *KapiProject) Flow(name string) *flow.StepsSpec {
	if p.Flows == nil {
		return nil
	}
	return p.Flows[name]
}

// FlowNames returns the names of all flows defined in the project.
func (p *KapiProject) FlowNames() []string {
	names := make([]string, 0, len(p.Flows))
	for name := range p.Flows {
		names = append(names, name)
	}
	return names
}

// IteratedItem pairs a ContentItem with the parent collection it came
// from, so callers can resolve fall-through fields (source/target language,
// collection name) without duplicating logic.
type IteratedItem struct {
	Collection *Collection
	Item       ContentItem
}

// IterateContent yields every ContentItem in the project with its collection's
// base folded in, walking both bare entries and named collections. The
// Collection pointer is non-nil so callers can read its Name.
func (p *KapiProject) IterateContent() []IteratedItem {
	var out []IteratedItem
	for i := range p.Collections {
		coll := &p.Collections[i]
		for _, item := range coll.EffectiveItems() {
			out = append(out, IteratedItem{Collection: coll, Item: item})
		}
	}
	return out
}

// SetExtra encodes value as a YAML node and stores it under key in the
// project's Extras map. Used by platform layers to persist
// their typed extensions through Save.
func (p *KapiProject) SetExtra(key string, value any) error {
	if p.Extras == nil {
		p.Extras = map[string]yaml.Node{}
	}
	var node yaml.Node
	if err := node.Encode(value); err != nil {
		return fmt.Errorf("encode extra %q: %w", key, err)
	}
	p.Extras[key] = node
	return nil
}

// GetExtra decodes the value stored under key in Extras into target. Returns
// (false, nil) if the key is not present, (true, nil) on success.
func (p *KapiProject) GetExtra(key string, target any) (bool, error) {
	node, ok := p.Extras[key]
	if !ok {
		return false, nil
	}
	if err := node.Decode(target); err != nil {
		return true, fmt.Errorf("decode extra %q: %w", key, err)
	}
	return true, nil
}

// DeleteExtra removes a key from Extras. No-op if the key is absent.
func (p *KapiProject) DeleteExtra(key string) {
	delete(p.Extras, key)
}

// The review priorities a collection takes. Empty is PriorityNormal.
const (
	PriorityHigh   = "high"
	PriorityNormal = "normal"
	PriorityLow    = "low"
)

// ValidPriority reports whether s is a priority a recipe may write: empty,
// high, normal or low.
func ValidPriority(s string) bool {
	switch s {
	case "", PriorityHigh, PriorityNormal, PriorityLow:
		return true
	}
	return false
}

// PriorityOf is the review priority of a collection: its own, else
// defaults.priority, else normal.
func (p *KapiProject) PriorityOf(c *Collection) string {
	if c != nil && c.Priority != "" {
		return c.Priority
	}
	if p != nil && p.Defaults.Priority != "" {
		return p.Defaults.Priority
	}
	return PriorityNormal
}
