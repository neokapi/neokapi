---
sidebar_position: 7
title: "Places and the gazetteer"
description: The Place record, how the build generates the built-in subdivisions from CLDR, the validation rules for declared places, the path and search rules, the Go and TypeScript conformance fixture, and how the map outlines are built.
architecture: ../../architecture/context/places.md
keywords: [places, gazetteer, CLDR, ISO 3166-2, Natural Earth, place.New, containment fixture, context atlas, implementation note, neokapi]
---

# Places and the gazetteer

Implements [Places](../../architecture/context/places.md).

This note covers the data and the rules for a geo axis.

## Place record {#the-place-record}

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

| Type | Covers |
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

`Type.Rank` orders the types in table order, widest first. Place lists sort
by this rank.

## Built-in data {#the-built-in-data}

`place.Builtin()` is shared and immutable. It contains:

- `world`, which contains every place.
- The UN M49 regions, subregions and intermediate regions, by slug, each
  within the region above it.
- Every ISO 3166-1 country and territory by its lower-case alpha-2 code, with
  its English short name, an approximate centroid and its M49 region. The M49
  region is the intermediate region where M49 defines one (`ke` within
  `eastern-africa`), and the subregion otherwise. Antarctica is directly
  within the world.
- Every ISO 3166-2 subdivision by its lower-case code with the hyphen (`no-03`,
  `us-ca`, `gb-sct`), including second levels. For example, `fr-69m` is within
  the region `fr-ara`, and `fr-ara` is within `fr`.

The subdivisions come from Unicode CLDR at a pinned release (`release-48-2`).
Three CLDR files are used:

- `common/validity/subdivision.xml` for the ids that CLDR marks as regular.
- `common/supplemental/subdivisions.xml` for containment.
- `common/subdivisions/en.xml` for the names.

`core/place/internal/gen/amendments.tsv` lists ISO 3166-2 changes that are
missing from the pinned release. It has one line per added or retired id,
with the source of each change. The generator (`go generate ./core/place`)
downloads the three files, applies the amendments and writes
`core/place/subdivisions.tsv`, which is committed and embedded. The generator
fails on an amendment that the pinned release already contains. When you bump
the release, remove those lines. The CLDR data is under the Unicode License
v3, shipped as `core/place/UNICODE-LICENSE.txt`. The file has this name
because a file called `LICENSE` marks a licence boundary in this repository.

A test checks the data. It verifies that the file parses, that ids are
unique, that every parent resolves, and that no subdivision id collides with a
region slug or a country code.

## Validating declared places {#validating-declared-places}

`place.New(declared)` builds the project's gazetteer on top of the built-in
one. It checks the rules below. Each error message includes the `kapi.yaml` key
(`places.<id>...`).

- the id is a slug that no built-in place uses;
- the place sets `within:` or `of:`, and not both;
- every id it lists is a place;
- no chain of `within:` and `of:` leads from a place back to itself;
- the type is one a `kapi.yaml` may declare;
- `names` are keyed by locale;
- `refs` use a known scheme (`wikidata`, `geonames`, `nuts`, `osm`, `wof`),
  with a value in that scheme's format;
- the centroid is a valid latitude and longitude;
- `shape` is a `.geojson` or `.json` path relative to the project and inside
  it.

When kapi loads `kapi.yaml`, it then checks that the shape file exists. The
[project manifest reference](/reference/project-manifest#places) lists the messages.

## Paths, ancestors, children and search {#paths-ancestors-children-and-search}

`Gazetteer.Path(id)` follows the first `within:` parent of each place. For a
place made of places, the parent is the nearest place on the first member's
path that contains every member. For `nordics` this is `northern-europe`, and
for `greater-oslo` it is `no`. `Path("grunerlokka")` is
`[world europe northern-europe no no-03 oslo grunerlokka]`.

`Ancestors(id)` lists every place that contains `id`, nearest first. The list
includes each place made of places that contains `id`. `Children(id)` lists
the places whose path parent is `id`, plus the members of a place made of
places. The list is sorted by name.

`Gazetteer.Search(query, limit)` matches in three tiers: places whose id starts
with the query, then places whose name starts with it, then places whose name
contains it. Matching ignores case and accents. The names of a declared place
in other locales count as names. Within each tier, the exact id comes first,
then wider kinds of place, then the other ids in order.

`place.Hint` builds the hint that the load of `kapi.yaml` shows for a value that is
not a place id. If the lower-case or hyphenated spelling is a place id, the
hint suggests it. Otherwise it lists up to three matches and the
`kapi context places` command.

## Conformance fixture {#the-conformance-fixture}

`@neokapi/context-atlas` implements the same rules over the atlas's `places`
(`placeIndex` in `src/model/places.ts`: `contains`, `overlaps`, `path`,
`children`). `core/place/testdata/containment.json` contains a small gazetteer
with cases for containment, overlap and paths. The Go test and the TypeScript
test both run every case. The Go test also checks that each built-in place in
the fixture has the same id, type and parent as in the built-in gazetteer.
When you change the rules, update both implementations and the fixture in one
commit.

## Outlines {#outlines}

The atlas document contains the places that a map needs
([Context atlas](./context-atlas.md#places)):

- every place that a record refers to, and every place that contains them;
- the members of each place made of places;
- the declared places;
- the children of each country and subdivision in that set.

For a declared place with a `shape:`, the document includes the outline as
GeoJSON geometry. The atlas omits a shape file in these cases: it cannot be
read, it is not a single Polygon or MultiPolygon, or it is larger than 1 MiB.
A note then gives the `kapi.yaml` key.

The built-in outlines ship in `@neokapi/context-atlas` (`src/geo/`): Natural
Earth (public domain) at a pinned release, the admin-0 countries in one file
and each country's admin-1 subdivisions in a file of its own, loaded when the
map drills into that country. `vp run @neokapi/context-atlas#build-geometry`
fetches the pinned files, checks their SHA-256 digests and writes the TopoJSON.
Natural Earth sometimes stores a subdivision under an older code, or only as
parts of a current one. For these, `scripts/geometry-successors.json` builds
the current id from those parts and gives the source of each row.
`src/geo/README.md` lists the sources, the licence and the ids with no outline.

The map draws a declared place from its geometry. Without geometry, it draws a
circle at the centroid. Without a centroid, it lists the place beside the map.
It flags a declared place whose centroid falls outside the outline of its
`within:` place.

## Code map {#code-map}

This table shows where the parts of
[Places](/contribute/architecture/context/places) are in the code. The package
is `core/place`.

| Concept | Code |
| --- | --- |
| The built-in gazetteer | `place.Builtin()` |
| The project's gazetteer | `place.New`, returned by `KapiProject.Gazetteer()` and included in `KapiProject.AxisSpace()` |
| Containment and overlap | `Gazetteer.Contains(outer, inner)`, `Gazetteer.Overlaps(a, b)`; a geo axis calls them from `axis.Space.Contains` and `axis.Space.Overlaps`, and `terms.AtPointIn` reaches them through the axis space |
| Looking a place up | `Gazetteer.Path`, `Ancestors`, `Children`, `Gazetteer.Search`; `kapi context places` is `host.App.ContextPlaces`; the hint that loading `kapi.yaml` shows is `place.Hint` |
| The place for a locale | `place.OfLocale(tag)` |
| The shared conformance fixture | `core/place/testdata/containment.json` |
