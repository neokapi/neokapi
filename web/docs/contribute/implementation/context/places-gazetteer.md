---
sidebar_position: 7
title: "Places and the gazetteer"
description: The Place record, how the built-in subdivisions are generated from CLDR, the validation rules for declared places, path and search rules, the Go and TypeScript conformance fixture, and how the map's outlines are built.
architecture: ../../architecture/context/places.md
keywords: [places, gazetteer, CLDR, ISO 3166-2, Natural Earth, place.New, containment fixture, context atlas, implementation note, neokapi]
---

# Places and the gazetteer

Implements [Places](../../architecture/context/places.md).

The data and rules behind a geo axis.

## The Place record {#the-place-record}

```go
type Place struct {
    ID       string            // a slug, matched byte for byte: "oslo", "no-03", "no", "northern-europe", "world"
    Name     string            // English display name, from CLDR for a built-in place
    Names    map[string]string // display names per BCP 47 locale, for a declared place
    Type     Type
    Within   []string          // the places it sits inside
    Of       []string          // the places it is made of
    Refs     []string          // ids in other gazetteers: "wikidata:Q585", "geonames:3143244"
    Centroid *LatLon           // [lat, lon], for drawing
    Shape    string            // a declared place's GeoJSON file, project-relative
    Declared bool
}
```

| Type | Holds |
| --- | --- |
| `world` | the one place `world` |
| `region` | a UN M49 region, subregion or intermediate region |
| `country` | an ISO 3166-1 country or territory |
| `subdivision` | an ISO 3166-2 subdivision, built in, or declared for a municipality ISO 3166-2 does not list |
| `territory` | a market or sales territory, usually made of places; the default for a declared place with `of:` |
| `metro` | a metropolitan area, usually made of places |
| `locality` | a city, town or village |
| `district` | a borough or city district |
| `neighbourhood` | a neighbourhood within a locality or district |
| `postal-area` | the area of a postal code |
| `area` | any other area; the default for a declared place with `within:` |

`Type.Rank` orders the types as the table lists them, widest first, and place
lists sort by it.

## The built-in data {#the-built-in-data}

`place.Builtin()` is shared and immutable:

- `world`, which contains every place.
- The UN M49 regions, subregions and intermediate regions, by slug, each
  within the region above it.
- Every ISO 3166-1 country and territory by its lower-case alpha-2 code, with
  its English short name, an approximate centroid and its M49 region: the
  intermediate region where M49 names one (`ke` within `eastern-africa`), else
  the subregion. Antarctica sits directly within the world.
- Every ISO 3166-2 subdivision by its lower-case code with the hyphen (`no-03`,
  `us-ca`, `gb-sct`), including second levels: `fr-69m` sits within the region
  `fr-ara`, which sits within `fr`.

The subdivisions come from Unicode CLDR at a pinned release (`release-48-2`):
`common/validity/subdivision.xml` for the ids CLDR marks regular,
`common/supplemental/subdivisions.xml` for containment, and
`common/subdivisions/en.xml` for the names. ISO 3166-2 changes the pinned
release does not record yet are listed in
`core/place/internal/gen/amendments.tsv`, one line per added or retired id,
each naming its source. The generator (`go generate ./core/place`) downloads
the three files, applies the amendments and writes the committed, embedded
`core/place/subdivisions.tsv`. It fails on an amendment the pinned release
already contains, so a release bump also removes that line. The CLDR data is
under the Unicode License v3, shipped as `core/place/UNICODE-LICENSE.txt`; the
file is not named `LICENSE` because that name marks a licence boundary in this
repository.

A test checks the data: the file parses, ids are unique, every parent
resolves, and no subdivision id collides with a region slug or a country code.

## Validating declared places {#validating-declared-places}

`place.New(declared)` builds the project's gazetteer on top of the built-in one.
Each error names the recipe key (`places.<id>...`):

- the id is a slug that no built-in place uses;
- the place sets `within:` or `of:`, and not both;
- every id it lists is a place;
- no chain of `within:` and `of:` leads from a place back to itself;
- the type is one a recipe may declare;
- `names` are keyed by locale;
- `refs` use a known scheme (`wikidata`, `geonames`, `nuts`, `osm`, `wof`),
  with a value in that scheme's format;
- the centroid is a valid latitude and longitude;
- `shape` is a `.geojson` or `.json` path relative to the project and inside
  it.

The recipe load then checks that the shape file exists. The [project file
reference](/reference/project-file#places) lists the messages.

## Paths, ancestors, children and search {#paths-ancestors-children-and-search}

`Gazetteer.Path(id)` follows each place's first `within:` parent. For a place
made of places, the parent is the nearest place on its first member's path
that contains every member: `northern-europe` for `nordics`, and `no` for
`greater-oslo`. `Path("grunerlokka")` is
`[world europe northern-europe no no-03 oslo grunerlokka]`.

`Ancestors(id)` lists every place that contains `id`, nearest first, including
each place made of places that contains it. `Children(id)` lists the places
whose path parent is `id`, plus the members of a place made of places, sorted
by name.

`Gazetteer.Search(query, limit)` matches places whose id starts with the query,
then whose name starts with it, then whose name contains it, ignoring case and
accents, with a declared place's names in other locales counted as names.
Within each tier the exact id comes first, then wider kinds of place, then ids
in order. `place.Hint` builds the recipe-load hint for a value that is not a
place id: the lower-case or hyphenated spelling when that is one, else up to
three matches and the `kapi context places` command.

## The conformance fixture {#the-conformance-fixture}

`@neokapi/context-atlas` implements the same rules over the atlas's `places`
(`placeIndex` in `src/model/places.ts`: `contains`, `overlaps`, `path`,
`children`). `core/place/testdata/containment.json` holds a small gazetteer
with cases for containment, overlap and paths. The Go test and the TypeScript
test both run every case, and the Go test also checks that each built-in place
in the fixture matches the built-in gazetteer's id, type and parent. A change
to the rules updates both implementations and the fixture in one commit.

## Outlines {#outlines}

The atlas document carries the places a map needs
([Context atlas](./context-atlas.md#places)): every place a record names,
everything that contains them, the members of each place made of places, the
declared places, and the children of each country and subdivision in that set.
A declared place with a `shape:` carries its outline as GeoJSON geometry. A
shape file that cannot be read, is not a single Polygon or MultiPolygon, or is
larger than 1 MiB is omitted, with a note naming the recipe key.

The built-in outlines ship in `@neokapi/context-atlas` (`src/geo/`): Natural
Earth (public domain) at a pinned release, the admin-0 countries in one file
and each country's admin-1 subdivisions in a file of its own, loaded when the
map drills into that country. `vp run @neokapi/context-atlas#build-geometry`
fetches the pinned files, checks their SHA-256 digests and writes the TopoJSON.
Where Natural Earth carries a subdivision under an older code, or only as parts
of a current one, `scripts/geometry-successors.json` composes the current id
from those parts and cites the source of each row. `src/geo/README.md` lists
the sources, the licence and the ids with no outline.

The map draws a declared place from its geometry, else as a circle at its
centroid, else lists it beside the map. It flags a declared place whose
centroid falls outside the outline of the place it sits within.

## Code map {#code-map}

Where the parts of [Places](/contribute/architecture/context/places) are in
the code. The package is `core/place`.

| Concept | Code |
| --- | --- |
| The built-in gazetteer | `place.Builtin()` |
| The project's gazetteer | `place.New`, returned by `KapiProject.Gazetteer()` and carried by `KapiProject.AxisSpace()` |
| Containment and overlap | `Gazetteer.Contains(outer, inner)`, `Gazetteer.Overlaps(a, b)`; a geo axis calls them from `axis.Space.Contains` and `axis.Space.Overlaps`, and `terms.AtPointIn` reaches them through the axis space |
| Looking a place up | `Gazetteer.Path`, `Ancestors`, `Children`, `Gazetteer.Search`; `kapi context places` is `host.App.ContextPlaces`; the recipe-load hint is `place.Hint` |
| The place a locale names | `place.OfLocale(tag)` |
| The shared conformance fixture | `core/place/testdata/containment.json` |
