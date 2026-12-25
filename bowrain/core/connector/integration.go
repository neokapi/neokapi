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
	// NamesBlocksByKey says that each block's name is a key of the content, as
	// in a JSON catalog, and not its place.
	NamesBlocksByKey bool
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

// DocumentTranslation is one document of a project in one language, as a
// repository takes it. It says which text each translation was made for and
// holds no source text, so a file can be made only from the document, or the
// earlier translation, that the repository holds.
type DocumentTranslation struct {
	// Source is the document's path, and Path the path of its translation.
	Source string
	Path   string
	Format string
	Locale model.LocaleID
	// SourceLocale is the language the document is written in.
	SourceLocale model.LocaleID
	// Texts are all of the document's texts the project holds, in the order
	// the document reads, those with no translation to deliver included.
	Texts []TranslatedText
	// Ordered says that the project recorded that order. Without it, equal texts
	// are told apart by their names alone.
	Ordered bool
}

// TranslatedText is one text of a document, as the project identifies it, and
// its translation.
type TranslatedText struct {
	// Key is the text's durable key. ContentHash and ContextHash are what a
	// fresh read of the document is matched by (core/reconcile).
	Key         string
	ContentHash string
	ContextHash string
	// Codes are the inline codes the translation was made with, without the
	// words of the text (edit.CodesOnly). The hashes leave them out.
	Codes []model.Run
	// Name is the key a catalog holds the text under.
	Name string
	// Translation is empty for a text with none to deliver.
	Translation []model.Run
	// Current says that the translation is recorded as made or approved for the
	// text as the project holds it now.
	Current bool
}

// LeftOutReason says why a translation was not written to a repository, or
// not all of it.
type LeftOutReason string

const (
	// LeftOutNotHere: the repository holds neither the document nor its
	// translation. The document belongs to another repository, was uploaded,
	// or has been removed since.
	LeftOutNotHere LeftOutReason = "not_here"
	// LeftOutNeedsDocument: the repository holds the translation and not the
	// document, and a translation in this format can be made only from the
	// document.
	LeftOutNeedsDocument LeftOutReason = "needs_document"
	// LeftOutOtherText: the document of that name holds none of the texts
	// that were translated.
	LeftOutOtherText LeftOutReason = "other_text"
	// LeftOutOtherLanguage: the document, or the file the translation goes to,
	// holds translations into another language or says that it is for one.
	LeftOutOtherLanguage LeftOutReason = "other_language"
	// LeftOutUnreadable: the document can't be read, or its format can't be
	// written back into it.
	LeftOutUnreadable LeftOutReason = "unreadable"
	// LeftOutLink: the file is a symbolic link, or a directory on the way to
	// it is one, and a publish writes through none.
	LeftOutLink LeftOutReason = "link"
	// LeftOutPartly: the repository holds the translation and not the
	// document, and some texts were left as they are in it. The translation
	// has no entry for them, or theirs may be for an earlier text.
	LeftOutPartly LeftOutReason = "partly"
)

// LeftOut is a file a publish did not write, or not completely.
type LeftOut struct {
	Path   string
	Reason LeftOutReason
	// Texts is how many texts were left as they are (LeftOutPartly).
	Texts int
}

// PublishOutcome says what a publish did to the external system.
type PublishOutcome string

const (
	// PublishOpened wrote the files and opened the pull request.
	PublishOpened PublishOutcome = "opened"
	// PublishUpdated wrote the files, and updated the pull request of a
	// repository that had one open.
	PublishUpdated PublishOutcome = "updated"
	// PublishUnchanged found every translation there already, or none to
	// write, and left an open pull request alone.
	PublishUnchanged PublishOutcome = "unchanged"
)

// PublishReport says what a publish did.
type PublishReport struct {
	Outcome PublishOutcome
	// Files is how many files the publish added or changed.
	Files int
	// LeftOut are the translations it did not write, by path.
	LeftOut []LeftOut
}

// Publisher is a connector that takes translations back: a directory, or a
// repository on a forge. The server's delivery to repositories is its caller.
type Publisher interface {
	// Publish writes the translations to the external system, and reports the
	// ones it left out. An error means that the whole publish failed.
	Publish(ctx context.Context, docs []DocumentTranslation, opts PublishOptions) (PublishReport, error)
}
