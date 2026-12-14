package screens

import (
	"strings"

	"github.com/neokapi/neokapi/host/screens/screentypes"

	"github.com/neokapi/neokapi/core/contextop/optypes"
)

// ActorFrom shapes an actor for a screen. An actor with no kind is a person,
// and a name written "<client>@<host>" is split into its name and host.
func ActorFrom(a optypes.Actor) screentypes.ContextActorDTO {
	kind := string(a.Kind)
	if kind == "" {
		kind = string(optypes.ActorPerson)
	}
	out := screentypes.ContextActorDTO{Kind: kind, Name: a.Name, Session: a.Session, AgentHost: a.AgentHost}
	if name, host, found := strings.Cut(a.Name, "@"); found && name != "" && host != "" {
		out.Name, out.Host = name, host
	}
	return out
}
