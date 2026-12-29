package mcp

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/model"
)

// registerTermsTools registers terminology management MCP tools.
func (s *MCPServer) registerTermsTools() {
	addTool(s, &mcp.Tool{
		Name:        "term_search",
		Description: "Search the workspace terms store for matching terms.",
	}, s.handleTermSearch)

	addTool(s, &mcp.Tool{
		Name:        "term_add",
		Description: "Add new term entries to the workspace terms store.",
	}, s.handleTermAdd)
}

type termSearchInput struct {
	WorkspaceID string `json:"workspace_id" jsonschema:"the workspace ID"`
	Query       string `json:"query" jsonschema:"search query for terms"`
	Locale      string `json:"locale,omitempty" jsonschema:"optional locale filter"`
	Limit       int    `json:"limit,omitempty" jsonschema:"max results (default 10)"`
}
type termSearchOutput struct {
	Terms []termResult `json:"terms"`
	Total int          `json:"total"`
}
type termResult struct {
	Term       string `json:"term"`
	Definition string `json:"definition,omitempty"`
	Locale     string `json:"locale"`
	ConceptID  string `json:"concept_id"`
}

func (s *MCPServer) handleTermSearch(ctx context.Context, req *mcp.CallToolRequest, input termSearchInput) (*mcp.CallToolResult, termSearchOutput, error) {
	if s.tbResolver == nil {
		return nil, termSearchOutput{}, refusal.New("this server has no terms store")
	}
	if input.Query == "" {
		return nil, termSearchOutput{}, refusal.New("query is required")
	}
	ctx, err := s.authorizeWorkspace(ctx, toolCall(req, "term_search"), input.WorkspaceID)
	if err != nil {
		return nil, termSearchOutput{}, err
	}

	tb, err := s.termsInView(ctx, input.WorkspaceID, "")
	if err != nil {
		return nil, termSearchOutput{}, err
	}

	limit := input.Limit
	if limit <= 0 {
		limit = 10
	}

	concepts, total, err := tb.Search(ctx, input.Query, model.LocaleID(input.Locale), "", 0, limit)
	if err != nil {
		return nil, termSearchOutput{}, fmt.Errorf("search terms: %w", err)
	}

	var results []termResult
	for _, c := range concepts {
		for _, t := range c.Terms {
			if input.Locale != "" && string(t.Locale) != input.Locale {
				continue
			}
			results = append(results, termResult{
				Term:       t.Text,
				Definition: c.Definition,
				Locale:     string(t.Locale),
				ConceptID:  c.ID,
			})
		}
	}

	return nil, termSearchOutput{Terms: results, Total: total}, nil
}

type termAddInput struct {
	WorkspaceID string         `json:"workspace_id" jsonschema:"the workspace ID"`
	Terms       []termAddEntry `json:"terms" jsonschema:"terms to add"`
}
type termAddEntry struct {
	Term       string `json:"term" jsonschema:"the term text"`
	Definition string `json:"definition,omitempty" jsonschema:"term definition"`
	Locale     string `json:"locale" jsonschema:"language code for this term"`
	// DoNotTranslate marks a term that stays the same string in every language.
	// Creating such a concept is governed, so it is proposed for review.
	DoNotTranslate bool `json:"do_not_translate,omitempty" jsonschema:"keep the term verbatim in every language; the term is proposed for review in a change-set rather than added"`
}
type termAddOutput struct {
	Added int `json:"added"`
	// Suggested counts the terms recorded as suggestions: the caller may not
	// manage terms, so each waits until a person keeps it.
	Suggested int `json:"suggested,omitempty"`
	// Proposed counts the do-not-translate terms proposed for review, and
	// ChangeSetIDs names the change-sets that hold them.
	Proposed     int      `json:"proposed,omitempty"`
	ChangeSetIDs []string `json:"change_set_ids,omitempty"`
}

// ChangeSetProposer opens a submitted change-set for a governed change a tool
// cannot apply directly, such as a term kept verbatim in every language.
type ChangeSetProposer interface {
	ProposeConcept(ctx context.Context, workspaceID, actor string, concept termtypes.Concept) (changeSetID string, err error)
}

// WithChangeSetProposer lets the terms tools propose governed changes for
// review. Without it, a governed change is refused.
func WithChangeSetProposer(p ChangeSetProposer) Option {
	return func(s *MCPServer) { s.proposer = p }
}

func (s *MCPServer) handleTermAdd(ctx context.Context, req *mcp.CallToolRequest, input termAddInput) (*mcp.CallToolResult, termAddOutput, error) {
	if s.tbResolver == nil {
		return nil, termAddOutput{}, refusal.New("this server has no terms store")
	}
	if len(input.Terms) == 0 {
		return nil, termAddOutput{Added: 0}, nil
	}
	// Adding a concept writes the workspace's terms, as the concept route
	// does: admission judges it, and the caller is who writes. A caller who
	// may not manage terms adds each as a suggestion.
	ctx, err := s.authorizeWorkspace(ctx, toolCall(req, "term_add"), input.WorkspaceID)
	if err != nil {
		return nil, termAddOutput{}, err
	}

	tb, err := s.tbResolver.GetTB(input.WorkspaceID)
	if err != nil {
		return nil, termAddOutput{}, fmt.Errorf("get terms: %w", err)
	}

	var added, proposed []termtypes.Concept
	for _, t := range input.Terms {
		concept := termtypes.Concept{
			ID:         id.New(),
			Definition: t.Definition,
			Terms: []termtypes.Term{
				{
					Text:   t.Term,
					Locale: model.LocaleID(t.Locale),
					Status: model.TermApproved,
				},
			},
		}
		if t.DoNotTranslate {
			// A term kept verbatim in every language is a governed creation, so
			// it is proposed for review rather than added.
			if s.proposer == nil {
				return nil, termAddOutput{}, refusal.Newf("term %q: a do-not-translate term is proposed in a change-set, and this server cannot open one", t.Term)
			}
			concept.DoNotTranslate = true
			proposed = append(proposed, concept)
			continue
		}
		added = append(added, concept)
	}

	// The terms are one write: all of them, or none.
	judged, outcome := termslog.WithOutcome(ctx)
	if err := tb.CreateConcepts(judged, added); err != nil {
		return nil, termAddOutput{}, fmt.Errorf("add the terms: %w", err)
	}
	var out termAddOutput
	for _, concept := range added {
		if outcome.Waits(concept.ID) {
			out.Suggested++
		} else {
			out.Added++
		}
	}
	for i, concept := range proposed {
		csID, err := s.proposer.ProposeConcept(ctx, input.WorkspaceID, callerID(req), concept)
		if err != nil {
			term := concept.Terms[0].Text
			err = fmt.Errorf("propose term %q: %w", term, err)
			if done := len(added) + i; done > 0 {
				err = &stoppedPartway{
					says: fmt.Sprintf("%d of %d terms were added, suggested or proposed, and %q was not", done, len(input.Terms), term),
					next: "send it again, with the do_not_translate terms after it",
					err:  err,
				}
			}
			return nil, out, err
		}
		out.Proposed++
		out.ChangeSetIDs = append(out.ChangeSetIDs, csID)
	}
	return nil, out, nil
}
