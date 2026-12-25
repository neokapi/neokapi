package backend

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/passage"
)

// passageAnswer is what the Passage binding returns: the passage, or why it
// was refused.
type passageAnswer struct {
	Passage *passage.Passage `json:"passage,omitempty"`
	Error   *change.Error    `json:"error,omitempty"`
}

// Passage reads a place in a document of the project a tab has open, with the
// text around it and what a check finds there (host.App.Passage). request is a
// passage.Request, and the answer is JSON holding either "passage", a
// kapi.passage/v1, or "error", the refusal in the change contract's terms: a
// document or a block that has gone is a refusal, and no failure of the call.
func (a *App) Passage(tabID, request string) (string, error) {
	var q passage.Request
	if err := decodeStrict(request, &q); err != nil {
		return "", fmt.Errorf("passage request: %w", err)
	}
	op, err := a.projectOf(tabID)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), changeTimeout)
	defer cancel()
	// A check holds the engine it runs on, so each read of a passage has its
	// own and waits for no other check.
	p, err := a.newProjectEngine(op).Passage(ctx, op.Path, q)
	if err != nil {
		if e, ok := errors.AsType[*change.Error](err); ok && e != nil {
			return encodeChange(passageAnswer{Error: e})
		}
		return "", err
	}
	return encodeChange(passageAnswer{Passage: p})
}

// projectOf is the project a tab has open.
func (a *App) projectOf(tabID string) (*openProject, error) {
	op := a.getOpenProject(tabID)
	if op == nil {
		return nil, fmt.Errorf("project tab %q not found", tabID)
	}
	if op.Project == nil || op.Path == "" {
		return nil, errors.New("project has no kapi.yaml loaded")
	}
	return op, nil
}

// pictureAnswer is what the DocumentPicture binding returns: the picture as an
// address that holds it, or why it is not shown.
type pictureAnswer struct {
	URL   string        `json:"url,omitempty"`
	Error *change.Error `json:"error,omitempty"`
}

// DocumentPicture reads a picture that a document of the project a tab has open
// shows, by the id a passage gives it (host.App.Picture).
func (a *App) DocumentPicture(tabID, doc, id string) (string, error) {
	op, err := a.projectOf(tabID)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), changeTimeout)
	defer cancel()
	img, err := a.newProjectEngine(op).Picture(ctx, op.Path, doc, id)
	if err != nil {
		if e, ok := errors.AsType[*change.Error](err); ok && e != nil {
			return encodeChange(pictureAnswer{Error: e})
		}
		return "", err
	}
	return encodeChange(pictureAnswer{URL: "data:" + img.Type + ";base64," + base64.StdEncoding.EncodeToString(img.Data)})
}
