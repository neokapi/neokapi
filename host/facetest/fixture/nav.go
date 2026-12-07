package fixture

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/neokapi/neokapi/core/contextnav"
	"github.com/stretchr/testify/require"
)

// The navigation questions the faces and the server are asked about the
// fixture, and the facts each must agree on.
const (
	// NavConcept is the concept whose neighbours are asked for.
	NavConcept = "c-memory"
	// NavPoint is the point the map zooms into.
	NavPoint = "support/docs"
	// NavDocument and NavBlockText find the block similar is asked about: the
	// guide's paragraph, which uses the concept.
	NavDocument  = "docs/guide.md"
	NavBlockText = "content memory"
	// NavSliceAxis and NavSliceWhere are the slice the map is asked for: the
	// files within the Nordics, by brand. The Nordics are a declared place
	// made of countries, so the filter holds the docs at no by containment.
	NavSliceAxis  = "brand"
	NavSliceWhere = "market=nordics"
	// NavMarketAxis is the geo axis the whole project is grouped by.
	NavMarketAxis = "market"
	// NavUnsetWhere keeps the files on no channel: the ones at the project
	// default point, grouped by NavUnsetAxis.
	NavUnsetWhere = "channel="
	NavUnsetAxis  = "collection"
)

// NavSliceRequest is the slice question as a map request.
func NavSliceRequest() contextnav.MapRequest {
	f, err := contextnav.ParseAxisFilter(NavSliceWhere)
	if err != nil {
		panic(err)
	}
	return contextnav.MapRequest{GroupBy: NavSliceAxis, Where: []contextnav.AxisFilter{f}}
}

// NavUnsetRequest is the not-set question as a map request.
func NavUnsetRequest() contextnav.MapRequest {
	f, err := contextnav.ParseAxisFilter(NavUnsetWhere)
	if err != nil {
		panic(err)
	}
	return contextnav.MapRequest{GroupBy: NavUnsetAxis, Where: []contextnav.AxisFilter{f}}
}

// NavFacts is what the navigation questions answer about the fixture, stated
// in documents and points rather than content keys: the server keys a block by
// the content hash it computes and the local cache by the key extraction gave
// it, so the facts name what both hold alike.
type NavFacts struct {
	// ConceptUsedIn is the documents NavConcept's used_in shelf lists.
	ConceptUsedIn []string `json:"concept_used_in"`
	// ConceptPoints is the blocks using NavConcept, per point.
	ConceptPoints map[string]int `json:"concept_points"`
	// MapPoints is the map's blocks per point.
	MapPoints map[string]int `json:"map_points"`
	// PointDocuments is NavPoint's blocks per document.
	PointDocuments map[string]int `json:"point_documents"`
	// SameTerms is the documents of the blocks that use the guide paragraph's
	// terms.
	SameTerms []string `json:"same_terms"`
	// BlockSource is the guide paragraph's source text, as its page carries
	// it.
	BlockSource string `json:"block_source"`
	// BlockShelves is the relations the guide paragraph's page lists.
	BlockShelves []string `json:"block_shelves"`
	// BlockTerms is the concepts the guide paragraph's page lists as used in
	// it.
	BlockTerms []string `json:"block_terms"`
	// SliceBlocks is the slice's blocks per brand.
	SliceBlocks map[string]int `json:"slice_blocks"`
	// SliceAxes is the axes the slice offers to group by next.
	SliceAxes []string `json:"slice_axes"`
	// MarketBlocks is the project's blocks per market, and MarketPlaces the
	// place name of each.
	MarketBlocks map[string]int    `json:"market_blocks"`
	MarketPlaces map[string]string `json:"market_places"`
	// UnsetBlocks is the blocks per collection of the files on no channel.
	UnsetBlocks map[string]int `json:"unset_blocks"`
	// LensTerms is the terms lens's blocks per concept, and LensBreaks the
	// blocks that break each.
	LensTerms  map[string]int `json:"lens_terms"`
	LensBreaks map[string]int `json:"lens_breaks"`
	// LensVoices is the voices lens's blocks per voice.
	LensVoices map[string]int `json:"lens_voices"`
	// LensSliceTerms is the terms lens within NavSliceWhere.
	LensSliceTerms map[string]int `json:"lens_slice_terms"`
}

// NavAnswers is the answers NavFacts are projected from.
type NavAnswers struct {
	Concept   *contextnav.NeighboursAnswer
	Map       *contextnav.MapSummary
	Zoom      *contextnav.MapSummary
	SameTerms *contextnav.SimilarAnswer
	Block     *contextnav.NeighboursAnswer
	// Slice is NavSliceRequest, and Market the project grouped by
	// NavMarketAxis.
	Slice  *contextnav.MapSummary
	Market *contextnav.MapSummary
	// Unset is NavUnsetRequest.
	Unset *contextnav.MapSummary
	// Terms and Voices are the two lenses every venue answers alike, and
	// SliceTerms the terms lens within NavSliceWhere.
	Terms      *contextnav.LensSummary
	Voices     *contextnav.LensSummary
	SliceTerms *contextnav.LensSummary
}

// NavSliceFilter is NavSliceWhere as a filter.
func NavSliceFilter() contextnav.AxisFilter {
	return NavSliceRequest().Where[0]
}

// AskNav asks the navigation questions over one venue's sources, the way
// every face does through its own entry point.
func AskNav(t *testing.T, ctx context.Context, src contextnav.Sources) NavAnswers {
	t.Helper()
	var out NavAnswers
	var err error
	out.Concept, err = contextnav.Neighbours(ctx, src, contextnav.NeighboursRequest{
		Node: contextnav.Ref{Kind: contextnav.KindConcept, ID: NavConcept},
	})
	require.NoError(t, err)
	out.Map, err = contextnav.MapSummaryOf(ctx, src, contextnav.MapRequest{})
	require.NoError(t, err)
	out.Zoom, err = contextnav.MapSummaryOf(ctx, src, contextnav.MapRequest{Zoom: true, Point: NavPoint})
	require.NoError(t, err)
	out.Slice, err = contextnav.MapSummaryOf(ctx, src, NavSliceRequest())
	require.NoError(t, err)
	out.Market, err = contextnav.MapSummaryOf(ctx, src, contextnav.MapRequest{GroupBy: NavMarketAxis})
	require.NoError(t, err)
	out.Unset, err = contextnav.MapSummaryOf(ctx, src, NavUnsetRequest())
	require.NoError(t, err)
	out.Terms, err = contextnav.LensSummaryOf(ctx, src, contextnav.LensRequest{Lens: contextnav.LensTerms})
	require.NoError(t, err)
	out.Voices, err = contextnav.LensSummaryOf(ctx, src, contextnav.LensRequest{Lens: contextnav.LensVoices})
	require.NoError(t, err)
	out.SliceTerms, err = contextnav.LensSummaryOf(ctx, src, contextnav.LensRequest{
		Lens: contextnav.LensTerms, Where: []contextnav.AxisFilter{NavSliceFilter()},
	})
	require.NoError(t, err)
	doc, err := contextnav.Neighbours(ctx, src, contextnav.NeighboursRequest{
		Node: contextnav.Ref{Kind: contextnav.KindDocument, ID: NavDocument},
	})
	require.NoError(t, err)
	key := NavBlockKey(t, doc)
	out.SameTerms, err = contextnav.Similar(ctx, src, contextnav.SimilarRequest{Block: key, Mode: contextnav.SimilarTerms})
	require.NoError(t, err)
	out.Block, err = contextnav.Neighbours(ctx, src, contextnav.NeighboursRequest{
		Node: contextnav.Ref{Kind: contextnav.KindBlock, ID: key},
	})
	require.NoError(t, err)
	return out
}

// NavBlockKey finds the guide paragraph's content key in a document's
// neighbours answer.
func NavBlockKey(t *testing.T, doc *contextnav.NeighboursAnswer) string {
	t.Helper()
	for _, s := range doc.Shelves {
		for _, it := range s.Items {
			if it.Ref.Kind == contextnav.KindBlock && strings.Contains(it.Text, NavBlockText) {
				return it.Ref.ID
			}
		}
	}
	t.Fatalf("no block of %s holds %q", NavDocument, NavBlockText)
	return ""
}

// NavFactsFrom projects the four answers.
func NavFactsFrom(a NavAnswers) NavFacts {
	f := NavFacts{
		ConceptUsedIn:  []string{},
		ConceptPoints:  map[string]int{},
		MapPoints:      map[string]int{},
		PointDocuments: map[string]int{},
		SameTerms:      []string{},
		BlockShelves:   []string{},
		BlockTerms:     []string{},
		SliceBlocks:    map[string]int{},
		SliceAxes:      []string{},
		MarketBlocks:   map[string]int{},
		MarketPlaces:   map[string]string{},
		UnsetBlocks:    map[string]int{},
		LensTerms:      map[string]int{},
		LensBreaks:     map[string]int{},
		LensVoices:     map[string]int{},
		LensSliceTerms: map[string]int{},
	}
	if a.Unset != nil {
		for _, tile := range a.Unset.Tiles {
			f.UnsetBlocks[tile.Value] = tile.Blocks
		}
	}
	if a.Slice != nil {
		for _, tile := range a.Slice.Tiles {
			f.SliceBlocks[tile.Value] = tile.Blocks
		}
		for _, ax := range a.Slice.Axes {
			f.SliceAxes = append(f.SliceAxes, ax.Name+":"+ax.Kind)
		}
	}
	if a.Terms != nil {
		for _, tile := range a.Terms.Tiles {
			f.LensTerms[tile.Ref.ID] = tile.Size
			if tile.Shade.Breaks != nil {
				f.LensBreaks[tile.Ref.ID] = *tile.Shade.Breaks
			}
		}
	}
	if a.Voices != nil {
		for _, tile := range a.Voices.Tiles {
			f.LensVoices[tile.Ref.ID] = tile.Size
		}
	}
	if a.SliceTerms != nil {
		for _, tile := range a.SliceTerms.Tiles {
			f.LensSliceTerms[tile.Ref.ID] = tile.Size
		}
	}
	if a.Market != nil {
		for _, tile := range a.Market.Tiles {
			f.MarketBlocks[tile.Value] = tile.Blocks
			if tile.Place != nil {
				f.MarketPlaces[tile.Value] = tile.Place.Name
			}
		}
	}
	for _, s := range a.Concept.Shelves {
		for _, it := range s.Items {
			switch s.Relation {
			case "used_in":
				f.ConceptUsedIn = append(f.ConceptUsedIn, it.Document)
			case "sits_at":
				f.ConceptPoints[it.Ref.ID] = it.Weight
			}
		}
	}
	for _, tile := range a.Map.Tiles {
		f.MapPoints[tile.Point] = tile.Blocks
	}
	for _, tile := range a.Zoom.Tiles {
		f.PointDocuments[tile.Ref.ID] = tile.Blocks
	}
	for _, it := range a.SameTerms.Shelf.Items {
		f.SameTerms = append(f.SameTerms, it.Document)
	}
	if a.Block != nil {
		if a.Block.Content != nil {
			f.BlockSource = a.Block.Content.Source.Text
		}
		for _, s := range a.Block.Shelves {
			f.BlockShelves = append(f.BlockShelves, s.Relation)
			if s.Relation == "uses_term" {
				for _, it := range s.Items {
					f.BlockTerms = append(f.BlockTerms, it.Ref.ID)
				}
			}
		}
	}
	sort.Strings(f.ConceptUsedIn)
	sort.Strings(f.SameTerms)
	sort.Strings(f.BlockShelves)
	sort.Strings(f.BlockTerms)
	return f
}

// The impact question the faces and the server are asked: an added term rule
// for the fixture's target language, which both venues can evaluate.
const (
	NavImpactTerm        = "berth"
	NavImpactReplacement = "kaiplass"
	NavImpactLocale      = "nb"
)

// NavImpactChange is the change the impact question proposes.
func NavImpactChange() contextnav.Change {
	return contextnav.Change{
		Kind: contextnav.ChangeTermRule, Term: NavImpactTerm,
		Replacement: NavImpactReplacement, Locale: NavImpactLocale,
	}
}

// ImpactFacts is what the impact question answers about the fixture, in what
// both venues hold alike: the collections the rule re-governs with their
// translatable blocks, the token estimate of re-drafting each, and the
// approvals it would make stale. The fingerprints themselves are left out:
// the local store binds a voice the server does not hold.
type ImpactFacts struct {
	Evaluated    bool           `json:"evaluated"`
	Changed      map[string]int `json:"changed"`
	SourceTokens map[string]int `json:"source_tokens"`
	WouldStale   int            `json:"would_stale"`
}

// ImpactFactsFrom projects an impact answer.
func ImpactFactsFrom(a *contextnav.ImpactAnswer) ImpactFacts {
	f := ImpactFacts{Evaluated: a.Evaluated, Changed: map[string]int{}, SourceTokens: map[string]int{}, WouldStale: a.Totals.WouldStale}
	for _, s := range a.Scopes {
		if s.Changed {
			f.Changed[s.Collection] = s.Translatable
			f.SourceTokens[s.Collection] = s.SourceTokens
		}
	}
	return f
}
