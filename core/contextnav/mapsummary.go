package contextnav

import (
	"context"
	"fmt"
	"sort"

	"github.com/neokapi/neokapi/core/blockstore"
)

// FileHealth is how the decisions on one file stand against the source the
// venue holds now.
type FileHealth struct {
	Collection string
	Document   string
	// Stale counts decisions whose basis names a source the file has since
	// changed.
	Stale int
	// AwaitingReview counts the stale decisions whose block has been re-drafted
	// and now waits on a reviewer.
	AwaitingReview int
}

// HealthIndex grades a venue's decisions per file in one query.
type HealthIndex interface {
	FileHealth(ctx context.Context) ([]FileHealth, error)
}

// MapBy is how a zoomed map groups a point's blocks.
type MapBy string

const (
	// MapByPoint is the top level: one tile per point.
	MapByPoint MapBy = "point"
	// MapByDocument is one tile per file at a point.
	MapByDocument MapBy = "document"
	// MapByKind is one tile per block kind at a point.
	MapByKind MapBy = "kind"
	// MapByAxis is a slice: one tile per value of the axis the request
	// groups by.
	MapByAxis MapBy = "axis"
)

// MapRequest asks for the project map, or a zoom into one point.
type MapRequest struct {
	// Point zooms into one point when Zoom is set; the empty point is the
	// project default.
	Point string
	Zoom  bool
	// By groups a zoomed point; it defaults to MapByDocument.
	By MapBy
	// GroupBy asks for a slice instead: one tile per value of this axis (any
	// axis the project's files sit on), or per collection or file
	// (GroupCollection, GroupFile). Point, Zoom and By are then ignored.
	GroupBy string
	// Where keeps the files whose coordinates sit within every filter. A
	// filter alone slices by collection.
	Where []AxisFilter
}

// Slice reports whether the request asks for a slice (mapSlice).
func (r MapRequest) Slice() bool { return r.GroupBy != "" || len(r.Where) > 0 }

// Health is how a tile's content stands. A nil measure is one the venue could
// not answer, which MapSummary.Unavailable explains; zero is an answer.
type Health struct {
	Stale          *int `json:"stale,omitempty"`
	AwaitingReview *int `json:"awaiting_review,omitempty"`
	// OverLimit counts the blocks whose source runs past a limit (a hard
	// limit or the surface's guidance), as the venue last checked them.
	OverLimit *int `json:"over_limit,omitempty"`
	// Settled counts the translatable blocks of the files in a slice's tile
	// that have nothing stale, awaiting review or over a limit. Only a slice
	// reports it.
	Settled *int `json:"settled,omitempty"`
}

// Tile is one cell of the map: a point, a file or a kind, its size and its
// health.
type Tile struct {
	Ref          Ref    `json:"ref"`
	Point        string `json:"point,omitempty"`
	Voice        string `json:"voice,omitempty"`
	Collections  int    `json:"collections,omitempty"`
	Blocks       int    `json:"blocks"`
	Translatable int    `json:"translatable"`
	Health       Health `json:"health"`
	// Value is the tile's value on the axis a slice groups by: the axis
	// value, the collection or the file. Empty is the files that sit on no
	// value of the axis.
	Value string `json:"value,omitempty"`
	// Files is how many files a slice's tile holds.
	Files int `json:"files,omitempty"`
	// Place describes a geo axis value.
	Place *TilePlace `json:"place,omitempty"`
}

// MapSummary is the project's content laid out on its points, one point's
// content laid out by file or kind, or a slice of its files grouped by an
// axis.
type MapSummary struct {
	By    MapBy  `json:"by"`
	Point string `json:"point,omitempty"`
	Zoom  bool   `json:"zoom,omitempty"`
	Tiles []Tile `json:"tiles"`
	// Blocks is the total over the tiles.
	Blocks int `json:"blocks"`
	// Unavailable names each health measure this answer could not give, and
	// why.
	Unavailable []string `json:"unavailable"`
	// Measures says how a number in the answer is counted, for a reader that
	// has only the field names. A page that draws the numbers explains them
	// beside the drawing.
	Measures []string `json:"measures,omitempty"`
	Notes    []string `json:"notes"`

	// GroupBy is the axis a slice groups by, and Axis how the project holds
	// it.
	GroupBy string   `json:"group_by,omitempty"`
	Axis    *MapAxis `json:"axis,omitempty"`
	// Where is the filters the slice applied.
	Where []AxisFilter `json:"where,omitempty"`
	// Axes is every axis the slice can be grouped by next, coarse to fine,
	// with collection and file last.
	Axes []MapAxis `json:"axes,omitempty"`
	// Files is how many files the slice holds.
	Files int `json:"files,omitempty"`
}

// MapSummaryOf answers how a project's content sits on its points.
func MapSummaryOf(ctx context.Context, src Sources, req MapRequest) (*MapSummary, error) {
	cat := src.catalog()
	if cat == nil {
		return nil, fmt.Errorf("contextnav: %s cannot count blocks", src.venue())
	}
	ans := &MapSummary{By: MapByPoint, Tiles: []Tile{}, Unavailable: []string{}, Notes: []string{}}

	var health map[[2]string]FileHealth
	if src.Health != nil {
		rows, err := src.Health.FileHealth(ctx)
		if err != nil {
			return nil, err
		}
		health = map[[2]string]FileHealth{}
		for _, h := range rows {
			health[[2]string{h.Collection, h.Document}] = h
		}
	} else if src.HealthUnavailable != "" {
		ans.Unavailable = append(ans.Unavailable, "stale and awaiting_review: "+src.HealthUnavailable)
	} else {
		ans.Unavailable = append(ans.Unavailable,
			fmt.Sprintf("stale and awaiting_review: %s does not grade its decisions per file yet.", src.venue()))
	}
	var over map[[2]string]int
	if src.OverLimits != nil {
		rows, err := src.OverLimits.FileOverLimits(ctx)
		if err != nil {
			return nil, err
		}
		over = map[[2]string]int{}
		for _, r := range rows {
			over[[2]string{r.Collection, r.Document}] += r.Blocks
		}
		ans.Measures = append(ans.Measures, "over_limit counts the blocks over a limit as the last check of each file found them.")
	} else {
		ans.Unavailable = append(ans.Unavailable,
			fmt.Sprintf("over_limit: %s does not record a check per file.", src.venue()))
	}

	if req.Slice() {
		return ans, mapSlice(ctx, src, cat, req, health, over, ans)
	}
	if !req.Zoom {
		return ans, mapPoints(ctx, src, cat, health, over, ans)
	}
	ans.Zoom, ans.Point = true, req.Point
	by := req.By
	if by == "" {
		by = MapByDocument
	}
	ans.By = by
	collections := src.collectionsAt(req.Point)
	if len(collections) == 0 {
		ans.Notes = append(ans.Notes, "No collection sits at this point.")
		return ans, nil
	}
	switch by {
	case MapByDocument:
		rows, err := cat.CountBlocks(ctx, blockstore.CountQuery{By: blockstore.CountByDocument, Collections: collections})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			t := Tile{
				Ref: Ref{Kind: KindDocument, ID: r.Document}, Point: req.Point,
				Blocks: r.Blocks, Translatable: r.Translatable,
			}
			if health != nil {
				h := health[[2]string{r.Collection, r.Document}]
				t.Health = Health{Stale: new(h.Stale), AwaitingReview: new(h.AwaitingReview)}
			}
			// A file the venue has not checked for limits says nothing.
			if n, ok := over[[2]string{r.Collection, r.Document}]; ok {
				t.Health.OverLimit = new(n)
			}
			ans.Tiles = append(ans.Tiles, t)
		}
	case MapByKind:
		rows, err := cat.CountBlocks(ctx, blockstore.CountQuery{By: blockstore.CountByKind, Collections: collections})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			label := r.Kind
			if label == "" {
				label = "no kind"
			}
			ans.Tiles = append(ans.Tiles, Tile{
				Ref: Ref{Kind: "kind", ID: r.Kind, Label: label}, Point: req.Point,
				Blocks: r.Blocks, Translatable: r.Translatable,
			})
		}
		if health != nil {
			ans.Notes = append(ans.Notes, "Health is graded per file; group by document to see it.")
		}
	default:
		return nil, badRequest("contextnav: a point groups by document or kind, not %q", by)
	}
	sortTiles(ans)
	return ans, nil
}

// mapPoints lays the project's collections out by the point each sits at.
func mapPoints(ctx context.Context, src Sources, cat blockstore.Catalog, health map[[2]string]FileHealth, over map[[2]string]int, ans *MapSummary) error {
	rows, err := cat.CountBlocks(ctx, blockstore.CountQuery{By: blockstore.CountByCollection})
	if err != nil {
		return err
	}
	tiles := map[string]*Tile{}
	tileAt := func(point string) *Tile {
		t, ok := tiles[point]
		if !ok {
			it := pointItem(point)
			t = &Tile{Ref: it.Ref, Point: point}
			if health != nil {
				t.Health = Health{Stale: new(0), AwaitingReview: new(0)}
			}
			if over != nil {
				t.Health.OverLimit = new(0)
			}
			tiles[point] = t
		}
		return t
	}
	pointOf := map[string]string{}
	for _, p := range src.Placements {
		t := tileAt(p.Point())
		t.Collections++
		if t.Voice == "" {
			t.Voice = p.Voice
		}
		pointOf[p.Collection] = p.Point()
	}
	for _, r := range rows {
		point, placed := pointOf[r.Collection]
		t := tileAt(point)
		if !placed {
			// Content stored under a collection the venue places nowhere sits
			// at the project default, which is where resolution puts it.
			t.Collections++
			pointOf[r.Collection] = point
		}
		t.Blocks += r.Blocks
		t.Translatable += r.Translatable
	}
	for key, h := range health {
		t := tileAt(pointOf[key[0]])
		*t.Health.Stale += h.Stale
		*t.Health.AwaitingReview += h.AwaitingReview
	}
	for key, n := range over {
		t := tileAt(pointOf[key[0]])
		*t.Health.OverLimit += n
	}
	for _, t := range tiles {
		ans.Tiles = append(ans.Tiles, *t)
	}
	sortTiles(ans)
	if len(rows) == 0 {
		ans.Notes = append(ans.Notes, capitalize(src.venue())+" holds no extracted content yet.")
	}
	return nil
}

func sortTiles(ans *MapSummary) {
	sort.SliceStable(ans.Tiles, func(i, j int) bool {
		if ans.Tiles[i].Blocks != ans.Tiles[j].Blocks {
			return ans.Tiles[i].Blocks > ans.Tiles[j].Blocks
		}
		return ans.Tiles[i].Ref.ID < ans.Tiles[j].Ref.ID
	})
	ans.Blocks = 0
	for _, t := range ans.Tiles {
		ans.Blocks += t.Blocks
	}
}
