package server

import (
	"errors"
	"slices"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// The list of a stream's documents, with a column for each of a few languages.

const (
	// documentPageSize is how many documents an answer holds when the request
	// names no number, and maxDocumentPageSize is the most it holds.
	documentPageSize    = 50
	maxDocumentPageSize = 200
	// documentColumns is how many languages each document is counted in. A
	// project can have forty, and each costs a count over the page's texts.
	documentColumns = 5
	// maxDocumentWords is how many words a path is searched for.
	maxDocumentWords = 10
)

// documentsRequest asks for part of a stream's documents. What a person typed
// to find one travels in the body, as an address is logged.
type documentsRequest struct {
	// Collection is a collection's id, "" for the documents in none, and
	// absent for every document.
	Collection *string `json:"collection"`
	// Text keeps the documents whose path has each of its words.
	Text string `json:"text"`
	// Locale is the language shown first, whose texts are counted.
	Locale string `json:"locale"`
	// Standing keeps the documents with a text that stands so in Locale.
	Standing passage.Standing `json:"standing"`
	Limit    int              `json:"limit"`
	Offset   int              `json:"offset"`
}

// documentsResponse is a page of documents.
type documentsResponse struct {
	Documents []documentRow `json:"documents"`
	// Total is how many documents the request keeps.
	Total int `json:"total"`
	// Base is the folder all of them are in, with its slash.
	Base string `json:"base,omitempty"`
	// Languages are the project's, in the order they are shown. The one asked
	// for is first, then the reader's own, and the ones with work waiting come
	// before the rest. Columns are the ones each document is counted in.
	Languages []documentLanguage `json:"languages"`
	Columns   []string           `json:"columns"`
	// Counts are the texts of the documents of the collection and the words,
	// by where their translations stand in the language asked for.
	Counts *passage.Counts `json:"counts,omitempty"`
}

// documentLanguage is one of the project's languages, and how many
// translations into it wait for a reviewer.
type documentLanguage struct {
	Locale  string `json:"locale"`
	Waiting int    `json:"waiting"`
}

// documentRow is one document.
type documentRow struct {
	store.DocumentRow
	// Languages is where the document's translations stand, for each of the
	// answer's Columns. Absent for a document that is not translated.
	Languages map[string]documentStanding `json:"languages,omitempty"`
}

// documentStanding is how many of a document's texts stand how in a language.
type documentStanding struct {
	Untranslated int `json:"untranslated"`
	Waiting      int `json:"waiting"`
	Rejected     int `json:"rejected"`
}

// HandleReadDocuments answers with a page of a stream's documents, ordered by
// path, each with where its translations stand in up to five languages.
// It counts in the database and reads no text.
//
// POST /:ws/projects/:id/streams/:stream/documents/read
func (s *Server) HandleReadDocuments(c *echo.Context) error {
	proj, err := s.readProject(c)
	if proj == nil {
		return err
	}
	var req documentsRequest
	if ok, err := decodeReadBody(c, &req); !ok {
		return err
	}
	out, err := s.readDocuments(c, proj, unescapeParam(c.Param("stream")), req)
	return answerRead(c, out, err)
}

func (s *Server) readDocuments(c *echo.Context, proj *store.Project, stream string, req documentsRequest) (*documentsResponse, error) {
	ctx := c.Request().Context()
	lister, ok := store.Capability[store.DocumentLister](s.ContentStore)
	if !ok {
		return nil, errors.New("the content store lists no documents")
	}
	q := store.DocumentQuery{
		ProjectID: proj.ID, Stream: stream, Words: strings.Fields(req.Text), Standing: req.Standing,
		Limit: min(max(req.Limit, 0), maxDocumentPageSize), Offset: max(req.Offset, 0),
	}
	if q.Limit == 0 {
		q.Limit = documentPageSize
	}
	switch {
	case strings.ContainsRune(req.Text, 0) || len(q.Words) > maxDocumentWords:
		return nil, &change.Error{Code: change.CodeInvalid, Message: "text is at most ten words of a path"}
	case req.Standing != "" && !slices.Contains(passage.Standings(), req.Standing):
		return nil, &change.Error{Code: change.CodeInvalid, Message: "standing is untranslated, waiting, rejected or failing"}
	case req.Standing != "" && req.Locale == "":
		return nil, &change.Error{Code: change.CodeInvalid, Message: "how a text stands is asked of a language; name a locale"}
	}
	if req.Locale != "" {
		i := slices.IndexFunc(proj.TargetLanguages, func(l model.LocaleID) bool { return strings.EqualFold(string(l), req.Locale) })
		if i < 0 {
			return nil, &change.Error{Code: change.CodeNotFound, Message: "the project is not translated into that language"}
		}
		q.Locale = string(proj.TargetLanguages[i])
	}

	collections, err := s.ContentStore.ListCollections(ctx, proj.ID, stream)
	if err != nil {
		return nil, err
	}
	if req.Collection != nil {
		q.Collections = []string{*req.Collection}
	}
	for _, col := range collections {
		if col.SourceOnly() {
			q.SourceOnly = append(q.SourceOnly, col.ID)
		}
		// What is in no collection is kept in the default one.
		if col.IsDefault && req.Collection != nil && *req.Collection == "" {
			q.Collections = append(q.Collections, col.ID)
		}
	}
	if q.Locale != "" {
		if q.Verdicts, _, err = s.verdictsHeld(ctx, proj, stream, q.SourceOnly); err != nil {
			return nil, err
		}
	}
	page, err := lister.ListDocuments(ctx, q)
	if err != nil {
		return nil, err
	}

	out := &documentsResponse{Documents: []documentRow{}, Total: page.Total, Base: page.Base, Columns: []string{}}
	if q.Locale != "" {
		out.Counts = &page.Counts
	}
	if out.Languages, err = s.documentLanguages(c, proj, q.Locale, page.Waiting); err != nil {
		return nil, err
	}
	for _, l := range out.Languages[:min(len(out.Languages), documentColumns)] {
		out.Columns = append(out.Columns, l.Locale)
	}
	names := make([]string, len(page.Documents))
	for i, d := range page.Documents {
		names[i] = d.Name
	}
	stands, err := lister.CountStandings(ctx, proj.ID, stream, names, out.Columns)
	if err != nil {
		return nil, err
	}
	for _, d := range page.Documents {
		row := documentRow{DocumentRow: d}
		if !slices.Contains(q.SourceOnly, d.CollectionID) {
			row.Languages = map[string]documentStanding{}
			for _, l := range out.Columns {
				n := stands[d.Name][l]
				row.Languages[l] = documentStanding{Untranslated: d.Texts - n.Translated, Waiting: n.Waiting, Rejected: n.Rejected}
			}
		}
		out.Documents = append(out.Documents, row)
	}
	return out, nil
}

// documentLanguages orders the project's languages for the caller: the picked
// one, the ones they follow or are a member for, and the others. In each group
// the ones with work waiting come first, and a test language is always last.
func (s *Server) documentLanguages(c *echo.Context, proj *store.Project, picked string, waiting map[string]int) ([]documentLanguage, error) {
	userID, _ := c.Get("user_id").(string)
	theirs := []string{}
	langs := callerLanguages(c)
	for _, l := range proj.TargetLanguages {
		if len(langs) == 0 || slices.Contains(langs, string(l)) {
			theirs = append(theirs, string(l))
		}
	}
	theirs, _, err := s.followedLocales(c.Request().Context(), userID, proj.ID, theirs)
	if err != nil {
		return nil, err
	}
	rank := func(l documentLanguage) int {
		r := 0
		switch {
		case l.Locale == picked:
			return -1
		case slices.Contains(theirs, l.Locale):
		case locale.IsTest(model.LocaleID(l.Locale)):
			return 4
		default:
			r = 2
		}
		if l.Waiting == 0 {
			r++
		}
		return r
	}
	out := make([]documentLanguage, 0, len(proj.TargetLanguages))
	for _, l := range proj.TargetLanguages {
		out = append(out, documentLanguage{Locale: string(l), Waiting: waiting[string(l)]})
	}
	slices.SortStableFunc(out, func(a, b documentLanguage) int { return rank(a) - rank(b) })
	return out, nil
}
