// Package connector defines the interfaces for the content systems a venue
// reaches into (WordPress, Figma, HubSpot, a filesystem, a Git forge), named
// from the venue's perspective: every one is fetched from, and a [Publisher]
// also takes files. The registry maps a connector type to its factory.
//
// The mirror-image contract, implemented by the content source and named
// Push/Pull from its perspective, is core/venue/connector: a source connector
// runs wherever the content lives, so it needs no venue to compile. The
// identity and lifecycle both perspectives embed lives there too, which is why
// the two interfaces still share one ConnectorBase.
package connector

import (
	"context"
	"time"

	"github.com/neokapi/neokapi/core/model"
	venueconn "github.com/neokapi/neokapi/core/venue/connector"
)

// ContentItem represents a piece of content discovered by a connector.
type ContentItem struct {
	ID       string
	Name     string
	Path     string
	Format   string
	Locale   model.LocaleID
	Blocks   []*model.Block
	Metadata map[string]string
	// LastChanged is when the source last changed the item, zero when the
	// source does not say or says it in a form that does not parse.
	LastChanged time.Time
}

// FetchOptions configures a fetch operation.
type FetchOptions struct {
	Paths   []string // Specific paths/IDs to fetch (empty = all)
	Locales []model.LocaleID
	Force   bool // Re-fetch even if unchanged
	DryRun  bool // Report what would change without modifying
}

// PublishOptions configures a publish operation.
type PublishOptions struct {
	Message string // Commit/change message for systems that support it
	// Metadata holds parameters of one kind of connector. The forge connector
	// reads pr_title and pr_body for the pull request it maintains. A
	// connector ignores a key it does not know.
	Metadata map[string]string
}

// IntegrationConnector represents a system that Bowrain reaches into.
// Used by server-side integrations (WordPress, Figma, HubSpot, filesystem, Git).
// Terminology: from Bowrain's perspective.
type IntegrationConnector interface {
	venueconn.ConnectorBase

	// Fetch retrieves source content FROM the external system INTO Bowrain.
	Fetch(ctx context.Context, opts FetchOptions) ([]*ContentItem, error)

	// List returns available content items without fetching full content.
	List(ctx context.Context) ([]*ContentItem, error)
}

// Publisher is a connector that takes files back: a directory, or a repository
// on a forge. The server's delivery to repositories is its caller.
type Publisher interface {
	// Publish writes the items' files to the external system.
	Publish(ctx context.Context, items []*ContentItem, opts PublishOptions) error
}
