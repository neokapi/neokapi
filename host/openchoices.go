package host

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/venue/connector"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// Two people can change one field of a term or a voice, neither having seen
// what the other wrote (projector.OpenChoices). A person chooses one version,
// here or by writing the field again, and a push waits until then.

// ContextConflicts returns the terms and the voices of the project at root for
// which somebody has to choose a version. It names who wrote the other version
// where the entry of the log does; NamedContextConflicts asks the backend too.
func (a *App) ContextConflicts(ctx context.Context, root string) ([]connector.ContextConflict, error) {
	w, err := a.Projector(ctx, root)
	if err != nil {
		return nil, err
	}
	return conflictsOf(ctx, w)
}

func conflictsOf(ctx context.Context, w *projector.Projector) ([]connector.ContextConflict, error) {
	open, err := w.OpenChoices(ctx)
	if err != nil {
		return nil, fmt.Errorf("read what two people changed: %w", err)
	}
	var out []connector.ContextConflict
	for _, c := range open {
		out = append(out, contextConflict(c))
	}
	return out, nil
}

// entryAuthors is a remote that knows which member sent an entry of the log.
type entryAuthors interface {
	Authors(ctx context.Context, entries []string) (map[string]string, error)
}

// NamedContextConflicts is ContextConflicts for a command that talks to the
// project's backend: who wrote the other version is the name the backend knows
// the member under. A backend that doesn't answer leaves what the entries say.
// projectPath is the project's folder or its recipe.
func (a *App) NamedContextConflicts(ctx context.Context, projectPath string) ([]connector.ContextConflict, error) {
	layout, err := project.LayoutFor(projectPath)
	if err != nil {
		return nil, err
	}
	conflicts, err := a.ContextConflicts(ctx, layout.Root)
	if err != nil || len(conflicts) == 0 {
		return nil, err
	}
	info, err := resolveBackend(layout)
	if err != nil {
		return nil, err
	}
	if remote, err := openRemote(ctx, info); err == nil {
		nameAuthors(ctx, remote, conflicts)
	}
	return conflicts, nil
}

func nameAuthors(ctx context.Context, remote workspace.Remote, conflicts []connector.ContextConflict) {
	named, ok := remote.(entryAuthors)
	if !ok {
		return
	}
	var entries []string
	for _, c := range conflicts {
		for _, f := range c.Fields {
			if f.Theirs.Entry != "" && !slices.Contains(entries, f.Theirs.Entry) {
				entries = append(entries, f.Theirs.Entry)
			}
		}
	}
	if len(entries) == 0 {
		return
	}
	authors, err := named.Authors(ctx, entries)
	if err != nil {
		return
	}
	for _, c := range conflicts {
		for i := range c.Fields {
			by := &c.Fields[i].Theirs
			by.By = cmp.Or(authors[by.Entry], by.By)
		}
	}
}

// RefuseOpenChoices is a *connector.BothChangedError while somebody has to
// choose between two versions in the project. Everything that sends the
// project's log asks it first.
func (a *App) RefuseOpenChoices(ctx context.Context, projectPath string) error {
	open, err := a.NamedContextConflicts(ctx, projectPath)
	if err != nil {
		return err
	}
	if len(open) > 0 {
		return &connector.BothChangedError{Conflicts: open}
	}
	return nil
}

// AskAgain reads the project's log once more when the server refused a push
// because another member saved after this machine had read it. It returns the
// choice that now is this member's (*connector.BothChangedError), and any other
// refusal as it is.
func (a *App) AskAgain(ctx context.Context, projectPath string, refused error) error {
	if !apiclient.IsBothChanged(refused) {
		return refused
	}
	if _, err := a.PullProjectContext(ctx, projectPath); err != nil {
		return fmt.Errorf("%w\nThe project's context couldn't be read again: %w", refused, err)
	}
	if err := a.RefuseOpenChoices(ctx, projectPath); err != nil {
		return err
	}
	return refused
}

// contextConflict is an open choice as a report shows it.
func contextConflict(c projector.OpenChoice) connector.ContextConflict {
	out := connector.ContextConflict{Kind: connector.ConflictTerm, ID: c.ID, Name: c.Name, Removed: string(c.Removed)}
	if c.Log == projector.KindVoice {
		out.Kind = connector.ConflictVoice
	}
	for _, f := range c.Fields {
		out.Fields = append(out.Fields, connector.ConflictField{
			Field: f.Change.Field, Key: f.Change.Key,
			Yours:  connector.ConflictVersion{Entry: f.Entry, Value: f.Change.Now},
			Theirs: connector.ConflictVersion{Entry: f.TheirEntry, Value: f.Theirs, By: f.TheirAuthor},
		})
	}
	return out
}

// ContextSettled is a conflict somebody chose a version of.
type ContextSettled struct {
	connector.ContextConflict
	// Side is the version chosen: "yours" or "theirs".
	Side string `json:"side"`
}

// line says what the choice did.
func (s ContextSettled) line() string {
	side := "your version"
	if s.Side == connector.SideTheirs {
		side = "their version"
	}
	return fmt.Sprintf("Kept %s of the %s %q. The others receive it with the next kapi push.", side, s.Kind, s.Name)
}

// errPersonChooses refuses an agent's or a tool's choice between two versions.
var errPersonChooses = errors.New("two people wrote these versions, so a person chooses between them: run kapi context review in a terminal")

// chooseOpen settles every conflict that the entry id names is a side of, with
// that side's version, or the one of them that is about the record of. It
// returns none when id names no such entry.
func (s *contextOpsSession) chooseOpen(ctx context.Context, stated optypes.Actor, id, of string) ([]ContextSettled, error) {
	w, err := s.projector(ctx)
	if err != nil {
		return nil, err
	}
	open, err := w.OpenChoices(ctx)
	if err != nil {
		return nil, err
	}
	typed := workspace.NormalizeOpIDPrefix(id)
	named := map[string]bool{}
	type choice struct {
		projector.OpenChoice
		side projector.Side
	}
	var chosen []choice
	for _, c := range open {
		if of != "" && c.ID != of {
			continue
		}
		for _, side := range []projector.Side{projector.SideYours, projector.SideTheirs} {
			for _, entry := range c.Entries(side) {
				if typed != "" && strings.HasPrefix(entry, typed) {
					named[entry] = true
					chosen = append(chosen, choice{c, side})
					break
				}
			}
		}
	}
	if len(named) == 0 {
		return nil, nil
	}
	if len(named) > 1 {
		return nil, fmt.Errorf("%q names more than one entry: type more of the id", id)
	}
	actor, _, err := s.actorFor(ctx, stated, "")
	if err != nil {
		return nil, err
	}
	if actor.Kind != optypes.ActorPerson {
		return nil, errPersonChooses
	}
	ctx = contextop.WithActor(ctx, actor)
	s.changed = true
	out := make([]ContextSettled, 0, len(chosen))
	for _, c := range chosen {
		if err := w.With(projector.Origin{By: "choose"}).Choose(ctx, c.OpenChoice, c.side); err != nil {
			return out, fmt.Errorf("choose a version of %q: %w", c.Name, err)
		}
		out = append(out, ContextSettled{ContextConflict: contextConflict(c.OpenChoice), Side: string(c.side)})
	}
	return out, nil
}
