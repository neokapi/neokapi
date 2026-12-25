---
id: places
sidebar_position: 12
title: "Places"
description: "Architecture decision: a geo axis contains place ids from the project's gazetteer: the built-in world, UN M49 regions, ISO 3166-1 countries and ISO 3166-2 subdivisions, and the places a kapi.yaml declares. Each place is declared within places or made of places. Containment and overlap are computed from those declarations only, by the same rules in Go and in TypeScript. A place's shape is used only to draw it on the map."
keywords: [places, gazetteer, geo axis, market, containment, overlap, ISO 3166-2, UN M49, CLDR, Natural Earth, made of, within, kapi context places, architecture decision, neokapi]
---

import { PlaceGraphDiagram } from "@neokapi/docs-shared";

# Places

## Summary {#summary}

A geo axis ([Coordinates and governance](coordinates-and-governance.md#declared-axes-can-be-typed))
contains **place ids** from the project's **gazetteer**. The gazetteer is the
built-in places, which are the world, the UN M49 regions, every ISO 3166-1
country and every ISO 3166-2 subdivision, plus the places `kapi.yaml` declares
under `places:`: a city, a neighbourhood, a metropolitan area, a sales
territory. Each place **sits within** one or more places or **is made of**
places. Containment is computed from these two declarations only. A rule
scoped to Norway applies to content at Oslo because `kapi.yaml` declares Oslo
within the county `no-03`, and the built-in data puts `no-03` within Norway.

One framework package contains the gazetteer and the containment rules over it. `kapi.yaml`
loader, the axis space, the operation log, the terms store, the host and the
atlas all call it. The map in `@neokapi/context-atlas` applies the same rules
to the place graph in the atlas document, and a conformance fixture that the Go
and TypeScript tests both run keeps the two implementations in agreement. A
place's shape is used only for drawing. The map draws built-in places from
Natural Earth outlines, and a declared place from the GeoJSON file set in its `shape:` key.

## Context {#context}

The markets a project writes for often span several administrative levels. A
campaign can run in one city and one of its neighbourhoods. A sales territory
can cover five countries, and a delivery area can cover a metropolitan area
across two counties. A rule recorded for one of these places has to apply to
content written for the places inside it. Two rules whose places overlap have
to be detected as overlapping.

Containment could be computed from geometry, by testing whether one outline
lies inside another. The result would then depend on the boundary data, its
version and simplification, a geometry library, and the presence of the files.
Declared containment gives the same result on every machine, offline, for the
cost of a map lookup. Every change to it appears in the project manifest's diff, where a
reviewer sees it beside the content it affects.

## Decision {#decision}

<PlaceGraphDiagram
  chain={[
    { id: "world", name: "World", type: "world" },
    { id: "europe", name: "Europe", type: "region" },
    { id: "northern-europe", name: "Northern Europe", type: "region" },
    { id: "no", name: "Norway", type: "country" },
    { id: "no-03", name: "Oslo", type: "subdivision" },
    { id: "oslo", name: "Oslo", type: "locality", declared: true },
    { id: "grunerlokka", name: "Grünerløkka", type: "neighbourhood", declared: true },
  ]}
  siblings={{
    no: [
      { id: "se", name: "Sweden", type: "country" },
      { id: "dk", name: "Denmark", type: "country" },
      { id: "fi", name: "Finland", type: "country" },
      { id: "is", name: "Iceland", type: "country" },
    ],
    "no-03": [{ id: "no-32", name: "Akershus", type: "subdivision" }],
  }}
  madeOf={[
    { id: "nordics", name: "Nordics", type: "territory", of: ["no", "se", "dk", "fi", "is"], declared: true },
    { id: "greater-oslo", name: "Greater Oslo", type: "metro", of: ["no-03", "no-32"], declared: true },
  ]}
  caption="The places of the KapiMart sample. Built-in places form a tree under the world; a declared place sits within places or is made of them."
/>

### A place {#a-place}

A place has a slug id, a display name (names per locale for a declared place), a
type, and exactly one of `within:` (the places it sits inside) and `of:` (the
places it is made of). It may also have ids in other gazetteers, a centroid and,
for a declared place, a GeoJSON shape. The type is a named kind (`world`,
`region`, `country`, `subdivision`, `territory`, `metro`, `locality`,
`district`, `neighbourhood`, `postal-area`, `area`) rather than a numbered
level, because administrative levels differ between countries. Matching
compares ids only, so renaming a place changes no content and no rule.

### The built-in gazetteer {#the-built-in-gazetteer}

The built-in gazetteer contains the world, the UN M49 regions, every ISO 3166-1 country
and every ISO 3166-2 subdivision, each within exactly one place, so the
built-in places form a tree. The subdivisions are generated from Unicode CLDR
at a pinned release. An amendments file adds ISO changes that the release does
not record yet. The generated table is committed and embedded, so a release
bump is a reviewed diff of changed ids.

### Declared places {#declared-places}

A `kapi.yaml` adds places under the top-level `places:` key, beside `axes:`:

```yaml
places:
  oslo:
    name: Oslo
    type: locality
    within: no-03                     # one id or a list
    centroid: [59.91, 10.75]
    refs: [wikidata:Q585, geonames:3143244]
  grunerlokka:
    name: Grünerløkka
    type: neighbourhood
    within: oslo
  nordics:
    name: Nordics
    of: [no, se, dk, fi, is]          # type defaults to territory
  greater-oslo:
    name: Greater Oslo
    type: metro
    of: [no-03, no-32]

axes:
  market:
    kind: geo
```

The loader of `kapi.yaml` builds the project's gazetteer on top of the built-in one and
validates every declared place: a slug id no built-in place uses, exactly one
of `within:` and `of:`, every listed id a place, and no cycle. Each error message
includes the `kapi.yaml` key. The result is stored in the project's axis space, so every caller
that interprets a coordinate uses the project's places.

The record, the CLDR pipeline and the full validation list are in [Places and
the gazetteer](../../implementation/context/places-gazetteer.md).

### Containment and overlap {#containment-and-overlap}

`Gazetteer.Contains(outer, inner)` applies these rules to the declarations:

- every non-empty id contains itself, known or not;
- the world contains every known place;
- a place made of places sits within `outer` when every one of its members
  does;
- a place made of places contains `inner` when one of its members contains it,
  or when `inner` is declared within it;
- otherwise `inner` sits within `outer` when one of the places it sits within
  does.

An id that is not in the gazetteer contains only itself and sits within only
itself. A rule recorded at a place that another checkout declares therefore
still applies to content at that same id, and to no other place.

`Gazetteer.Overlaps(a, b)` is true when one place contains the other, when a
member of a place made of places overlaps the other place, or when a declared
place sits within both. The built-in places form a tree, so two built-in
places overlap only when one contains the other. Only a declared place with
several `within:` parents connects two branches. Suggestions at `greater-oslo`
and at `oslo` overlap, and so do suggestions at `nordics` and at `no-03`.
Suggestions at `oslo` and at `bergen` do not.

For a geo axis, the axis space's containment and overlap call these two
functions. Scope coverage of a point
([Context operations](context-operations.md#coverage-reads-the-projects-typed-axes)),
the terms-store match of a concept at a point and the
overlap test between records in the operation log's fold all go through them.

### Place lookup {#looking-a-place-up}

A place's path is one chain from the world down to it, following each place's
first parent. Its ancestors are the places that contain it. Its children are the places
directly below it. Search matches ids and names, ignoring case and accents. A
person or an agent looks up an id with
`kapi context places [query] [--within <id>]`. A coordinate value that is
not a place id fails the load of `kapi.yaml`, and the error lists the nearest spellings.

### Places from locale tags {#a-locale-can-name-a-place}

A locale tag can identify a place. The place is the
subdivision in a `-u-sd-` extension (`nb-NO-u-sd-no03` is `no-03`).
Without that extension, it is the country or M49 region of the region subtag (`fr-CA` is `ca`, `es-419` is
`latin-america-and-the-caribbean`). A tag with neither returns no place. The
atlas derives the `region` axis of every record with a locale from the tag. A
project manifest's `target_languages` may use the `-u-sd-` extension.

### Go and TypeScript implementations {#the-same-rules-in-go-and-typescript}

The map filters and counts in the browser, so `@neokapi/context-atlas`
implements the same containment, overlap, path and children rules. The Go test and the TypeScript test run one shared
containment fixture. A change to the rules updates both implementations and
the fixture in one commit.

### Drawing places {#drawing-a-place}

A place's shape is used only for drawing. The atlas contains the places a map
needs ([Context atlas](../../implementation/context/context-atlas.md#places)).
Built-in places are drawn from Natural Earth outlines at a pinned release. A
declared place is drawn from its `shape:` file. Without one, it is drawn as a circle at its centroid.
Without a centroid, it is listed beside the map. The map flags a declared place whose centroid falls
outside the place it sits within, which usually means its `within:` is wrong.
Drawing has no effect on containment. The outline pipeline is in [Places and
the gazetteer](../../implementation/context/places-gazetteer.md#outlines).

## Consequences {#consequences}

- A project declares its own markets at any grain, from a neighbourhood to a
  sales territory. A rule recorded for a wider place applies in every place
  inside it, with no copy per place.
- Containment depends only on `kapi.yaml` and the pinned data, so the result is the
  same on every machine and in every surface, with or without outline
  files.
- A wrong `within:` changes where rules apply. The change appears in the
  project manifest's diff, and the map flags a centroid outside its parent.
- Updating the built-in subdivisions is a reviewed change to the generator's
  pinned release and the amendments file. The diff of the generated table lists
  each changed id.
- The map's outlines lag ISO 3166-2 wherever Natural Earth does. The map lists
  a place without an outline instead of drawing it. Containment is unaffected.

## See also {#see-also}

- [Coordinates and governance](coordinates-and-governance.md): the
  typed axes, of which geo is one, and the point a file sits at.
- [Context operations](context-operations.md): how a rule's scope
  covers a point, and how a note narrows to a place.
- [Project manifest reference](/reference/project-manifest#places): every key of
  `places:` and the errors that loading `kapi.yaml` gives.
- [Place content in markets and areas](/kapi/places): the user guide.

## Implementation notes {#implementation-notes}

- [Places and the gazetteer](../../implementation/context/places-gazetteer.md): the record, the data pipeline and the validation rules.
- [Context atlas](../../implementation/context/context-atlas.md#places): the `places` the atlas contains for the map.
