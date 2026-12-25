package store

import (
	"context"

	"github.com/neokapi/neokapi/core/passage"
)

// DocumentLister is the optional capability that reads the documents of a
// stream a page at a time, with where the translations in each stand. It
// counts blocks in the database and reads none of them.
type DocumentLister interface {
	// ListDocuments reads the page of q, in the order of the paths shown.
	ListDocuments(ctx context.Context, q DocumentQuery) (DocumentPage, error)
	// CountStandings counts where the translations of items stand, by item and
	// language. An item with nothing written in a language has no entry for it.
	CountStandings(ctx context.Context, projectID, stream string, items, locales []string) (map[string]map[string]TranslationStandings, error)
}

// DocumentQuery asks for part of a stream's documents.
type DocumentQuery struct {
	ProjectID string
	Stream    string // empty is "main"
	// Collections keeps the documents of any of these collections, where ""
	// is the documents in none. Nil is every document.
	Collections []string
	// Words keeps the documents whose shown path has every one of these, in any
	// letter case.
	Words []string
	// Locale is the language Standing and DocumentPage.Counts are about.
	Locale string
	// Standing keeps the documents with a translation in Locale that stands so.
	Standing passage.Standing
	// SourceOnly are the collections with no target language. No translation of
	// their documents counts as missing or waiting.
	SourceOnly []string
	// Verdicts are the checks' verdicts that hold, which tell the translations
	// that fail one. Nil is none.
	Verdicts      *ShipGateQuery
	Limit, Offset int
}

// DocumentPage is part of a stream's documents.
type DocumentPage struct {
	Documents []DocumentRow
	// Total is how many documents the query keeps.
	Total int
	// Base is the folder every document the query keeps is in, with its
	// slash. Empty where they share none.
	Base string
	// Waiting is how many translations wait for a reviewer, by language, in
	// the documents of the query's collections and words.
	Waiting map[string]int
	// Counts are the texts of the same documents, by where their translations
	// into Locale stand. Zero without a Locale.
	Counts passage.Counts
}

// DocumentRow is one document.
type DocumentRow struct {
	// Name is the item's name, which addresses it.
	Name string `json:"name"`
	// Path is the path shown: the file the content was read from, or the name.
	Path         string `json:"path"`
	Format       string `json:"format"`
	CollectionID string `json:"collection_id"`
	// Texts are the blocks to translate, and Words are the words in them.
	Texts int `json:"texts"`
	Words int `json:"words"`
}

// TranslationStandings are the translations of one document into one language:
// how many texts have one, and how many of those wait for a reviewer or were
// rejected by one.
type TranslationStandings struct {
	Translated int
	Waiting    int
	Rejected   int
}
