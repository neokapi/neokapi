package contextnav

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/neokapi/neokapi/core/axis"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/project"
)

// A slice of the map groups a project's files by one axis of the context
// space, within the files whose coordinates match a set of filters. The axis is
// any axis the project's files sit on (the structural product and channel, and
// the declared axes such as brand, mode and market), or one of the two
// structure groupings: the collection a file belongs to and the file itself.
//
// The files are the unit. Every file sits at one point: the coordinates its
// collection and content item resolve to (project.KapiProject.CoordinatesAt).
// A venue keeps them in an index filled when content arrives (on extraction
// locally, on push on the server), and the map reads a slice from it with
// indexed queries. A venue whose index is missing or was built under other
// governance answers from its resolver, file by file, with the same result.

// The structure groupings a slice can take beside the axes.
const (
	// GroupCollection groups by the collection a file belongs to.
	GroupCollection = "collection"
	// GroupFile is one tile per file.
	GroupFile = "file"
)

// axisName is the shape of an axis a slice names: a slug, as a recipe writes
// one (axis.Space.Check).
var axisName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// AxisKindStructure is the kind a slice reports for the structure groupings.
// The axes report their axis.Kind: category, ordered, range or geo.
const AxisKindStructure = "structure"

// KindCoordinate is the kind of a tile that holds one value of an axis.
const KindCoordinate Kind = "coordinate"

// MapByAxis is a slice: one tile per value of the axis the request groups by.
const MapByAxis MapBy = "axis"

// AxisFilter keeps the files whose value on Axis sits within Value: equal on a
// category or ordered axis, a place within it on a geo axis, an interval
// inside it on a range axis. An empty Value keeps the files that sit on no
// value of the axis: the files of a slice's "not set" tile, whose value is
// empty too. No axis holds the empty value, so the two cannot be confused.
type AxisFilter struct {
	Axis  string `json:"axis"`
	Value string `json:"value"`
}

// Unset reports whether the filter keeps the files on no value of its axis.
func (f AxisFilter) Unset() bool { return f.Value == "" }

// String is the `axis=value` form ParseAxisFilter reads, and `axis=` for a
// filter that keeps the files on no value.
func (f AxisFilter) String() string { return f.Axis + "=" + f.Value }

// ParseAxisFilter reads a filter written `axis=value`, or `axis=` for the
// files that sit on no value of the axis.
func ParseAxisFilter(s string) (AxisFilter, error) {
	name, value, ok := strings.Cut(strings.TrimSpace(s), "=")
	name, value = strings.TrimSpace(name), strings.TrimSpace(value)
	if !ok || name == "" {
		return AxisFilter{}, fmt.Errorf("write a filter as axis=value (market=nordics, collection=Docs), or axis= for the files on no value of it, not %q", s)
	}
	return AxisFilter{Axis: normalizeGroup(name), Value: value}, nil
}

// normalizeGroup reads the spellings a person may use for a structure
// grouping.
func normalizeGroup(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "document", "documents", "files":
		return GroupFile
	case "collections":
		return GroupCollection
	}
	return strings.TrimSpace(name)
}

// MapAxis is one axis a slice can group by, as the project holds it.
type MapAxis struct {
	Name string `json:"name"`
	// Kind is category, ordered, range or geo for an axis, and structure for
	// collection and file. A client draws a slice by it.
	Kind string `json:"kind"`
	// Label is the recipe's display name for the axis, when it declares one.
	Label string `json:"label,omitempty"`
	// Unit is what a range axis counts.
	Unit string `json:"unit,omitempty"`
	// Values is how many distinct values the axis takes in the slice.
	Values int `json:"values"`
}

// TilePlace describes the place a tile of a geo axis holds.
type TilePlace struct {
	Name string `json:"name,omitempty"`
	Type string `json:"type,omitempty"`
	// Path is the chain of place ids from the world down to the place.
	Path []string `json:"path,omitempty"`
	// Centroid is [lat, lon], when the place states one.
	Centroid []float64 `json:"centroid,omitempty"`
}

// FileCoordinates is one file and the coordinates it sits at.
type FileCoordinates struct {
	Collection  string            `json:"collection"`
	Document    string            `json:"document"`
	Coordinates map[string]string `json:"coordinates,omitempty"`
}

// AxisIn keeps the files whose value on Axis is one of Values. For
// GroupCollection and GroupFile it matches the file's collection or path.
// Unset keeps the files that hold no value on Axis instead, and Values is then
// unused.
type AxisIn struct {
	Axis   string
	Values []string
	Unset  bool
}

// CoordinateResolver answers the coordinates of one file from the governance
// a venue holds, and names that governance by its digest.
type CoordinateResolver interface {
	// FileCoordinates is the point the file sits at.
	FileCoordinates(collection, document string) map[string]string
	// CoordinateDigest names the governance the coordinates resolve from: the
	// digest of the recipe's governance document.
	CoordinateDigest() string
}

// CoordinateIndex is a venue's per-file coordinates table, read one bounded
// question at a time.
type CoordinateIndex interface {
	// CoordinateState is the governance digest the index was filled under and
	// how many files it holds. An empty digest is an index never filled.
	CoordinateState(ctx context.Context) (digest string, files int, err error)
	// AxisValues lists the distinct values the index holds on an axis.
	AxisValues(ctx context.Context, axis string) ([]string, error)
	// SliceFiles returns every file that matches every filter, with all of
	// its coordinates.
	SliceFiles(ctx context.Context, where []AxisIn) ([]FileCoordinates, error)
}

// RecipeCoordinates resolves each file's coordinates through a recipe, or a
// governance document decoded as one. Build it with NewRecipeCoordinates.
type RecipeCoordinates struct {
	Project *project.KapiProject
	Digest  string
}

// NewRecipeCoordinates resolves coordinates through p, named by the digest of
// the governance document p encodes to. digest overrides it when the venue
// holds the document's own digest (the server stores the one the push
// carried).
func NewRecipeCoordinates(p *project.KapiProject, digest string) RecipeCoordinates {
	if digest == "" && p != nil {
		if _, d, err := project.EncodeGovernance(p); err == nil {
			digest = d
		}
	}
	return RecipeCoordinates{Project: p, Digest: digest}
}

// FileCoordinates implements CoordinateResolver.
func (r RecipeCoordinates) FileCoordinates(collection, document string) map[string]string {
	return ProjectFileCoordinates(r.Project, collection, document)
}

// CoordinateDigest implements CoordinateResolver.
func (r RecipeCoordinates) CoordinateDigest() string { return r.Digest }

// ProjectFileCoordinates is the point a file sits at in a project, as
// declared: the coordinates CoordinatesAt gives at the governance the file
// resolves to. collection is the label the block store files it under.
func ProjectFileCoordinates(p *project.KapiProject, collection, document string) map[string]string {
	if p == nil {
		return nil
	}
	if collection == project.CollectionLabel("") {
		collection = ""
	}
	pt := project.GovernancePoint{Collection: collection, Path: document}
	rc, err := p.ResolveGovernanceFor(pt)
	if err != nil {
		// A binding that does not resolve is a recipe error the loader
		// reports; the file keeps the axes its layers declare.
		rc = nil
	}
	return p.CoordinatesAt(pt, rc)
}

// CoordinateRows resolves the point of every file the catalog holds blocks
// for, the rows a venue fills its index with. The files are the ones a map
// counts (CountByDocument), so an index filled from them holds exactly the
// files a slice reads.
func CoordinateRows(ctx context.Context, cat blockstore.Catalog, r CoordinateResolver) ([]FileCoordinates, error) {
	rows, err := cat.CountBlocks(ctx, blockstore.CountQuery{By: blockstore.CountByDocument})
	if err != nil {
		return nil, err
	}
	out := make([]FileCoordinates, 0, len(rows))
	for _, row := range rows {
		out = append(out, FileCoordinates{
			Collection: row.Collection, Document: row.Document,
			Coordinates: r.FileCoordinates(row.Collection, row.Document),
		})
	}
	return out, nil
}

// sliceFile is one file of a slice: its counts, coordinates and health.
type sliceFile struct {
	collection, document string
	coords               map[string]string
	blocks, translatable int
}

// valueOf is the file's value on an axis or structure grouping.
func (f sliceFile) valueOf(name string) string {
	switch name {
	case GroupCollection:
		return f.collection
	case GroupFile:
		return f.document
	}
	return f.coords[name]
}

// mapSlice answers a slice request.
func mapSlice(ctx context.Context, src Sources, cat blockstore.Catalog, req MapRequest, health map[[2]string]FileHealth, over map[[2]string]int, ans *MapSummary) error {
	group := normalizeGroup(req.GroupBy)
	if group == "" {
		group = GroupCollection
	}
	if !axisName.MatchString(group) {
		return badRequest("contextnav: %q is not an axis name: name an axis such as brand or market, or collection or file", group)
	}
	ans.By, ans.GroupBy = MapByAxis, group
	ans.Where = []AxisFilter{}
	for _, f := range req.Where {
		f.Axis = normalizeGroup(f.Axis)
		if f.Axis == "" {
			return badRequest("contextnav: a filter names an axis")
		}
		if !axisName.MatchString(f.Axis) {
			return badRequest("contextnav: %q is not an axis name", f.Axis)
		}
		if f.Unset() && (f.Axis == GroupCollection || f.Axis == GroupFile) {
			return badRequest("contextnav: every file has a %s, so %s= keeps nothing: name one", f.Axis, f.Axis)
		}
		ans.Where = append(ans.Where, f)
	}
	space := src.Axes

	rows, err := cat.CountBlocks(ctx, blockstore.CountQuery{By: blockstore.CountByDocument})
	if err != nil {
		return err
	}
	files, err := sliceFiles(ctx, src, rows, ans.Where, space)
	if err != nil {
		return err
	}

	// The axes a client can group the slice by: those its files sit on, the
	// ones it is filtered on, and the two structure groupings.
	distinct := map[string]map[string]bool{}
	note := func(name, value string) {
		if value == "" {
			return
		}
		if distinct[name] == nil {
			distinct[name] = map[string]bool{}
		}
		distinct[name][value] = true
	}
	for _, f := range files {
		for name, value := range f.coords {
			note(name, value)
		}
		note(GroupCollection, f.collection)
		note(GroupFile, f.document)
	}
	names := make([]string, 0, len(distinct))
	for name := range distinct {
		if name != GroupCollection && name != GroupFile {
			names = append(names, name)
		}
	}
	for _, f := range ans.Where {
		if _, ok := distinct[f.Axis]; !ok && f.Axis != GroupCollection && f.Axis != GroupFile {
			names = append(names, f.Axis)
		}
	}
	if _, ok := distinct[group]; !ok && group != GroupCollection && group != GroupFile && !slices.Contains(names, group) {
		names = append(names, group)
	}
	sortAxes(names)
	names = append(names, GroupCollection, GroupFile)
	for _, name := range names {
		ma := mapAxis(space, name)
		ma.Values = len(distinct[name])
		ans.Axes = append(ans.Axes, ma)
		if name == group {
			grouped := ma
			ans.Axis = &grouped
		}
	}

	tiles := map[string]*Tile{}
	order := []string{}
	for _, f := range files {
		value := f.valueOf(group)
		t, ok := tiles[value]
		if !ok {
			t = newSliceTile(src, space, group, value, health != nil, over != nil)
			tiles[value] = t
			order = append(order, value)
		}
		t.Files++
		t.Blocks += f.blocks
		t.Translatable += f.translatable
		key := [2]string{f.collection, f.document}
		outstanding := false
		if health != nil {
			h := health[key]
			*t.Health.Stale += h.Stale
			*t.Health.AwaitingReview += h.AwaitingReview
			outstanding = h.Stale > 0 || h.AwaitingReview > 0
		}
		if over != nil {
			if n, checked := over[key]; checked {
				*t.Health.OverLimit += n
				outstanding = outstanding || n > 0
			}
		}
		if t.Health.Settled != nil && !outstanding {
			*t.Health.Settled += f.translatable
		}
	}
	for _, value := range order {
		ans.Tiles = append(ans.Tiles, *tiles[value])
	}
	ans.Files = len(files)
	sortSlice(ans, space, group)
	if health != nil || over != nil {
		ans.Notes = append(ans.Notes, "settled counts the translatable blocks of files with nothing stale, awaiting review or over a limit.")
	}
	if len(rows) == 0 {
		ans.Notes = append(ans.Notes, capitalize(src.venue())+" holds no extracted content yet.")
	} else if len(files) == 0 {
		ans.Notes = append(ans.Notes, "No file matches every filter.")
	} else if group != GroupCollection && group != GroupFile && len(distinct[group]) == 0 {
		ans.Notes = append(ans.Notes, fmt.Sprintf("No file in this slice sits on the %s axis.", group))
	}
	return nil
}

// sliceFiles reads the files of the slice with their counts and coordinates:
// from the venue's index when it holds every file under the governance in
// force, else through the venue's resolver, file by file.
func sliceFiles(ctx context.Context, src Sources, rows []blockstore.BlockCount, where []AxisFilter, space axis.Space) ([]sliceFile, error) {
	counts := make(map[[2]string]blockstore.BlockCount, len(rows))
	for _, r := range rows {
		counts[[2]string{r.Collection, r.Document}] = r
	}
	if src.CoordinateIndex != nil && src.Coordinates != nil {
		digest, n, err := src.CoordinateIndex.CoordinateState(ctx)
		if err != nil {
			return nil, err
		}
		if digest != "" && digest == src.Coordinates.CoordinateDigest() && n == len(rows) {
			return indexedSlice(ctx, src.CoordinateIndex, counts, where, space)
		}
	}
	out := make([]sliceFile, 0, len(rows))
	for _, r := range rows {
		f := sliceFile{collection: r.Collection, document: r.Document, blocks: r.Blocks, translatable: r.Translatable}
		if src.Coordinates != nil {
			f.coords = src.Coordinates.FileCoordinates(r.Collection, r.Document)
		} else {
			// A venue that holds no governance places a file where its
			// collection's recorded point puts it.
			p := src.placementOf(r.Collection)
			f.coords = project.ChannelRef{Profile: p.Profile, Channel: p.Channel}.Coordinates()
		}
		if matchesAll(f, where, space) {
			out = append(out, f)
		}
	}
	return out, nil
}

// indexedSlice reads the slice from the index: each filter becomes the values
// of its axis the index holds that sit within the filter's value, and one
// query returns the files that match them all.
func indexedSlice(ctx context.Context, idx CoordinateIndex, counts map[[2]string]blockstore.BlockCount, where []AxisFilter, space axis.Space) ([]sliceFile, error) {
	in := make([]AxisIn, 0, len(where))
	for _, f := range where {
		if f.Axis == GroupCollection || f.Axis == GroupFile {
			in = append(in, AxisIn{Axis: f.Axis, Values: []string{f.Value}})
			continue
		}
		if f.Unset() {
			in = append(in, AxisIn{Axis: f.Axis, Unset: true})
			continue
		}
		held, err := idx.AxisValues(ctx, f.Axis)
		if err != nil {
			return nil, err
		}
		values := []string{}
		for _, v := range held {
			if space.Contains(f.Axis, f.Value, v) {
				values = append(values, v)
			}
		}
		if len(values) == 0 {
			return nil, nil
		}
		in = append(in, AxisIn{Axis: f.Axis, Values: values})
	}
	rows, err := idx.SliceFiles(ctx, in)
	if err != nil {
		return nil, err
	}
	out := make([]sliceFile, 0, len(rows))
	for _, r := range rows {
		c, ok := counts[[2]string{r.Collection, r.Document}]
		if !ok {
			continue
		}
		out = append(out, sliceFile{
			collection: r.Collection, document: r.Document, coords: r.Coordinates,
			blocks: c.Blocks, translatable: c.Translatable,
		})
	}
	return out, nil
}

func matchesAll(f sliceFile, where []AxisFilter, space axis.Space) bool {
	for _, w := range where {
		value := f.valueOf(w.Axis)
		switch {
		case w.Axis == GroupCollection, w.Axis == GroupFile, w.Unset():
			if value != w.Value {
				return false
			}
		default:
			if !space.Contains(w.Axis, w.Value, value) {
				return false
			}
		}
	}
	return true
}

// axisRank is the order a slice lists the axes in: coarse to fine, then the
// rest by name.
var axisRank = map[string]int{
	project.BrandAxis:   0,
	project.ProductAxis: 1,
	project.ChannelAxis: 2,
	project.ModeAxis:    3,
	"market":            4,
	"audience":          5,
	"surface":           6,
	"modality":          7,
}

func sortAxes(names []string) {
	sort.SliceStable(names, func(i, j int) bool {
		ri, iok := axisRank[names[i]]
		rj, jok := axisRank[names[j]]
		switch {
		case iok && jok:
			return ri < rj
		case iok != jok:
			return iok
		}
		return names[i] < names[j]
	})
}

func mapAxis(space axis.Space, name string) MapAxis {
	if name == GroupCollection || name == GroupFile {
		return MapAxis{Name: name, Kind: AxisKindStructure}
	}
	spec := space.Spec(name)
	return MapAxis{Name: name, Kind: string(spec.EffectiveKind()), Label: spec.Label, Unit: spec.Unit}
}

func newSliceTile(src Sources, space axis.Space, group, value string, graded, limited bool) *Tile {
	t := &Tile{Value: value}
	switch group {
	case GroupCollection:
		p := src.placementOf(value)
		t.Ref = Ref{Kind: KindCollection, ID: value}
		t.Point, t.Voice = p.Point(), p.Voice
	case GroupFile:
		t.Ref = Ref{Kind: KindDocument, ID: value}
	default:
		t.Ref = Ref{Kind: KindCoordinate, ID: value, Label: space.Label(group, value)}
		if value != "" && space.Spec(group).EffectiveKind() == axis.KindGeo {
			g := space.Places()
			if pl, ok := g.Place(value); ok {
				t.Place = &TilePlace{Name: pl.Name, Type: string(pl.Type), Path: g.Path(value)}
				if pl.Centroid != nil {
					t.Place.Centroid = []float64{pl.Centroid.Lat, pl.Centroid.Lon}
				}
			}
		}
	}
	if graded {
		t.Health.Stale, t.Health.AwaitingReview = new(0), new(0)
	}
	if limited {
		t.Health.OverLimit = new(0)
	}
	if graded || limited {
		t.Health.Settled = new(0)
	}
	return t
}

// sortSlice orders the tiles as the axis kind draws them: an ordered axis in
// its declared order, a range axis by its lower bound, everything else
// largest first. The tile of files with no value on the axis comes last.
func sortSlice(ans *MapSummary, space axis.Space, group string) {
	kind := axis.KindCategory
	if group != GroupCollection && group != GroupFile {
		kind = space.Spec(group).EffectiveKind()
	}
	declared := map[string]int{}
	for i, v := range space.Spec(group).Values {
		declared[v] = i
	}
	rank := func(t Tile) float64 {
		switch kind {
		case axis.KindOrdered:
			if i, ok := declared[t.Value]; ok {
				return float64(i)
			}
		case axis.KindRange:
			if r, err := axis.ParseRange(t.Value); err == nil {
				return r.Min
			}
		}
		return math.Inf(1)
	}
	sort.SliceStable(ans.Tiles, func(i, j int) bool {
		a, b := ans.Tiles[i], ans.Tiles[j]
		if (a.Value == "") != (b.Value == "") {
			return b.Value == ""
		}
		if kind == axis.KindOrdered || kind == axis.KindRange {
			if ra, rb := rank(a), rank(b); ra != rb {
				return ra < rb
			}
		}
		if a.Blocks != b.Blocks {
			return a.Blocks > b.Blocks
		}
		return a.Value < b.Value
	})
	ans.Blocks = 0
	for _, t := range ans.Tiles {
		ans.Blocks += t.Blocks
	}
}

// RowScanner is the part of *sql.Rows a coordinates query is read through.
type RowScanner interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}

// ScanFileCoordinates reads coordinate rows (collection, document, axis,
// value), ordered by file, into one entry per file. A row with an empty axis
// names a file and no coordinate.
func ScanFileCoordinates(rows RowScanner) ([]FileCoordinates, error) {
	var out []FileCoordinates
	for rows.Next() {
		var collection, document, name, value string
		if err := rows.Scan(&collection, &document, &name, &value); err != nil {
			return nil, err
		}
		if n := len(out); n == 0 || out[n-1].Collection != collection || out[n-1].Document != document {
			out = append(out, FileCoordinates{Collection: collection, Document: document})
		}
		if name == "" {
			continue
		}
		last := &out[len(out)-1]
		if last.Coordinates == nil {
			last.Coordinates = map[string]string{}
		}
		last.Coordinates[name] = value
	}
	return out, rows.Err()
}
