package server

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/applink"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
)

// tellProposers notifies each member who proposed a change to the source what
// became of it and who answered. proposals hold their outcome and are of one
// project. eventID is the bus event that announced the outcomes, empty for the
// decision of a request, so an event delivered again tells nobody twice.
// Nobody is told of their own answer, nor a member who may no longer open the
// text, and no notification quotes the content. A proposal names the member
// whose sign-in or token sent it, so one an assistant sent for somebody reaches
// that person. A tool's own identity names nobody to tell.
func (s *Server) tellProposers(by, eventID string, proposals ...*bstore.ProposedSourceChange) {
	if s.NotificationDispatcher == nil || len(proposals) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	proj, err := s.ContentStore.GetProject(ctx, proposals[0].ProjectID)
	if err != nil || proj == nil {
		slog.WarnContext(ctx, "source-proposal: reading the project failed; nobody is told of the answer",
			"project", proposals[0].ProjectID, "error", err)
		return
	}
	name, _ := s.memberName(ctx, by, map[string]string{})
	slug := s.workspaceSlugOf(ctx, proposals[0].WorkspaceID)

	var finders []string
	byFinder := map[string][]*bstore.ProposedSourceChange{}
	for _, p := range proposals {
		if p.FinderUser == "" || p.FinderUser == by || platauth.IsMachineIdentity(p.FinderUser) {
			continue
		}
		if byFinder[p.FinderUser] == nil {
			finders = append(finders, p.FinderUser)
		}
		byFinder[p.FinderUser] = append(byFinder[p.FinderUser], p)
	}
	for _, finder := range finders {
		if !s.mayOpenContent(ctx, proj, finder) {
			continue
		}
		answered := byFinder[finder]
		title, body := proposalAnswer(name, answered)
		if title == "" {
			slog.ErrorContext(ctx, "source-proposal: an answer has no words; the proposer is not told",
				"proposal", answered[0].ID, "status", answered[0].Status)
			continue
		}
		p, link := answered[0], ""
		if len(answered) == 1 {
			link = applink.Passage(slug, p.ProjectID, p.Stream, passage.At(p.ItemName, p.BlockID, model.EditionKey{}))
		} else {
			link = applink.Project(slug, p.ProjectID, p.Stream)
		}
		s.NotificationDispatcher.DispatchToUsers(ctx, []string{finder}, bstore.Notification{
			Type:          bstore.NotificationReviewCompleted,
			Title:         title,
			Body:          body,
			ProjectID:     p.ProjectID,
			LinkURL:       link,
			Category:      string(bstore.CategoryReview),
			ActorID:       by,
			ActorName:     name,
			Priority:      "normal",
			SourceEventID: eventID,
		})
	}
}

// proposalAnswer is the title and body that say what became of one member's
// proposals, which share an outcome. by is the shown name of who answered,
// empty when none is known.
func proposalAnswer(by string, answered []*bstore.ProposedSourceChange) (title, body string) {
	if by == "" {
		by = "Somebody"
	}
	p := answered[0]
	in := "the text"
	if p.ItemName != "" {
		in = p.ItemName
	}
	switch p.Status {
	case bstore.SourceProposalSettled:
		if n := len(answered); n > 1 {
			return fmt.Sprintf("%s wrote %d of the wordings you suggested", by, n), "They are in the text now."
		}
		return by + " wrote the wording you suggested", fmt.Sprintf("It is in %s now.", in)
	case bstore.SourceProposalApproved:
		return "Your suggested change was approved", fmt.Sprintf("%s approved your change to %s.", by, in)
	case bstore.SourceProposalRejected:
		body = fmt.Sprintf("%s rejected your change to %s.", by, in)
		if p.DecisionReason != "" {
			body += " " + p.DecisionReason
		}
		return "Your suggested change was rejected", body
	}
	return "", ""
}
