package source

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/neokapi/neokapi/host/venue/bundle"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// bundleLastKnown is the last known key of a pull from a bundle, and the
// prefix of the pinned mark it leaves (followed by the manifest digest). A
// release tag cannot hold a colon, so neither is ever a tag's.
const bundleLastKnown = "bundle:"

// openBundle opens the publication ref names. A URL whose path is not a JSON
// document is the project's delivery root, and the publication is the latest
// one of this connector's stream under it. The publication must be of the
// recipe's project, so a root that names another project is refused.
func (c *Connector) openBundle(ctx context.Context, ref string) (*bundle.Bundle, error) {
	if u, err := url.Parse(ref); err == nil && u.Scheme != "" && u.Scheme != "file" && !strings.HasSuffix(u.Path, ".json") {
		ref = bundle.LatestURL(ref, heldStream(c.stream))
	}
	var r bundle.Reader
	b, err := r.Open(ctx, ref)
	if err != nil {
		return nil, err
	}
	if b.Manifest.Project != "" && b.Manifest.Project != c.project.Recipe.Server.ProjectID() {
		return nil, fmt.Errorf("bundle %s is a publication of project %s, and this kapi.yaml names project %s", b.Digest, b.Manifest.Project, c.project.Recipe.Server.ProjectID())
	}
	return b, nil
}

// bundleBlocks reads the records of locales from b as the blocks a pull
// writes from: one block per record, with the record's one translation.
func bundleBlocks(ctx context.Context, b *bundle.Bundle, locales []string) ([]apiclient.SyncBlock, error) {
	var out []apiclient.SyncBlock
	err := b.Records(ctx, locales, func(locale string, rec bundle.Record) error {
		out = append(out, rec.SyncBlock(locale))
		return nil
	})
	return out, err
}

// pinnedWhat names the fixed set of translations a pull wrote into the target
// files: a release tag, or a bundle by its manifest digest.
func pinnedWhat(at string) string {
	if digest, ok := strings.CutPrefix(at, bundleLastKnown); ok {
		return "bundle " + digest
	}
	return "release tag " + at
}

// unreachedWhat names what a pull reads from: the server, or a bundle's host.
func unreachedWhat(bundled bool) string {
	if bundled {
		return "bundle"
	}
	return "server"
}
