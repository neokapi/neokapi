---
sidebar_position: 1
title: The kapi.yaml Project Manifest
description: The KapiProject YAML schema, the Collection, ContentItem, Profile and Defaults struct layouts, how extension extras are decoded, and how the kapi.yaml is loaded, validated, and saved.
architecture:
  - ../../architecture/context/project-model.md
  - ../../architecture/context/coordinates-and-governance.md
keywords: [project manifest, kapi.yaml, KapiProject, YAML schema, Collection, ContentItem, Defaults, Profile, coordinates, project model, implementation note]
---

# The kapi.yaml Project Manifest

Implements [the project model](../../architecture/context/project-model.md) and [Coordinates and governance](../../architecture/context/coordinates-and-governance.md).

This note describes how kapi parses, validates and saves the project manifest, `kapi.yaml`. The [project manifest reference](/reference/project-manifest) lists every key with its type.

## Schema {#schema}

`kapi.yaml` is a YAML document parsed by `core/project.KapiProject`:

```go
type KapiProject struct {
    Version     string                     `yaml:"version"`
    ID          string                     `yaml:"id,omitempty"`       // the stable identity; see Project identity
    Name        string                     `yaml:"name,omitempty"`     // the label; free to change
    Plugins     map[string]PluginSpec      `yaml:"plugins,omitempty"`  // name → spec (scalar = version short form)
    Defaults    Defaults                   `yaml:"defaults,omitempty"` // project-wide defaults (locales are set here)
    Collections []Collection               `yaml:"collections,omitempty"`
    Preset      string                     `yaml:"preset,omitempty"`
    Flows       map[string]*flow.StepsSpec `yaml:"flows,omitempty"`
    FlowsDir    string                     `yaml:"flows_dir,omitempty"` // one YAML file per flow, relative to kapi.yaml
    Profiles    map[string]Profile         `yaml:"profiles,omitempty"` // profile name → governance (see The context space)
    Places      map[string]place.Place     `yaml:"places,omitempty"`   // place id → a place the project declares (core/place)
    Axes        map[string]axis.Spec       `yaml:"axes,omitempty"`     // axis name → how a declared axis compares values

    // Convergence gates (see the reference page, "Ship gates").
    ShipGate      gate.Gate            `yaml:"ship_gate,omitempty"`
    ShipGates     []ShipGateRule       `yaml:"ship_gates,omitempty"`
    Gates         map[string]gate.Gate `yaml:"gates,omitempty"`
    EstablishedGate  gate.Gate         `yaml:"established_gate,omitempty"`
    EstablishedGates []ShipGateRule    `yaml:"established_gates,omitempty"`
    SourceGate    gate.Gate            `yaml:"source_gate,omitempty"`

    Requires    RequiresMap                `yaml:"requires,omitempty"` // plugin name → semver constraint
    Context     *ContextBackend            `yaml:"context,omitempty"`  // where the context is shared: local or server
    Extras      map[string]yaml.Node       `yaml:",inline"`            // unknown keys (extensions)
}

// Defaults holds project-wide processing defaults, including locales.
type Defaults struct {
    SourceLanguage  model.LocaleID            `yaml:"source_language,omitempty"`
    TargetLanguages []model.LocaleID          `yaml:"target_languages,omitempty"`
    Flow            string                    `yaml:"flow,omitempty"`         // the flow `kapi up` runs
    Materialize     string                    `yaml:"materialize,omitempty"`  // "manual" (default) or "on-converge"
    Jobs            int                       `yaml:"jobs,omitempty"`         // target languages converged concurrently
    TranslateAfter  string                    `yaml:"translate_after,omitempty"` // written (default) | established | none
    LocaleFormat    string                    `yaml:"locale_format,omitempty"`
    Concurrency     int                       `yaml:"concurrency,omitempty"`
    ParallelBlocks  int                       `yaml:"parallel_blocks,omitempty"`
    Encoding        string                    `yaml:"encoding,omitempty"`
    Formats         map[string]FormatDefaults `yaml:"formats,omitempty"`
    Engine          string                    `yaml:"engine,omitempty"`       // "native" or a declared plugin, for an extension several engines claim
    Exclude         []string                  `yaml:"exclude,omitempty"`
    Merge           MergeDefaults             `yaml:"merge,omitempty"`
    Memory          MemoryDefaults            `yaml:"memory,omitempty"`
    Segmentation    SegmentationDefaults      `yaml:"segmentation,omitempty"`
    Annotations     AnnotationDefaults        `yaml:"annotations,omitempty"`
    Redaction       *RedactionSpec            `yaml:"redaction,omitempty"`
    Comments        CommentDefaults           `yaml:"comments,omitempty"`     // directives and channel for every declared comment
    Voice           *VoiceBinding             `yaml:"voice,omitempty"`
    Coordinates     map[string]string         `yaml:"coordinates,omitempty"`  // the declared axes of the default point
    Priority        string                    `yaml:"priority,omitempty"`     // review priority: high | normal (default) | low
    Tools           map[string]map[string]any `yaml:"tools,omitempty"`        // per-tool presets
    Locales         map[string]LocaleDefaults `yaml:"locales,omitempty"`      // per-target-language presets
    Extras          map[string]yaml.Node      `yaml:",inline"`
}

// Collection is either a bare entry (path/format/target) or a named collection
// (name + content), and can carry its own source/target languages.
type Collection struct {
    Name            string            `yaml:"name,omitempty"`
    SourceLanguage  model.LocaleID    `yaml:"source_language,omitempty"`
    TargetLanguages []model.LocaleID  `yaml:"target_languages,omitempty"`
    Content         []ContentItem     `yaml:"content,omitempty"`
    Base            string            `yaml:"base,omitempty"`        // the directory this collection is in
    Channel         string            `yaml:"channel,omitempty"`     // `profile/channel` (named collections only)
    Coordinates     map[string]string `yaml:"coordinates,omitempty"` // declared axes; overlays defaults.coordinates per axis
    SourceOnly      bool              `yaml:"source_only,omitempty"` // no target language; read and checked, never written
    Priority        string            `yaml:"priority,omitempty"`    // review priority; defaults.priority otherwise
    Redaction       *RedactionSpec    `yaml:"redaction,omitempty"`   // redaction policy for the collection's files
    // Bare-entry fields (short form):
    Path   string      `yaml:"path,omitempty"`   // doublestar glob for source files
    Format *FormatSpec `yaml:"format,omitempty"` // format ID; auto-detect per file if empty
    Target string      `yaml:"target,omitempty"` // output path template (tokens below)
    Extras map[string]yaml.Node `yaml:",inline"`
}
// ContentItem additionally carries its own `base` (yaml:"base,omitempty"), the
// directory its matched paths are made relative to for target-token expansion,
// its own `channel`, its own `coordinates` (declared axes refining the
// collection's point for the files it matches), a per-item `redaction`, and
// `comments` (ContentComments: `true`, or a mapping carrying `directives`,
// `channel` and `only`). A `surfaces:` block, `defaults.surface`,
// `defaults.constraints`, a profile's `surface:` or `constraints:`, and a
// content item's `constraints:` or `blocks:` are retired keys, rejected at
// load with where the value lives now. Slot facts and block entries live in
// context files beside the content (context-files.md).

// Profile binds governance to one product and declares its channels.
type Profile struct {
    Channels  []Channel     `yaml:"channels,omitempty"`  // a slug, or {id, concept, surface, modality}
    Voice     *VoiceBinding `yaml:"voice,omitempty"`     // same forms as defaults.voice
    TermStore string        `yaml:"termstore,omitempty"` // a terms store, by name
    Concept   string        `yaml:"concept,omitempty"`   // display only; never resolved
    ValidFrom string        `yaml:"valid_from,omitempty"`
    ValidTo   string        `yaml:"valid_to,omitempty"`
}

// The surface profiles and the allowance per language live in the context
// store (surface.write operations); a host attaches them with
// KapiProject.UseContextAssets before resolving.

// Constraint is what one slot's text is held to (core/constraint). A kapi.yaml
// writes Kind, MaxChars and MaxLines on a content item; resolution fills
// Allowance and Profile from the context store and Surface and Modality from
// the channel.
type Constraint struct {
    MaxChars  int                `yaml:"max_chars,omitempty"`
    MaxLines  int                `yaml:"max_lines,omitempty"`
    Allowance map[string]Percent `yaml:"allowance,omitempty"` // nb: 15%, "*": 10%
    Kind      string             `yaml:"kind,omitempty"`      // button, label, heading
    Surface   string             `yaml:"-"`
    Modality  string             `yaml:"-"`
    Profile   *surface.Profile   `yaml:"-"`
}
```

Flow definitions reuse `core/flow.StepsSpec` and `core/flow.FlowStep` (see [flow-steps-format](../engine/flow-steps-format.md)).

## Content model {#content-model}

`Collections` is a list of `Collection` values. Each entry is one of two
shapes, distinguished by `Collection.IsBareEntry()`:

- **Bare entry**: has a `path` and no `content`. The `path`, `format`, and
  `target` fields are promoted onto the collection directly. Use this for a
  single glob with no grouping.
- **Named collection**: has a `name` and a non-empty `content` list of
  `ContentItem`, and may set its own `source_language` / `target_languages`.
  Use this to group related patterns and scope languages per group.

A collection with `source_only: true` has no target language. A run reads it,
checks it, and writes nothing back. A collection without a target is already
source-only. The flag records that this is intentional. `Validate` rejects a
collection that sets the flag and also has a target, in either spelling
(collection or item, `target:` or `target_languages:`).

### Collection location {#where-a-collection-lives}

`Collection.Base` is the directory of the collection. `EffectiveItems` applies
it: it joins every item's `Path`, `Target` and own `Base` onto it
(`JoinBase`). So every downstream consumer receives project-relative paths and
never has to handle a declared base. An absolute path stays unchanged, so the
downstream escape check still receives it. An empty path stays empty.

An item without its own `Base` keeps none. The target tokens then relativize
against the fixed prefix of the joined pattern. As a result, `base:` sets a
*location*, and does not add a second relativization root.

A target, joined onto its base, must be inside the project. kapi rejects a
`kapi.yaml` whose target is absolute or leaves the project with `..` when it loads
`kapi.yaml`. So `kapi status` and every run report it before any work starts.
The error gives the key (`collections[0].target`) and the target. The file
home rejects a target that a symbolic link inside the project points outside
of, when it writes the file. A destination that a person gives with `-o` is
written at that path.

### Context space {#the-context-space}

Content is written for a point in the context space. Two axes are
**structural**: the PRODUCT the content belongs to and the CHANNEL it ships
on. A key under `profiles:` is a product. The channels that the profile lists
are the channels the product ships on. A named collection sets the point of
its content with one `channel:` reference:

```yaml
profiles:
  northsea:
    channels: [cli, docs]
    # no `voice:`; the profile the store holds under "northsea" answers
  acme:
    channels:
      - id: docs
        concept: term:9a1c0f42b7    # display only; never resolved
      - app
    voice:
      profile: acme-app             # a profile in the project's voice store
    termstore: acme-terms           # optional, a store name; the project's own terms otherwise

collections:
  - name: acme-app
    channel: acme/app
  - name: northsea-docs
    channel: northsea/docs                     # both declare `docs`, so qualify it
```

The map key under `profiles:` is the profile's name. It is the product-axis
value of the profile's collections. If the profile binds no `voice:` of its
own, kapi looks up a profile with this name in the project's voice store. A
profile that binds neither a voice nor a vocabulary is still a profile, and the
project defaults govern it.

Profile names and channels are **slugs** (`^[a-z0-9][a-z0-9-]*$`). They are
stable machine identifiers, never translated, and compared byte for byte. A
profile and a channel may each have a concept for display, but resolution never
reads it. Concepts are renamed and deprecated as the vocabulary changes.
Governance that changed whenever someone edited a term would be unreliable.

**Resolution uses declarations only.** `KapiProject.ResolveChannel` reads one
`channel:` reference, always in the qualified form `profile/channel`. A bare
channel name is an error, and the message gives the qualified form or forms.
The result is a `ChannelRef{Profile, Channel}`. Its zero value is the
project's default point.

After kapi selects a profile, the collection's channel selects the override
*inside* that profile's voice (`profile.VoiceProfile.Channels`,
[Voice profiles](/contribute/architecture/context/voice-profiles)). So you write
a landing-page register once, next to the voice it varies, and you do not copy
it into a voice file for each product-and-channel pair. A channel without an
override in the profile is not an error. The base voice applies, which is
correct for a voice that reads the same everywhere.

A voice profile's own `constraints:` list (statements about wording, with
scopes and exceptions) belongs to the voice and not to `kapi.yaml`. See
[Voice profiles](/contribute/architecture/context/voice-profiles). The surface
profiles and slot limits that [Coordinates and governance](../../architecture/context/coordinates-and-governance.md) binds at points are a separate kind of
governance ([Surface profiles](/contribute/architecture/context/surface-profiles)).

The other axes are **declared**. `defaults.coordinates` sets the project's
values on these axes. A collection's own `coordinates:` overlays the defaults
per axis. A content item's `coordinates:` overlays the collection's values for
the files that the item matches. Every caller computes a point's coordinates
with `KapiProject.CoordinatesAt(pt, rc)`. It merges four layers in order with
`project.MergeCoordinates`: the defaults, the axes derived from the governance
resolved at the point, the collection's coordinates, and the coordinates of
the item that claims the file. For each axis, the most specific layer wins. An
empty value leaves the value of the broader layer in place.
`project.DeclarableAxis` rejects `product` and `channel` under `coordinates:`,
because they are derived from `channel:`. `project.BrandAxis` (`brand`) and
`project.ModeAxis` (`mode`, with the Diátaxis values `tutorial`, `how-to`,
`reference`, `explanation` as conventions) are the two declared axes that the
framework defines. Any other name is valid ([Coordinates and governance](/contribute/architecture/context/coordinates-and-governance)).

A declared axis is an open category unless the top-level `axes:` block types
it. `KapiProject.Axes` maps an axis name to an `axis.Spec` (`core/axis`):

```go
type Spec struct {
    Kind   axis.Kind         `yaml:"kind,omitempty"`   // category (default) | geo | range | ordered
    Label  string            `yaml:"label,omitempty"`
    Values []string          `yaml:"values,omitempty"` // closes a category axis; orders an ordered one; refused on geo and range
    Labels map[string]string `yaml:"labels,omitempty"` // display labels per value; refused on geo
    Unit   string            `yaml:"unit,omitempty"`   // range: what the numbers count
}
```

An unknown key under an axis fails the load, and the error gives the key. So a
misspelt key cannot leave an axis untyped.

A geo axis contains place ids. `KapiProject.Places` declares the project's own
places next to the built-in ones (`core/place`,
[Places](/contribute/architecture/context/places)):

```go
type Place struct {
    Name     string            `yaml:"name,omitempty"`     // display name; defaults to the id
    Names    map[string]string `yaml:"names,omitempty"`    // display names per BCP 47 locale
    Type     place.Type        `yaml:"type,omitempty"`     // subdivision | territory | metro | locality | district | neighbourhood | postal-area | area
    Within   []string          `yaml:"within,omitempty"`   // one id or a list
    Of       []string          `yaml:"of,omitempty"`       // one id or a list
    Refs     []string          `yaml:"refs,omitempty"`     // wikidata:Q585, geonames:3143244, nuts:NO081, osm:relation/406091, wof:101752073
    Centroid *place.LatLon     `yaml:"centroid,omitempty"` // [lat, lon]
    Shape    string            `yaml:"shape,omitempty"`    // project-relative GeoJSON file, for drawing
}
```

The map key is the place's id. An unknown key under a place fails the load.
An empty `type` is `territory` for a place with `of:` and `area` for one with
`within:`.

`KapiProject.Gazetteer()` returns the built-in places plus the declared ones.
The gazetteer is built when `kapi.yaml` is validated. `KapiProject.AxisSpace()`
returns `axis.NewSpace(p.Axes, p.Gazetteer())` and is nil-safe. Every scope
match calls `Space.Contains(axis, outer, inner)`. So a rule scoped to
`market: nordics` applies at `market: no`, and a rule scoped to `market: no`
applies at a city that `kapi.yaml` declares within `no-03`.
`KapiProject.DeclaredAxisNames()` lists every declared axis in `kapi.yaml`,
whether `axes:` types it or a coordinate uses it, including an item's
coordinates.

`KapiProject.ResolveGovernance(collection)` resolves a collection name into a
`ResolvedGovernance`. This contains the channel, the voice binding,
`TermStore`, the profile's name, and the `kapi.yaml` key of the voice. It falls back
to the project defaults for an empty or unknown collection name, and for a
collection that binds no channel. `ItemForPath(relPath)` returns the content
item that claims a file: the first item in `kapi.yaml` whose pattern matches
it. `CollectionForPath(relPath)` returns the collection of that item.
`ProjectContext.ResolveContent` applies the same rule when it expands
`kapi.yaml` into files. So a file resolves to one item from either direction. The
name is kept distinct from `profile.ResolveContext`, which is a different
function in a package used together with this one: it is the input to profile
resolution, and not the project manifest's result.

This is the `kapi.yaml` part, and it is an **authoring** part. The host loads the
voice that `kapi.yaml` binds. It passes the voice to
`profile.ResolveProfileFromContext` as `CollectionProfile`, the collection tier
of the framework's single precedence chain
([Voice profiles](/contribute/architecture/context/voice-profiles)). So an
explicit per-call profile still takes precedence over `kapi.yaml`, and a project
governed from a server orders its bindings in the same way. The point's channel
is passed next to it as `CollectionConfig[PropertyChannel]`, and
`ResolveProfile` applies the override.

`ChannelRef.Coordinates()` renders the structural point as the two axes that
are sent on the sync wire: `project.ProductAxis` (`"product"`) with the profile
name, and `project.ChannelAxis` (`"channel"`) with the channel. The default
point renders as nil. For a collection, a push sends the merged point
(structural plus declared axes), its voice binding, and its preview host if the
server extension declares one. So a local run and a remote run resolve the same voice for the
same content.

A profile's `termstore:` is not sent. It refers to a store on this machine, and
a local store has no meaning for a server that manages terminology from a
shared vocabulary. If a `kapi.yaml` binds a terms store per profile
(`KapiProject.BindsTermsByProfile`) and also binds a server, kapi prints a
warning at run time (`host.WarnUnsyncedCoordinates`, called by `kapi run`,
`kapi up` and `RunFlowAllLocales`). The warning states that the binding applies
to local runs only, and the run continues.

One function resolves governance for every surface:
`KapiProject.ResolveGovernanceFor(GovernancePoint{Profile, Collection, Path, Comments, At})`.
It walks the declared bindings from the most specific to the least: a content
item's own `channel:`, then its collection's, then the project default. It
skips any binding whose profile is outside its validity window at `At`. It
records the skip in `ResolvedGovernance.Fallback`, so the caller can report
it. A point with `Comments` set refers to the comments in the file at `Path`.
Its walk starts with two extra rungs: the claiming item's `comments.channel`,
then `defaults.comments.channel`. `ResolveGovernance` and
`ResolveGovernanceForPath` are the as-declared views over the same walk (a zero
`At` applies no window). `ResolveGovernanceAt` is the as-of view.

```go
type GovernancePoint struct {
    Profile    string    // a profile named directly, with no location under it
    Collection string    // a content collection, by name
    Path       string    // a project-relative, slash-separated file path
    Comments   bool      // the point the comments in the file at Path sit at
    NoReader   bool      // no installed format reader parses the file at Path
    At         time.Time // the run's wall clock; the zero value is the as-declared view
}

type ResolvedGovernance struct {
    Channel    string
    Voice      *VoiceBinding       // the matched profile's, else defaults.voice
    TermStore  string              // a standalone terms store bound by the profile
    VoiceField string              // the kapi.yaml key Voice came from, for error messages
    Profile    string              // the profile's own key, a voice-store name
    Validity   *graph.Validity
    // The constraints layered along the point's path, and the keys they came from.
    Constraints      constraint.Constraint
    ConstraintFields []string
    Fallback   *GovernanceFallback // a binding skipped for its window, and what governs instead
}
```

| View | Call | Windows |
| --- | --- | --- |
| As declared | `ResolveGovernance(collection)`; `At` is the zero value | included in the result, not applied |
| As of | `ResolveGovernanceAt(collection, at)`, or `ResolveGovernanceFor` with a non-zero `At` | applied |

`ProfileWindows()` lists the profiles that bound anything. Surfaces use it to
report which governance applies, and until when.

**Which item claims a path.** kapi matches a path against every item in the
order of `kapi.yaml`. Each layer of the file resolves at the first item that claims it
(`fileClaims`). This is the same walk that assigns a file to its collection.
An item claims only a file's comments in two cases: it declares
`comments: {only: true}`, or it declares the comments of a file that no reader
parses (`NoReader`) and sets no format. A point for the file's own content
resolves at the first other item that claims the path (`ContentItemForPath`).
A point for its comments resolves at the first item that claims only the
comments. If the values' item declares the comments and comes first, the point
resolves there instead (`CommentItemForPath`). Consider a file whose comments
an item claims and whose values no item claims. Every block read from such a
file is a comment (`ClaimsOnlyComments`). So the project check, the review of
a source unit, and the places where `context_search` reports a term in use all
resolve those blocks at the comments' point. `kapi context <path>`, and a check
of files given on the command line or through MCP `check_file`, report on the
file's own content.

A run resolves per FILE, and executes once per distinct resolution.
`groupInputsByBinding` (host) partitions the input set through that function.
Each group gets its own bindings and its own tool chain. The chain is built
before kapi reads any content, so the partition enables per-file governance.
Grouping uses the result of resolving each point, and not the point itself. So
two collections governed by one profile share a group. A `kapi.yaml` where nothing
binds a channel produces exactly one group: the single, unsplit run.

The instant is fixed once per run (`App.GovernanceInstant`, shared by every
worker in the run). So a long pass cannot cross a validity boundary midway. The
first fallback per run is printed on stderr as
`governance: profile "x" expired <date>; governing with …`, deduplicated by
`App.NoteGovernance`. `kapi context search` includes the same sentence in its
result notes.

kapi reports every one of these failures at load. A silent fallback would
translate the content in a wrong voice that looks plausible.

- a profile name or channel that is not a slug;
- a channel declared twice by one profile;
- a profile voice binding with no source, or with more than one;
- a malformed concept reference;
- a channel reference to an undeclared profile or channel;
- any bare (unqualified) reference.

Bare entries cannot have a channel at all. Resolution is by collection name,
so a point on an unnamed entry could never be read.

You can write the project manifest's coordinates through a `recipe` operation in
`kapi apply`. `defaults.coordinates.<axis>` (one axis per operation; an empty
value withdraws it) and `collections.<name>.channel` go through
`project.SetField`. It applies the same rejections and preserves the project manifest's
formatting.

`KapiProject.IterateContent` walks both shapes in the same way. It yields each
`ContentItem`, with the base already applied, together with its parent
collection. So callers can resolve fallback fields. Language resolution falls
back from item to collection to project defaults, through
`ContentItem.ResolvedSourceLanguage` and `ResolvedTargetLanguages`.
`Collection.EffectiveItems` wraps a bare entry's promoted fields as a
single-item slice. It keeps the entry's `Extras`, so per-item extension fields
are preserved.

## Defaults-scoped settings {#defaults-scoped-settings}

`Defaults` contains project-wide processing settings that individual content
items can override. In addition to locales and the parallelism and encoding
settings shown above:

- `flow` (string): the flow `kapi up` runs, a built-in name or a key in
  `flows:`. Empty means `kapi run` requires an explicit flow.
- `materialize` (`manual` | `on-converge`): whether the ship gate controls
  the target-language files that the update loop writes. With `manual`, the
  default, each pass writes a translation to its file as it makes it. With
  `on-converge`, or `kapi up --materialize`, a pass drafts outside the files,
  and the run writes a locale's files only when no scope of it is withheld. It
  keeps the drafts of the other locales in the workspace home (`core/workhome`)
  until a delivery writes them.
- `jobs` (int): how many target languages one `kapi up` pass brings up to date
  concurrently; `up --jobs` overrides per run.
- `translate_after` (`written` | `established` | `none`): the source status a
  block must reach before its translations are produced. `written` is the
  default when the key is unset. Any other value fails the load. A `kapi.yaml` with
  `defaults.source_gate` fails to load, and the error points to
  `defaults.translate_after`. The top-level `source_gate` coverage bar is a
  separate key.
- `merge` (`MergeDefaults.ConflictPolicy`): what `kapi merge` does with a
  returned unit whose translation changed in the project after the extraction.
  The change service rejects such a unit as stale, with `if_match` in the
  error. The values are `translator-wins` (default), `existing-wins` and
  `newest-wins`. See
  [Bilingual format interop](/contribute/architecture/multilingual/bilingual-interop).
- `memory` (`MemoryDefaults`) accepts no keys. `kapi extract` pre-fills a
  target from an exact match or a cosmetic edit of an approved source, as every
  automatic fill does. A `kapi.yaml` with the retired `fuzzy_threshold` fails to
  load.
- `segmentation` (`SegmentationDefaults`): opt-in SRX sentence segmentation
  overlay on extract (`source`, optional `srx` rules file).
- `annotations` (`AnnotationDefaults`): which of a block's stand-off
  annotations a writer draws into the document as inline marks. The zero value
  keeps each format's own declaration.
- `redaction` (`*RedactionSpec`): replace sensitive content with protected
  placeholders before processing and restore it afterwards. Overridable per
  `ContentItem.Redaction`.
- `voice` (`*VoiceBinding`): bind a voice profile to the project. `profile`
  selects a profile in the project's voice store, and `pack` selects a
  built-in starter pack. A scalar that is not a path is the short form of
  `profile`. kapi rejects a binding to a file (`profile_file:`, or a scalar
  path) at load, and the error gives the import command that reads the file.
- `wording` (`WordingDefaults`): the settings of the built-in check for things
  described as people. `off` and `fails` are booleans, `people` and `things` are
  lists of single words, and `verbs` maps a verb to the verbs to use instead. Any
  other key, or an entry with a space, fails the load.
- `coordinates` (map): the declared axes of the project's default point (see
  above).
- `tools` (map of tool name to config): project-level tool presets. They apply
  wherever the tool runs in a project flow. A flow step's own config overrides
  them per key.
- `locales` (map of locale to `{tools}`): per-target-language presets. They
  merge on top of `tools`, and below a step's own config.
- No key refers to a context file. kapi rejects `terms_source` and
  `memory_source` at load (`retiredDefaultsKeys`), and the error gives the
  import command that reads the file.
  [`kapi store import`](/reference/commands/store-import) reads a layout's
  `terms.json`, its `memory/` bundles and its voice profiles into the stores.
  If `kapi.yaml` binds no voice under `defaults.voice`, the import binds the
  imported voice there (`project.BindVoice`). This is a text insertion that
  leaves the rest of the file unchanged.

## Project store {#the-project-store}

A project has two databases. The checkout's `work/store.db` is the checkout's
projection of its working tree. It contains the block cache, the overlays that
a flow wrote, and the extraction stamps, all derived from the content files.
The project's context store is in the user's workspace and is shared by every
checkout. It contains the terms, the content memory, the voice profiles and
the decision ledger, and no process can reproduce its rows. The property graph
is in the workspace database, next to the project registry, the operation log,
the widened rules and the agent sessions. See
[the context store and graph](/contribute/architecture/context/context-store-and-graph)
for the stores' structure and their rebuild guarantees, and
[Workspace storage](./workspace-storage.md) for the files and tables.

## Runtime: ProjectContext and the store {#runtime-projectcontext-and-the-store}

These are the interfaces that
[the project model](/contribute/architecture/context/project-model#the-store-interface)
describes.

```go
// core/blockstore
type Store interface {
    Begin(ctx context.Context) (Session, error)
    Capabilities() Capabilities
    Close() error
}

type Session interface {
    Capabilities() Capabilities
    Blocks(filter BlockFilter) iter.Seq2[*Block, error]
    GetBlock(hash string) (*Block, error)
    PutBlock(collection string, b *Block) error
    GetOverlay(kind, blockHash string) (Overlay, error)
    PutOverlay(s Overlay) error
    ListOverlays(kind string) iter.Seq2[Overlay, error]
    Commit() error
    Rollback() error
    Close() error
}

type Capabilities struct {
    RandomAccess, Concurrent, Remote, Writable, Persistent bool
}

// core/tool/session.go
type SessionTool interface {
    Tool
    SessionProcess(ctx context.Context, sess blockstore.Session,
        in <-chan *model.Part, out chan<- *model.Part) error
}

// core/project
type ProjectContext struct {
    Project        *KapiProject
    ProjectDir     string
    SourceLocale   model.LocaleID
    TargetLocales  []model.LocaleID
    AllowedSources []string // "built-in" plus each declared plugin
    Encoding       string
    Concurrency    int
    ParallelBlocks int
    LocaleFormat   string
    FormatDefaults map[string]FormatDefaults
    Engine         string   // defaults.engine
}
```

`ProjectContext.DetectFormat` delegates to
`FormatRegistry.Detect(path, DetectOptions{AllowedSources, PriorityOverrides})`,
with the overrides from `defaults.formats.<format>.priority`.
`ConfigureReader` applies `defaults.formats.<format>.config` to any component
that exposes `Config() format.DataFormatConfig`. `ConfigureWriter` sets the
writer's encoding. Preset selection is resolved separately, through
`resolver.ResolveFormatConfig`, before the reader opens. `AllowedTools()`
filters the tool registry to built-ins and declared plugins.

## Extensions and the server {#extensions-and-the-venue}

The framework does not interpret a plugin's keys. Unknown YAML keys go into
`Extras map[string]yaml.Node` (with `yaml:",inline"`) on `KapiProject`,
`Defaults`, `Collection`, and `ContentItem`. A plugin decodes its own typed
schema from these maps with `GetExtra`, and encodes it again with `SetExtra`.
A round trip of a `kapi.yaml` through the framework alone preserves the keys
exactly.

A `kapi.yaml` with no such extension is a pure local project. The kapi CLI accepts
unknown blocks and ignores them. The plugin that owns a block decodes it from
`Extras`.

A key that nothing uses gives a warning. `KapiProject.KeyWarnings` reports an
unknown key that is one edit away from a known field of the same struct, together
with that field. So a typo such as `source:` for `source_language:` cannot silently
load as a monolingual project. A key in the wrong place gives a warning with the right one:
a field of another place, such as `target_languages:` at the top level, a tool
outside `defaults.tools`, and a setting of a tool (`project.ToolPlaces`, which the
host sets). A key that an extension has registered gives none, and neither does a key
that starts with `x-`.

The host adds the warnings that need its tools and plugins (`project.HostWarnings`).
It compares each tool preset with the schema of the tool and with
`ComponentSchema.Unlisted`, the settings that a tool reads and its schema leaves out.
It reports each setting that a format no longer has (`format.RemovedParameterLister`).
It also reports the other unknown keys (`KapiProject.UnusedKeys`), but only while
each plugin under `plugins:` is installed in the version that the project needs.

`requires:` (a map of plugin name to semver constraint) controls loading. A
`kapi.yaml` with `requires: { myplugin: "^1.0" }` fails to load
in a binary that has not registered the `myplugin` extension.

One of those keys may bind the project to a **remote server**. This is a server
that stores the content memory, runs the loop on organisation keys, and has a
review queue. The framework reads exactly two fields of it, `url:` and
`converge:`. To find the server binding, it queries the registry for the extension that
*is* the server binding, and does not look for a key by name. An `Extension` registered
with `Venue: true` takes that role. A plugin manifest declares it as
`"venue": true` on a schema extension.

- `KapiProject.Venue()` returns the `VenueBinding{Key, URL, Converge}` of the
  first registered server extension in `kapi.yaml`.
- `VenueKey()` returns the registered server key without a `kapi.yaml`. So a message
  about a missing block can still give the block to add.
- `IsVenueKey(name)` tests one key.

The native CLI registers the `server:` key from a discovered plugin
manifest. The desktop and the server plugin import `host/venue/schema`,
which also registers the typed decoder for `preview` at collection scope.
`pluginhost.RegisterSchemaExtensions` keeps a decoder that the same group
already registered. Without any registration, `KapiProject.Venue()`
reports no remote server for that key.

Context sync uses a separate lookup. `project.RecipeVenue` reads
`server.url` and `server.stream` directly from `kapi.yaml`. The project URL
identifies the shared context across all streams. This lookup works
independently of plugin discovery. See
[backend resolution](workspace-storage.md#sharing-through-a-remote).

## Validation Rules {#validation-rules}

- `version` is required, and must be `"v1"`. A top-level key that `kapi.yaml`
  schema does not define (`content:`, `coordinates:`) is rejected by name. The
  error points to the key for that purpose. The key is not captured as an
  unknown extension.
- A rule under `ship_gates` or `established_gates` has the keys `when` and
  `gate`, and its `when:` has the keys `locales` and `collections`
  (`ShipGateRule.UnmarshalYAML`). Any other key is an error with the line, the
  key and the keys there are, also where an alias or a merge key brings it in.
- A gate key under `defaults:` and `translate_after` at the top level are errors
  that give the right place for the key.
- `places` builds the project's gazetteer (`place.New`). Each id is a slug
  that no built-in place uses. Each place sets exactly one of `within:` and
  `of:`, and every id listed there is a place. The `within:` and `of:` links
  contain no cycle. `type` is a declarable type, and `names` are keyed by
  locale. Each entry in `refs` is `scheme:value`, with a known scheme and a
  value in that scheme's format. `centroid` is a valid latitude and longitude.
  `shape` is a `.geojson` or `.json` path relative to `kapi.yaml`, stays inside
  the project, and points to an existing file. Each error gives the key:
  `places.oslo.within: "no-3" is not a place. Did you mean no-31
  (Østfold, Norway), ...`.
- `axes` keys are slugs other than `product` and `channel`, each with a known
  kind. An ordered axis declares its values, and `labels` keys are declared
  values. A geo axis takes neither `values` nor `labels`
  (`axis.Space.Check`).
- `id` is optional. When set, `ValidateID` requires `prj_` followed by 20 to 64
  characters from `a-z2-7`. `NewID` creates ids in this form (128 random bits
  as lowercase RFC 4648 base32, 26 characters).
- For each `collections[]` entry:
  - Bare entry: `path` is required and `content` must be empty.
  - Named collection: `path` must be empty (use `content`) and `content` must be
    non-empty; each item requires a non-empty `path`.
  - `channel` requires a `name`, and must resolve against the declared profiles
    as qualified `profile/channel`.
  - `source_only: true` is rejected when the collection or any item also
    has a `target` or `target_languages`.
  - `coordinates` may not contain `product` or `channel`.
  - Each value under `coordinates`, `defaults.coordinates` and an item's
    `coordinates` must be valid for its axis as `axes:` types it
    (`axis.Space.Validate`). On a closed axis it is a declared value, on a geo
    axis a place in the project's gazetteer, and on a range axis an interval.
    The error gives the key, such as `collections[4]: collection "Oslo youth campaign":
    content[0]: coordinates.market`. An item's `coordinates` may not contain
    `product` or `channel` either.
  - An item's `comments` is `true`, `false`, or a mapping whose keys are
    `directives`, `channel` and `only`. Each directive, there and under `defaults.comments.directives`,
    is a marker that is not empty, does not start with whitespace, contains no
    line break and is declared once. An item's list may not repeat a marker
    from the defaults. The error gives the key, such as
    `collections[0].content[1].comments.directives[0]`.
  - An item's `comments.channel` and `defaults.comments.channel` resolve at load
    as a collection's `channel` does, and the error gives the key.
  - An item that sets `comments.only` may not also have a `target`,
    `target_languages`, a `redaction`, or a `format.config` or `format.preset`
    (`ContentItem.validateCommentsOnly`). The error gives the item, such as
    `collections[1].content[0]: comments.only is set, so the item cannot have a
    target`.
- Every `profiles:` key is a slug, and so is every channel it declares; a channel
  is declared at most once per profile. A profile's `voice` is shape-checked
  exactly like `defaults.voice` (one of `profile` or `pack`, and no file), a
  `termstore` is a store name rather than a path, a `concept` on the profile or
  on a channel must be
  whitespace-free, and `valid_from`/`valid_to` must parse as a date or an
  RFC3339 instant.
- `defaults.merge.conflict_policy`, `defaults.redaction.detectors` (and the `detectors` of a collection's or an
  item's `redaction:`), `defaults.materialize` and `defaults.voice` are each
  shape-checked. `defaults.translate_after` must be `written`, `established`
  or `none`. The runner applies `written` when it is unset.
- Each flow must have at least one step
- Each step must have a non-empty `tool` field (unless it uses `parallel`)
- A step with a renamed tool id (`source-gate`) fails with the id that
  replaced it (`translate-after`)
- Steps with `parallel` can omit `tool` (the parallel branches provide tools)
- Each `requires:` entry must have a non-empty plugin name and a well-formed
  semver constraint (`^1.0`, `>=1.4.0`, `1.4.0`, `~1.4.2`, or `*`). Unless
  `SkipRequiresCheck` is set, every named plugin must have a registered
  extension group, else loading fails with an install hint.
- Extras at each scope are validated against any registered extension schema.

Note: `name` is optional (`yaml:"name,omitempty"`). `KapiProject.Identity()`
reads `id` first, and falls back to `name`. Every project-scoped key is derived
from this value, starting with the context graph's scope (`host.ProjectScope`).
`project.SetField(proj, "id", …)` is the only writer. It rejects an empty
value, and does not replace an existing id in `kapi.yaml`. So an applied change
set cannot change a project's key.

## File Paths {#file-paths}

- Content patterns are expanded via `core/project.ExpandGlob`, backed by
  `github.com/bmatcuk/doublestar/v4`; recursive `**` directory matching is
  supported (e.g. `src/**/*.json`). `ExpandGlob` filters out any match that
  matches one of the `defaults.exclude` glob patterns (matched with
  `doublestar.Match`). A lookup that starts from a path applies the same
  patterns: `KapiProject.ItemForPath` claims no excluded path. So an excluded
  file given by path is at the project's default point
- Content resolution also skips a file that matches the project's ignore
  rules: `.kapiignore`, `KAPI_IGNORE` and the default rules (`core/ignore`). A
  `KapiProject` has no project directory. So the hosts apply those rules where
  they convert a given path into a point (`host.ProjectIgnores`). An ignored
  file given by path is at the project's default point and in no collection,
  for `kapi check`, `kapi context`, a run's bindings and the desktop context
  panes
- Patterns are resolved relative to the project root (the project manifest's parent
  directory)
- `target` is expanded per source file and target language by
  `core/project.ResolveTargetPath(itemPath, base, target, source, lang)`:
  - `base` here is the item's own base, the directory the source path is made
    relative to, after the collection's `base` has been folded in. When empty it
    defaults to `GlobFixedPrefix(path)`, the literal prefix of the glob before
    the first `*`/`?`/`[`/`{` (so `input/docs/*.md` mirrors just filenames while
    `input/**/*.md`, or an explicit `base`, mirrors the subtree).
  - Tokens: `{lang}`, `{relpath}` (rel path with extension), `{path}` (rel path
    without extension), `{dir}`, `{filename}`, `{name}` (alias `{basename}`),
    `{ext}`; a bare `*` is shorthand for `{name}`. `{lang}` is handled by
    `ResolvePathPattern`; the rest by `ExpandTemplate`.
  - **Directory-mirror form:** when the target (after `{lang}` expansion) ends
    with `/`, is empty, or its final segment has no extension and no
    wildcard/token, it denotes a directory: the source's `{relpath}` (under
    `base`) is appended. So `target: output/{lang}` mirrors the source tree under
    each per-language root with no token and no doubled extension. See
    `isDirectoryTarget` in `core/project/path.go`.

## Credential Resolution {#credential-resolution}

`kapi.yaml` references AI providers by type (e.g., `provider: anthropic`), not by key. API keys are resolved at runtime:

1. OS keychain through `host/credentials.Store` (non-secret config at
   `providers.json` under the user config directory: `~/.config/kapi` on Linux,
   `~/Library/Application Support/kapi` on macOS; `kapi config path` prints the
   resolved location. Keys are under the keychain service `"kapi"`)
2. Environment variables (`ANTHROPIC_API_KEY`, `OPENAI_API_KEY`) or the
   `--api-key` flag
3. The `--provider` and `--model` CLI flags override the project manifest's tool
   presets and the configured default for every step that does not set its
   own value. A step's own `config:` takes precedence over a flag. See
   [Model and translation providers](../../architecture/engine/model-providers.md#default-provider-resolution)
   for the full order.

## CLI Integration {#cli-integration}

```bash
# One-shot (no project)
kapi translate -i file.json --target-lang fr

# With a kapi.yaml: run a built-in flow with project defaults
kapi run translate-qa -p kapi.yaml --target-lang de

# Or run a flow defined in the project manifest's flows: map (here named "translate")
kapi run translate -p kapi.yaml
```

Built-in flows are registered in `host/flowdef.BuiltInFlows`; the
[`kapi run` reference](/reference/commands/run) lists them. A project manifest's `flows:`
map adds flows, and a `kapi.yaml` flow runs in place of a built-in flow of the same
name. The porcelain verbs (`kapi translate`, `kapi pseudo-translate`) always run
the built-in they are named for.

With `-p`:

- The flow name is looked up in the project's `flows` map first, then as
  `<flows_dir>/<name>.yaml` when `kapi.yaml` sets a `flows_dir`
  (`core/project.LoadDirFlow`), then among the built-in flows
  (`host.ResolveProjectFlow`, which `kapi up` resolves `defaults.flow` through
  as well)
- `defaults.source_language` and `defaults.target_languages[0]` provide
  defaults (CLI flags override)
- For single-file flows, `--input` selects the file. The project's
  `collections` describe which files `kapi extract` / `kapi merge` operate on
  across the project

## Desktop Integration {#desktop-integration}

Kapi Desktop at `apps/kapi-desktop/`:

- Opens a project by its folder (which contains `kapi.yaml`): File > Open, drag-and-drop
- Edits flows inline (steps editor)
- Resolves content patterns against the filesystem via `App.MatchContent(tabID)`,
  using the same `core/project` glob expansion the CLI relies on for `extract` /
  `merge`; pattern resolution is shared framework code that every surface uses
- Lists recent folders from the workspace registry through
  `App.ListWorkspaceProjects` (`apps/kapi-desktop/backend/workspacehome.go`)
- Stores preferences and the tabs to reopen in `settings.json`. Set
  `KAPI_DESKTOP_CONFIG_DIR` to override the default folder,
  `~/.config/kapi-desktop` on Linux or
  `~/Library/Application Support/kapi-desktop` on macOS.

At startup, `settingsStore.load` (`apps/kapi-desktop/backend/settings.go`)
keeps defaults for fields an older file omits. If the JSON is malformed or
a field has an incompatible type, it keeps all defaults. Loading leaves
the file untouched until the next save.

## Code map {#code-map}

This section shows where the concepts from the context architecture documents
are in the code.

### Project model {#the-project-model}

For [the project model](../../architecture/context/project-model.md):

| Concept | Code |
| --- | --- |
| `kapi.yaml` and its validation | `core/project.KapiProject`, `KapiProject.Validate()` |
| Discovery by upward walk | `core/project.ResolveLayout` |
| Collections proposed by `kapi init` | `host.ProposeCollections` |
| Shared reader filters setting | `core/projectdb.SettingSavedFilters` |
| The single locked save | `project.Edit`, `project.SetField` (through `core/yamledit`); a stale read returns `project.ErrRecipeChanged` |
| Minting an id | `core/project.NewID`, from `crypto/rand` |
| The identity everything is keyed on | `KapiProject.Identity()`, the workspace's `ProjectKey`, the scope tuple `host.ProjectScope`; a `kapi.yaml` with neither id nor name is keyed by `workspace.KeyForCheckout` |
| Adopting a server's key | `host.App.AdoptProjectID`; a rejected adoption returns `host.IdentityConflictError` |
| Target path expansion | `core/project.ResolveTargetPath` |
| Unknown-key capture | the inline `Extras` map on `KapiProject`, `Defaults`, `Collection` and `ContentItem` |
| Extension schemas | `coreproj.RegisterExtensionGroup`, called at `init()`; a near-miss key is reported by `KapiProject.KeyWarnings` |
| The server extension | registered with `Venue: true`; the framework reads it through `KapiProject.Venue()` |
| Sync wire and client | `core/venue`, `host/venue` |
| Project settings on a push | `core/venue.ProjectSettings`; a rejected setting returns a `venue.SettingRefusal` |
| The store interface | `Store`, `Session` and `Capabilities` in `core/blockstore`; one block at a time is `GetBlock` |
| Random access for a tool | `SessionTool` (`core/tool/session.go`) |
| Runtime resolution | `ProjectContext` in `core/project`, with `ProjectContext.DetectFormat` and `ProjectContext.ResolveContent` |

### Coordinates and governance {#coordinates-and-governance}

For [Coordinates and governance](../../architecture/context/coordinates-and-governance.md):

| Concept | Code |
| --- | --- |
| The one resolver | `KapiProject.ResolveGovernanceFor(GovernancePoint)`; `ResolveGovernance` (as declared, zero `At`) and `ResolveGovernanceAt` (as of an instant) |
| The resolved result | `ResolvedGovernance`, its `Constraints`, and `Ref()` rendering it as a point |
| A window boundary crossed | `GovernanceFallback` |
| Axis names | `project.ProductAxis`, `project.ChannelAxis` (structural), `project.BrandAxis`, `project.ModeAxis` (declared); `project.DeclarableAxis` rejects the structural ones in an edit |
| The axis space | `core/axis` (`axis.Space`, built by `KapiProject.AxisSpace()`), with `Space.Overlaps`, `Space.Check` and `Space.Validate` |
| Scope-to-point containment | `contextop.Scope.CoversIn`, `terms.AtPointIn` |
| Layered coordinates | `KapiProject.CoordinatesAt(pt, rc)` over `project.MergeCoordinates` |
| Slot constraints | `core/constraint.Constraint`; `constraint.FromBlock` reads `DisplayHint.MaxLength`, `maxwidth` and `DisplayHint.ContentType`; `Constraint.Over` layers, `Slot.Over` layers a context file's facts, `constraint.Resolve` joins the block's facts, `constraint.Strictest` combines several points |
| Context files | `core/project.ContextFile`, read by `KapiProject.LoadContextFiles` into `KapiProject.ContextFiles` (contextfile.go) |
| Surface profiles and allowance on `kapi.yaml` | `KapiProject.UseContextAssets` |
| Length checks and review counts | `check.LengthLimits`, `review.Length` |
| Surfaces folded from the log | `projector.SurfacesAsOf` |
| Validity windows | `graph.Validity` |
| Place validation | `place.New` |

## Example Files {#example-files}

### Minimal {#minimal}

```yaml
version: v1
name: Quick Translate
```

### Full {#full}

```yaml
version: v1
name: Acme App

defaults:
  source_language: en
  target_languages: [fr, de, ja]
  concurrency: 4
  parallel_blocks: 3
  encoding: utf-8
  exclude:
    - "**/*.generated.json"
  merge:
    conflict_policy: translator-wins
  segmentation:
    source: true
  coordinates:
    brand: acme
    market: world
  voice:
    profile: acme-docs

places:
  dach:
    name: DACH
    of: [de, at, ch]

axes:
  market:
    kind: geo
    label: Market

profiles:
  acme:
    channels: [app, marketing]
    voice:
      profile: acme-app

collections:
  # Bare entry: single glob, languages inherited from defaults.
  # Directory-mirror target: src/i18n/en/app.json → src/i18n/{lang}/app.json.
  - path: "src/i18n/en/*.json"
    target: "src/i18n/{lang}"

  # Named collection: groups patterns, scopes languages, binds a channel, and
  # names the directory it is in. Paths and targets below are relative to it:
  # marketing/en/docs/api.md → marketing/fr/docs/api.md.
  - name: Marketing
    channel: acme/marketing
    coordinates:
      mode: how-to
    target_languages: [fr, de]
    base: marketing
    content:
      - path: "en/docs/dach/**/*.md"
        target: "{lang}/docs/dach"
        coordinates:
          market: dach              # an item refines the collection's point
      - path: "en/docs/**/*.md"
        target: "{lang}/docs"
      - path: "en/site/**/*.html"
        target: "{lang}/site"

  # Source-only: read and checked, never translated.
  - name: packaging
    channel: acme/app
    source_only: true
    content:
      - path: "packaging/nfpm.yaml"

preset: nextjs
requires:
  okapi-bridge: ">=1.47.0"

flows:
  translate:
    steps:
      - tool: translate
        config:
          provider: anthropic

  full-pipeline:
    steps:
      - tool: recycle
      - tool: translate
        config:
          provider: anthropic
      - tool: qa

  pseudo:
    steps:
      - tool: pseudo-translate
        config:
          expansion_percent: 30
```
