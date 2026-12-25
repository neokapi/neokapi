package server

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/labstack/echo/v5"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/model"
)

// BlockNoteResponse is the API response for a block note.
//
// A note is an annotation of type note on the block's own edition: a change set
// adds one with annotate ({"type": "note", "value": {"text": …}}) and removes
// one with unannotate by its id, through the stream's changes route. The
// server stamps who wrote it and when as it lands.
type BlockNoteResponse struct {
	ID      string `json:"id"`
	BlockID string `json:"blockId"`
	// Author is the writer's name, as their account gives it. It is empty for
	// someone who has left the workspace.
	Author    string `json:"author"`
	Text      string `json:"text"`
	CreatedAt string `json:"createdAt"`
	// Removable is true for the caller who may remove the note: whoever wrote
	// it, and a project manager.
	Removable bool `json:"removable,omitempty"`

	// authorID is the account that wrote the note, and empty for one kept in a
	// file.
	authorID string
}

// HandleListBlockNotes returns a block's notes, oldest first.
//
// GET /:ws/:id/blocks/:ref/:bid/notes
func (s *Server) HandleListBlockNotes(c *echo.Context) error {
	if err := s.requirePermission(c, platauth.PermViewContent); err != nil {
		return err
	}
	if s.ContentStore == nil {
		return c.JSON(http.StatusServiceUnavailable, ErrorResponse{Error: "editor not configured"})
	}
	sb, err := s.ContentStore.GetBlock(c.Request().Context(), projectParam(c), streamParam(c), c.Param("bid"))
	if err != nil {
		return notFoundOr(c, err, "block")
	}
	wsID, _ := c.Get("workspace_id").(string)
	userID, _ := c.Get("user_id").(string)
	notes := (&actorNames{s: s, workspaceID: wsID}).notes(c.Request().Context(), sb.Block)
	for i, n := range notes {
		notes[i].Removable = wroteNote(n.authorID, userID) || hasPermission(c, platauth.PermManageProject)
	}
	return c.JSON(http.StatusOK, notes)
}

// wroteNote reports whether the account userID wrote the note author names. A
// note kept in a file names no account.
func wroteNote(author, userID string) bool { return author != "" && author == userID }

// notes are the notes of b with each writer named.
func (n *actorNames) notes(ctx context.Context, b *model.Block) []BlockNoteResponse {
	out := blockNotes(b)
	for i := range out {
		out[i].Author = n.ofNote(ctx, out[i])
	}
	return out
}

// ofNote is who wrote a note. A note kept in a file belongs to no account and
// names its writer as the file does, and so does every note on a server
// without accounts. Any other is named by its account: the name stored with it
// can be an email address.
func (n *actorNames) ofNote(ctx context.Context, note BlockNoteResponse) string {
	if (note.authorID == "" || n.s.AuthStore == nil) && !strings.Contains(note.Author, "@") {
		return note.Author
	}
	return n.of(ctx, cmp.Or(note.authorID, note.Author))
}

// blockNotes reads the note annotations on b's own edition, oldest first, with
// the names stored in them.
func blockNotes(b *model.Block) []BlockNoteResponse {
	out := []BlockNoteResponse{}
	if b == nil {
		return out
	}
	o := b.OverlayOf(model.OverlayType(noteAnnotation))
	if o == nil {
		return out
	}
	for _, span := range o.Spans {
		out = append(out, BlockNoteResponse{
			ID:        span.ID,
			BlockID:   b.ID,
			Author:    span.Props[notePropAuthor],
			authorID:  span.Props[notePropAuthorID],
			Text:      noteText(span.Value),
			CreatedAt: span.Props[notePropCreated],
		})
	}
	slices.SortStableFunc(out, func(a, b BlockNoteResponse) int { return strings.Compare(a.CreatedAt, b.CreatedAt) })
	return out
}

// noteText is the text a note annotation carries.
func noteText(v model.Payload) string {
	switch n := v.(type) {
	case nil:
		return ""
	case *model.NoteAnnotation:
		return n.Text
	case *model.Notes:
		texts := make([]string, 0, len(n.Items))
		for _, item := range n.Items {
			if item != nil && item.Text != "" {
				texts = append(texts, item.Text)
			}
		}
		return strings.Join(texts, "\n")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	var body struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &body) == nil && body.Text != "" {
		return body.Text
	}
	if ra, ok := v.(*model.RawAnnotation); ok {
		if json.Unmarshal(ra.Body, &body) == nil {
			return body.Text
		}
	}
	return ""
}

// mentionPattern matches a mention: an @ that starts a word, and the email
// address of the person's account.
var mentionPattern = regexp.MustCompile(`(?:^|[^\w@.+-])@([\w.%+-]+@[\w-]+(?:\.[\w-]+)+)`)

// parseMentions reads the email addresses a note mentions people by, each once
// and in the order they appear. An address with no @ in front of it is part of
// the text and mentions nobody.
func parseMentions(text string) []string {
	var emails []string
	for _, m := range mentionPattern.FindAllStringSubmatch(text, -1) {
		if email := strings.ToLower(m[1]); !slices.Contains(emails, email) {
			emails = append(emails, email)
		}
	}
	return emails
}

// extractAuthor pulls the user name from the auth context if available.
func extractAuthor(c *echo.Context) string {
	if claims, ok := c.Get("user_claims").(map[string]any); ok {
		if name, ok := claims["name"].(string); ok {
			return name
		}
		if email, ok := claims["email"].(string); ok {
			return email
		}
	}
	return ""
}
