package admission_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/admission"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/workspace"
)

// accounts answers for the ids the server holds an account for.
func accounts(ids ...string) admission.People {
	return func(_ context.Context, id string) (bool, error) {
		for _, have := range ids {
			if id == have {
				return true, nil
			}
		}
		return false, nil
	}
}

// observed records a term rule suggestion by actor and returns its op.
func observed(t *testing.T, actor contextop.Actor, term string) workspace.Op {
	t.Helper()
	log := &memLog{}
	_, err := contextop.NewLedger(log, nil).Append(t.Context(), contextop.Record{
		Project: key, Actor: actor, Kind: contextop.KindObserve,
		Subject: contextop.Subject{Kind: contextop.SubjectTerm, Term: &profile.TermRule{Term: term, Replacement: "use"}},
	})
	require.NoError(t, err)
	require.Len(t, log.ops, 1)
	return log.ops[0]
}

// A pushed operation recorded as another account's work is refused, and
// nothing of the push is stored: a person actor naming a colleague, or an
// agent or a tool recorded as running for one. The pusher's own name, a name
// no account answers to (the version-control name a checkout records), and
// an agent's or a tool's own name pass. The same operations through the
// server's own routes are not checked, and a push with no way to read
// accounts accepts no name but the pusher's.
func TestAdmit_APushedOperationIsNeverAnotherAccountsWork(t *testing.T) {
	people := accounts("ada", "grace")
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			ada := person(proj.ID, manage)
			for why, tc := range map[string]struct {
				actor   contextop.Actor
				people  admission.People
				pushed  bool
				refused bool
			}{
				"the pusher":                     {actor: contextop.Actor{Kind: contextop.ActorPerson, Name: "ada"}, people: people, pushed: true},
				"a version-control name":         {actor: contextop.Actor{Kind: contextop.ActorPerson, Name: "Ada Lovelace"}, people: people, pushed: true},
				"an unnamed person":              {actor: contextop.Actor{Kind: contextop.ActorPerson}, people: people, pushed: true},
				"an agent":                       {actor: contextop.Actor{Kind: contextop.ActorAgent, Name: "grace"}, people: people, pushed: true},
				"an agent for the pusher":        {actor: contextop.Actor{Kind: contextop.ActorAgent, Name: "claude", OnBehalfOf: "ada"}, people: people, pushed: true},
				"a colleague":                    {actor: contextop.Actor{Kind: contextop.ActorPerson, Name: "grace"}, people: people, pushed: true, refused: true},
				"a colleague with no kind":       {actor: contextop.Actor{Name: "grace"}, people: people, pushed: true, refused: true},
				"an agent for a colleague":       {actor: contextop.Actor{Kind: contextop.ActorAgent, Name: "claude", OnBehalfOf: "grace"}, people: people, pushed: true, refused: true},
				"a tool for a colleague":         {actor: contextop.Actor{Kind: contextop.ActorTool, Name: "ci", OnBehalfOf: "grace"}, people: people, pushed: true, refused: true},
				"a colleague through a route":    {actor: contextop.Actor{Kind: contextop.ActorPerson, Name: "grace"}, people: people},
				"any other name, reading nobody": {actor: contextop.Actor{Kind: contextop.ActorPerson, Name: "Ada Lovelace"}, pushed: true, refused: true},
				"the pusher, reading nobody":     {actor: contextop.Actor{Kind: contextop.ActorPerson, Name: "ada"}, pushed: true},
			} {
				t.Run(why, func(t *testing.T) {
					op := observed(t, tc.actor, "t-"+why)
					before, err := s.ListContextObjects(t.Context(), proj.ID, workspace.RemoteLogDir)
					require.NoError(t, err)
					_, err = admit(t, s, ada, proj, admission.Batch{Ops: []workspace.Op{op}, Pushed: tc.pushed, People: tc.people})
					if !tc.refused {
						require.NoError(t, err)
						return
					}
					var ae *contextop.AdmitError
					require.ErrorAs(t, err, &ae)
					assert.Equal(t, contextop.RefusedActor, ae.Reason)
					assert.Equal(t, op.ID, ae.Op)
					after, err := s.ListContextObjects(t.Context(), proj.ID, workspace.RemoteLogDir)
					require.NoError(t, err)
					assert.Equal(t, before, after, "a refused push stores nothing")
				})
			}
		})
	}
}

// An operation the project holds already arrives again as it was admitted:
// a checkout that pulled a colleague's operation pushes it back with its own,
// and the push is not refused for it.
func TestAdmit_AHeldOperationIsNotCheckedAgain(t *testing.T) {
	people := accounts("ada", "grace")
	for name, open := range backends(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			proj := project(t, s)
			theirs := observed(t, contextop.Actor{Kind: contextop.ActorPerson, Name: "grace"}, "theirs")
			grace := person(proj.ID, manage)
			grace.UserID = "grace"
			_, err := admit(t, s, grace, proj, admission.Batch{Ops: []workspace.Op{theirs}, Pushed: true, People: people})
			require.NoError(t, err)

			mine := observed(t, contextop.Actor{Kind: contextop.ActorPerson, Name: "ada"}, "mine")
			judged, err := admit(t, s, person(proj.ID, manage), proj, admission.Batch{Ops: []workspace.Op{theirs, mine}, Pushed: true, People: people})
			require.NoError(t, err)
			assert.Equal(t, []string{theirs.ID}, judged.Held)
		})
	}
}
