package host

import (
	"testing"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// envOf is a getenv over a fixed set of variables.
func envOf(vars map[string]string) func(string) string {
	return func(key string) string { return vars[key] }
}

// TestAgentHostTableIsTheVerifiedOne pins the table. A row says that a variable
// in somebody's shell means an agent is driving the command, and a row added
// from documentation rather than from the host itself attributes a person's
// work to an agent. Changing this test is how a new row gets added, which is
// the point of pinning it.
func TestAgentHostTableIsTheVerifiedOne(t *testing.T) {
	assert.Equal(t, []AgentHostMarker{
		{Name: "claude-code", Marker: "CLAUDECODE", Session: "CLAUDE_CODE_SESSION_ID"},
		{Name: "codex", Marker: "CODEX_SESSION_ID", Session: "CODEX_SESSION_ID"},
	}, AgentHostMarkers())
}

// TestEveryAgentHostRowIsDetected drives one subtest per row, so a row cannot
// join the table without the behaviour being exercised.
func TestEveryAgentHostRowIsDetected(t *testing.T) {
	for _, row := range AgentHostMarkers() {
		t.Run(row.Name, func(t *testing.T) {
			resolved, err := ResolveCommandActor(envOf(map[string]string{
				row.Marker:  "1",
				row.Session: "run-of-" + row.Name,
			}))
			require.NoError(t, err)
			assert.Equal(t, optypes.ActorAgent, resolved.Actor.Kind)
			assert.Equal(t, row.Name, resolved.Actor.Name)
			assert.Equal(t, "run-of-"+row.Name, resolved.Actor.Session)
			assert.Equal(t, row.Name, resolved.Host)
			assert.False(t, resolved.PersonOverride)
		})

		t.Run(row.Name+" with no session of its own", func(t *testing.T) {
			if row.Marker == row.Session {
				t.Skip("this host's marker is its session, so it always names one")
			}
			resolved, err := ResolveCommandActor(envOf(map[string]string{row.Marker: "1"}))
			require.NoError(t, err)
			assert.Equal(t, optypes.ActorAgent, resolved.Actor.Kind)
			assert.Equal(t, AgentRunSession(), resolved.Actor.Session,
				"a host that names no session falls back to the one derived from its process")
		})

		t.Run(row.Name+" cleared", func(t *testing.T) {
			resolved, err := ResolveCommandActor(envOf(map[string]string{row.Marker: "  "}))
			require.NoError(t, err)
			assert.Equal(t, optypes.ActorPerson, resolved.Actor.Kind,
				"an empty marker is how a harness clears one it inherited")
		})
	}
}

func TestResolveCommandActor(t *testing.T) {
	cases := []struct {
		name         string
		env          map[string]string
		wantKind     optypes.ActorKind
		wantName     string
		wantSession  string
		wantHost     string
		wantOverride bool
	}{
		{
			name:     "a plain shell is a person",
			env:      map[string]string{},
			wantKind: optypes.ActorPerson,
		},
		{
			name: "an unrecognised host names itself",
			env: map[string]string{
				EnvActor:        "agent",
				EnvAgentName:    "some-assistant",
				EnvAgentSession: "run-7",
			},
			wantKind:    optypes.ActorAgent,
			wantName:    "some-assistant",
			wantSession: "run-7",
		},
		{
			name:        "a name for an agent says that one is at work",
			env:         map[string]string{EnvAgentName: "some-assistant"},
			wantKind:    optypes.ActorAgent,
			wantName:    "some-assistant",
			wantSession: AgentRunSession(),
		},
		{
			name:        "and so does a session",
			env:         map[string]string{EnvAgentSession: "run-7"},
			wantKind:    optypes.ActorAgent,
			wantSession: "run-7",
		},
		{
			name:     "a person says so beside a name for an agent",
			env:      map[string]string{EnvActor: "person", EnvAgentName: "some-assistant"},
			wantKind: optypes.ActorPerson,
		},
		{
			name:        "a declared agent that names nothing is still an agent",
			env:         map[string]string{EnvActor: "agent"},
			wantKind:    optypes.ActorAgent,
			wantSession: AgentRunSession(),
		},
		{
			name: "the caller's session wins over the host's",
			env: map[string]string{
				"CLAUDECODE":             "1",
				"CLAUDE_CODE_SESSION_ID": "the-host-id",
				EnvAgentSession:          "the-caller-id",
			},
			wantKind:    optypes.ActorAgent,
			wantName:    "claude-code",
			wantSession: "the-caller-id",
			wantHost:    "claude-code",
		},
		{
			name: "the caller's name wins over the host's",
			env: map[string]string{
				"CLAUDECODE":             "1",
				"CLAUDE_CODE_SESSION_ID": "the-host-id",
				EnvAgentName:             "a-subagent",
			},
			wantKind:    optypes.ActorAgent,
			wantName:    "a-subagent",
			wantSession: "the-host-id",
			wantHost:    "claude-code",
		},
		{
			name:     "a person says so where no host is detected",
			env:      map[string]string{EnvActor: "person"},
			wantKind: optypes.ActorPerson,
		},
		{
			name: "a person typing in an agent host's shell is on the record",
			env: map[string]string{
				"CLAUDECODE": "1",
				EnvActor:     "person",
			},
			wantKind:     optypes.ActorPerson,
			wantHost:     "claude-code",
			wantOverride: true,
		},
		{
			name:        "the value is read without regard to case or spacing",
			env:         map[string]string{EnvActor: "  Agent  ", EnvAgentSession: "run-9"},
			wantKind:    optypes.ActorAgent,
			wantSession: "run-9",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolved, err := ResolveCommandActor(envOf(tc.env))
			require.NoError(t, err)
			assert.Equal(t, tc.wantKind, resolved.Actor.Kind)
			assert.Equal(t, tc.wantName, resolved.Actor.Name)
			assert.Equal(t, tc.wantSession, resolved.Actor.Session)
			assert.Equal(t, tc.wantHost, resolved.Host)
			assert.Equal(t, tc.wantOverride, resolved.PersonOverride)
		})
	}
}

// TestUnreadableActorKindIsRefused: a typo that silently recorded an agent's
// work as a person's would be the confusion the variable exists to settle.
func TestUnreadableActorKindIsRefused(t *testing.T) {
	for _, value := range []string{"tool", "robot", "yes"} {
		t.Run(value, func(t *testing.T) {
			_, err := ResolveCommandActor(envOf(map[string]string{EnvActor: value}))
			require.Error(t, err)
			assert.Contains(t, err.Error(), EnvActor)
			assert.Contains(t, err.Error(), value)
		})
	}
}

// TestAPersonOverrideIsRecordedOnTheActor: the record says the operation
// claimed a person's rights under a host the environment named, on the actor
// and never inside the note.
func TestAPersonOverrideIsRecordedOnTheActor(t *testing.T) {
	under, err := ResolveCommandActor(envOf(map[string]string{EnvActor: "person", "CLAUDECODE": "1"}))
	require.NoError(t, err)
	assert.Equal(t, optypes.ActorPerson, under.Actor.Kind)
	assert.Equal(t, "claude-code", under.Actor.AgentHost)
	assert.Equal(t, "claude-code", changeActorOf(under.Actor).AgentHost, "the change service records it too")

	plain, err := ResolveCommandActor(envOf(map[string]string{EnvActor: "person"}))
	require.NoError(t, err)
	assert.Empty(t, plain.Actor.AgentHost)
}

// A machine with no version-control identity still names its person, by the
// account the command runs under, so what they decide is never unattributed.
func TestAccountName_NamesThePersonByTheirAccount(t *testing.T) {
	assert.NotEmpty(t, accountName())
}
