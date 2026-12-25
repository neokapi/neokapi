package contextop

import (
	"context"

	"github.com/neokapi/neokapi/core/contextop/optypes"
)

// A checkout's admission. A checkout has no member roles: whoever the surface
// names may write to its log and holds every permission there, so admission
// in a checkout comes down to PersonDecides. A person decides; an agent's or
// a tool's governed edit stands as a suggestion; a write that names nobody is
// refused.

// LocalAuthority is what a principal may do in a checkout: everything.
type LocalAuthority struct{}

// Writes implements Authority.
func (LocalAuthority) Writes() bool { return true }

// Holds implements Authority.
func (LocalAuthority) Holds(Need, Landing) bool { return true }

// Reaches implements Authority.
func (LocalAuthority) Reaches([]map[string]string, Landing) bool { return true }

// LocalPrincipal is the principal a checkout admits an append by. An actor
// with no kind, or a person with no name, names nobody: the principal is
// unattributed, and Admit refuses it.
func LocalPrincipal(actor optypes.Actor) AdmitPrincipal {
	if actor.Kind == optypes.ActorPerson && actor.Name == "" {
		actor = optypes.Actor{}
	}
	return AdmitPrincipal{Actor: actor, Authority: LocalAuthority{}}
}

type actorKey struct{}

// WithActor returns ctx naming the actor whose writes it carries. A
// checkout's log admits each append as this actor.
func WithActor(ctx context.Context, actor optypes.Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
}

// ActorFrom returns the actor ctx names (WithActor), and false when it names
// none.
func ActorFrom(ctx context.Context) (optypes.Actor, bool) {
	a, ok := ctx.Value(actorKey{}).(optypes.Actor)
	return a, ok && a.Kind != ""
}
