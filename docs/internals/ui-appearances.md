# UI appearances and slot facts

A proposed architecture decision and data model for #4244. It revises
[Render locations as a block signal](render-locations.md): it replaces that
note's decision 1 (the property and its encoding), answers its deferred
decision 3 (where the map is kept), and narrows what a recipe may say about a
slot. Nothing here is built. The web collector from #4871 is the starting
point. The open decisions are listed at the end, each with a recommendation.

## Summary

Each layer of the system makes one kind of statement about a block:

| Layer | States | Example |
| --- | --- | --- |
| Reader or collector | **Facts**: what the text is and where it appears | the component is `CardTitle`; it appears on `$workspace/settings/billing` |
| Recipe (`kapi.yaml`) | **Meaning**: which kind and coordinates a fact implies | a navigation region holds labels; the billing screen is product area `billing` |
| Context store | **Numbers**: how much a kind fits on a surface, per language | on `web-desktop` a label fits 24 characters; Norwegian gets 15% more |
| The slot | **Exact limits**, when the slot has one | an Android `maxLength`, a Figma text box, a limit declared on a component |

A place where text appears in the product's interface is an **appearance**: a
screen and, when known, a region of it, with the source that observed it. The
design source (a Figma frame) and the running app (an end-to-end run) record
the same fact. Appearances observed from a running app are state, kept with
other state, and accumulate across runs.

## Context

### What exists

- A reader records facts on a block as string properties
  (`model.Block.Properties`, `map[string]string`). A recipe selector
  (`project.BlockSelector`) matches them with globs under `signals:`.
- The Figma connector records `figma.frame`: the frames around a text,
  outermost first, joined by `/` (`Settings/Save button`).
- #4871 added `render.location`. A Playwright run against a review build
  records each string's route pattern and nearest landmark. Extraction writes
  them onto the block (`model.BlockProperties.RenderLocations`), and a reader
  carries them as one property with one place per line. A glob matches when
  any line matches.
- The surface profiles decision keeps numbers out of the recipe: "the recipe
  contains coordinates only", and a channel refers to a surface. Two
  exceptions remain. A content item may set `constraints:` with `kind`,
  `max_chars` and `max_lines` for a format that cannot store a limit, and a
  block selector may set the same three for the blocks it matches.
- `model.DisplayHint` already carries a format's facts about the slot:
  `ContentType` (the kind), `MaxLength` (an exact limit) and `Context` (a
  description of where the block appears).

### Problems

1. **One string holds two facts.** `$workspace/settings/billing/navigation:Breadcrumb`
   joins a route and a landmark, with the landmark's role and name joined by a
   colon. A selector has to know the encoding to match either part.
2. **The name says little.** "Location" reads as a file path or a locale, and
   it does not say that the value is a place in the interface.
3. **Two sources, two shapes.** `figma.frame` and `render.location` record the
   same idea, one from the design and one from the running app, under
   different names and encodings. A selector written for one does not match
   the other.
4. **The property map carries a list as text.** Multi-valued facts are
   newline-joined strings because `Properties` holds only strings.
5. **Numbers in the recipe.** A selector can set `max_chars` for every string
   on a screen. A limit belongs to a slot (a button, a card title), and a
   screen holds many kinds of slot.
6. **One run decides.** If the map is regenerated on each run, a run that
   misses a screen removes its strings' appearances. Their kind, coordinates
   and governing fingerprint change, and change back on the next good run. If
   the map is committed, a generated file goes through code review, which is
   meant for authored source.

## Decision (proposed)

### 1. An appearance is a typed fact on the block

```go
// Appearance is one place a block's text is shown in a product's interface.
type Appearance struct {
	// Screen is the route pattern or design frame path the text is shown
	// on, outermost first: "$workspace/settings/billing".
	Screen string `json:"screen"`
	// Region is the part of the screen around the text, when known.
	Region *Region `json:"region,omitempty"`
	// Source says how the appearance was observed.
	Source AppearanceSource `json:"source"`
	// Surface is the surface profile it was observed on, when the observer
	// knows it ("web-desktop", "ios-phone").
	Surface string `json:"surface,omitempty"`
}

// Region is an accessibility landmark: its role, and its accessible name
// when it has one.
type Region struct {
	Role string `json:"role"`           // "navigation", "main", "dialog"
	Name string `json:"name,omitempty"` // "Breadcrumb", "Invite member"
}

type AppearanceSource string

const (
	SourceDesign   AppearanceSource = "design"   // a design file, such as a Figma frame
	SourceRuntime  AppearanceSource = "runtime"  // a run of the product, such as an end-to-end suite
	SourceDeclared AppearanceSource = "declared" // the source code says so
)
```

`model.Block` carries `Appearances []Appearance`, sorted and without repeats.
KBF carries the same list as `appearances`. It replaces
`BlockProperties.RenderLocations`, and the Figma connector writes
`Appearance{Screen: frame path, Source: design}` in place of `figma.frame`.

### 2. Selectors match facts by name, not by encoding

A selector names the field it matches:

```yaml
blocks:
  - where: {screen: "$workspace/settings/billing*"}
  - where: {region: {role: navigation}}
  - where: {screen: "Settings/*", source: design}
```

A list fact matches when any entry matches; a block with no appearance matches
no `where:` that names one. `signals:` stays for format facts that have no
typed field (`androidxml.product`, `restype`). A block that several selectors
match is held to all of them, strictest first, as today.

### 3. The recipe states meaning, never numbers

A selector may set:

- `kind`: the slot kind, which selects the surface guidance;
- `channels` and `coordinates`: the points the block sits at, such as a
  product area for a screen.

A selector and a content item may no longer set `max_chars` or `max_lines`. A
recipe that does is refused with a message that names where the number goes
instead. This is a deliberate break: the decision keeps the exception today
for formats that cannot store a limit, and section 5 gives those formats a
source.

```yaml
  - name: bowrain-app
    channel: bowrain/app
    content:
      - path: i18n/**/*.kbf.json
        target: i18n-{lang}/{relpath}
        blocks:
          - where: {region: {role: navigation}}
            kind: label
          - where: {screen: "$workspace/settings/billing*"}
            coordinates: {product: billing}
```

### 4. The slot kind comes first from the component

Most kinds are facts of the component, not of the screen: a `Button` is a
button wherever it is shown. The i18n config maps components to kinds once
for a design system, next to the existing `componentMap`:

```json
{
  "slotKinds": {
    "Button": "button",
    "CardTitle": "title",
    "DialogTitle": "heading",
    "TooltipContent": "tooltip",
    "nav[aria-label]": "label"
  }
}
```

The extractor writes the kind as the format's fact (`DisplayHint.ContentType`).
It needs no run of the app. The order of kind sources becomes:

1. the format's fact (the component, an Android attribute, an XLIFF `restype`);
2. a recipe selector, for blocks the format cannot classify;
3. the block's key, when its first segment is a kind the surface declares.

The format's fact comes first because it is the most specific source. A
selector that disagrees with it is reported by `kapi check`, since one of the
two is wrong.

### 5. Numbers live in surface profiles; exact limits live in the slot

- **Guidance** (how much a kind typically fits) stays in the surface profile
  in the context store, with the allowance per language. Unchanged.
- **Exact limits** come only from the slot's own source:
  - a format attribute (Android `maxLength`, XLIFF `maxwidth`);
  - a design source (a Figma text box with fixed width);
  - a declaration in code, for formats with none. For React, a prop the
    extractor reads (`<Trans maxChars={20}>`) or a comment
    (`{/* kapi: max-chars 20 */}`). The extractor writes it as
    `DisplayHint.MaxLength`.
- A limit for a slot whose source cannot carry one is a **decision** in the
  context store: a person records it on the block, it is reviewed like other
  decisions, and the operation log keeps its history.

### 6. Runtime appearances are state, accumulated across runs

Observations of a running product are evidence, recorded by a run rather than
authored. They are kept with other state, not in git:

```go
// AppearanceObservation is one appearance of one block, as runs reported it.
type AppearanceObservation struct {
	Block      string     // the block's hash
	Appearance Appearance // Source is runtime
	SourceText string     // hash of the source text it was observed with
	FirstSeen  time.Time
	LastSeen   time.Time
	LastRun    string     // the run that last reported it
}
```

- **A run adds and refreshes.** Each reported appearance gets a new
  `LastSeen`. A run never removes one.
- **An appearance expires by rule:** when the block's source text changes, or
  when no run has reported it for a set period (proposed: 30 days).
- **Extraction reads the current set** and writes it onto the blocks, as it
  reads the map file today.
- **A change is an event.** A string that gains or loses a screen shows in the
  activity feed and the review model, so a person sees a change of kind or
  coordinates without reading a generated file.

Design and declared appearances are not observations: they come from source
files and are read on every extraction, as other format facts are.

## Consequences

- **Breaks, stated in the release notes:**
  - `render.location` is replaced by `appearances`. Selectors move from
    `signals: {render.location: …}` to `where: {screen: …}`.
  - `figma.frame` is replaced by a design appearance.
  - `max_chars` and `max_lines` are refused in a content item's and a
    selector's `constraints:`.
- **The governing fingerprint** includes the kind and coordinates an
  appearance implies, not the appearance list. A new screen that implies
  nothing new leaves drafts current.
- **Review and coverage** can group by screen: "shown on Billing, in the card
  titles", and how complete each screen is in each language.
- **The mobile collector** reports the Expo Router pathname as `screen` and
  has no region. The model allows that.
- **The local and server stores** both need the observation table, and the
  push carries observations like other state.

## Edits to existing decisions, once accepted

- **Coordinates and governance:** the block layer resolves through typed facts
  (appearances) and `signals:` for other format facts; selectors set kind and
  coordinates only.
- **Surface profiles:** the order of kind sources above; hard limits come
  only from the slot or from a decision in the context store; the recipe
  holds no number at any level.
- **Content model:** `Appearance` and `Region` as block facts, beside
  `DisplayHint`.
- The implementation notes for the stores record the observation table and
  its expiry.

## Decisions

1. **The name.** Recommended: *appearance* (`appearances`, `where: {screen,
   region}`). Alternatives: *screen* alone, or *UI context*. "Location",
   "placement" and "occurrence" are already in use or ambiguous.
2. **One typed fact for design and runtime sources.** Recommended: yes,
   replacing `figma.frame` and `render.location`.
3. **No numbers in the recipe.** Recommended: refuse `max_chars` and
   `max_lines` in `kapi.yaml`; limits come from the slot, a declaration in
   code, or a context store decision.
4. **Kind from the component first.** Recommended: yes, with a `slotKinds`
   map in the i18n config, and the format's fact ahead of a selector.
5. **Runtime appearances as accumulated state.** Recommended: yes, with
   expiry on a source change or after 30 days unseen. This answers the
   deferred committed-or-generated question.

## Done when

- `Appearance` is in the content model and KBF, and the web collector, the
  mobile collector and the Figma connector write it.
- `where:` matches it, and `kapi check` refuses a number in the recipe.
- The bowrain web app's kinds come from `slotKinds`, and a selector places the
  billing screen's blocks at a product area.
- A run that misses a screen leaves its strings' appearances in place.
- The three architecture decisions named above describe the model, and the
  store notes describe the observation table.
