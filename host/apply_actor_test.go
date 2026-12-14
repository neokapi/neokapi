package host

import (
	"github.com/neokapi/neokapi/core/contextop/optypes"
)

// personApplies is a person applying a change-set from a terminal, the actor
// `kapi apply` stamps when the environment names no agent.
var personApplies = changeActor{Actor: optypes.Actor{Kind: optypes.ActorPerson}, Note: "applied with `kapi apply`"}
