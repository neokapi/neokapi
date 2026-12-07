package blockstore

import (
	"context"
	"errors"
	"fmt"

	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/blockstore"
	"github.com/neokapi/neokapi/core/contextnav"
)

// RefreshItemCoordinates resolves the point each file of a stream sits at
// under the stream's governance document and replaces the stream's coordinate
// rows (platstore.ItemCoordinateStore). The files are the ones the map counts,
// read from the block catalog, so the rows hold exactly what a slice reads. A
// store that keeps no rows, or a stream that holds no document, is left as it
// is: the map then places each file where its collection's recorded point
// puts it.
func RefreshItemCoordinates(ctx context.Context, content platstore.ContentStore, projectID, stream string) error {
	idx, ok := platstore.ItemCoordinates(content)
	if !ok {
		return nil
	}
	if stream == "" {
		stream = "main"
	}
	r, ok := platstore.Governance(content)
	if !ok {
		return nil
	}
	g, err := r.GetProjectGovernance(ctx, projectID, stream)
	if err != nil || g == nil {
		return err
	}
	p, err := platstore.DecodeGovernance(g)
	if err != nil {
		return err
	}
	blocks, err := Open(content, projectID, stream)
	if err != nil {
		return fmt.Errorf("coordinates: open the block store: %w", err)
	}
	cat, ok := blocks.(blockstore.Catalog)
	if !ok {
		return errors.New("coordinates: the block store counts no files")
	}
	rows, err := contextnav.CoordinateRows(ctx, cat, contextnav.NewRecipeCoordinates(p, g.Digest))
	if err != nil {
		return fmt.Errorf("coordinates: %w", err)
	}
	return idx.ReplaceItemCoordinates(ctx, projectID, stream, g.Digest, rows)
}
