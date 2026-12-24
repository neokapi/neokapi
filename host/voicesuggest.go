package host

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/rulesview"
	"github.com/neokapi/neokapi/core/workspace"
)

// The suggestions a project's log holds that a person is asked about, and
// accepting the ones that edit a voice (core/rulesview/waiting.go).

// waitingIn reads which suggestions of a project a person is asked about. It
// opens the project's voice store only when a suggested edit of a voice waits.
func (a *App) waitingIn(ctx context.Context, key workspace.ProjectKey, records []contextop.Record) (rulesview.Waiting, error) {
	var voices rulesview.Voices
	if rulesview.AsksVoice(records, key) {
		w, err := a.ProjectorFor(ctx, key)
		if err != nil {
			return rulesview.Waiting{}, err
		}
		if store := voiceWriter(w); store != nil {
			if voices.Held, err = store.ListProfiles(ctx, ""); err != nil {
				return rulesview.Waiting{}, fmt.Errorf("read the project's voices: %w", err)
			}
		}
		ws, err := a.Workspace(ctx)
		if err != nil {
			return rulesview.Waiting{}, err
		}
		waiting, err := projector.WaitingVoice(ctx, ws, key)
		if err != nil {
			return rulesview.Waiting{}, fmt.Errorf("read the suggested voices: %w", err)
		}
		for _, s := range waiting {
			voices.Writes = append(voices.Writes, rulesview.VoiceWrite{ID: s.ID, At: s.At, Put: s.Put, Remove: s.Remove})
		}
	}
	return rulesview.WaitingIn(records, key, voices), nil
}

// waitingAnywhere is waitingIn for a list of every project in the workspace,
// where one project whose voices cannot be read must not take the numbers of
// the others with it: its suggested voice edits are then read as recorded.
func (a *App) waitingAnywhere(ctx context.Context, key workspace.ProjectKey, records []contextop.Record) rulesview.Waiting {
	waiting, err := a.waitingIn(ctx, key, records)
	if err != nil {
		return rulesview.WaitingIn(records, key, rulesview.Voices{})
	}
	return waiting
}

// suggestsWords reports a suggestion an answer about content can show: one that
// states a rule or a note. A record of where context came from suggests
// nothing, and an edit of a voice is asked about with what it changes, where a
// person decides.
func suggestsWords(r contextop.Record) bool {
	return !r.Provenance() && !r.VoiceWrite()
}

// waiting reads the suggestions of the session's project a person is asked
// about.
func (s *contextOpsSession) waiting(ctx context.Context) (rulesview.Waiting, error) {
	records, err := s.ledger.Records(ctx, contextop.Filter{Project: s.key})
	if err != nil {
		return rulesview.Waiting{}, err
	}
	return s.app.waitingIn(ctx, s.key, records)
}

// acceptVoice writes the voice as accepting a suggested edit leaves it, under
// the person who accepted it, and settles the suggested writes behind it.
func (s *contextOpsSession) acceptVoice(ctx context.Context, r contextop.Record, q *rulesview.VoiceQuestion) (string, error) {
	w, err := s.writer(ctx, r)
	if err != nil {
		return "", err
	}
	settles := q.Writes
	if len(settles) > 0 {
		w = w.With(projector.Origin{By: projector.OriginKeep, Cause: settles[0]})
		settles = settles[1:]
	}
	store := voiceWriter(w)
	if store == nil {
		return "", errNoVoiceStore
	}
	s.changed = true
	landed := ""
	switch {
	case q.After == nil:
		landed = fmt.Sprintf("the project's voices, without %q", q.Name)
		err = store.DeleteProfile(ctx, q.Held.ID)
	case q.Held == nil:
		landed = fmt.Sprintf("the voice %q, which is new", q.Name)
		after := *q.After
		err = store.CreateProfile(ctx, &after)
	default:
		landed = fmt.Sprintf("the voice %q", q.Name)
		after := *q.After
		err = store.UpdateProfile(ctx, &after)
	}
	if err != nil {
		return "", fmt.Errorf("write the voice %q: %w", q.Name, err)
	}
	return landed, s.dropVoiceWrites(ctx, settles)
}

// dropVoiceWrites sets suggested voice writes aside, for edits a person
// answered.
func (s *contextOpsSession) dropVoiceWrites(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	w, err := s.projector(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := w.DropSuggestedVoice(ctx, id); err != nil {
			return err
		}
	}
	return nil
}
