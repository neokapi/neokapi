package host

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"
)

// Who a command-line context operation is recorded as.
//
// The MCP tools state the actor themselves (host/mcp_grow.go). The command
// line has no such handle: `kapi context note` is the same command whether a
// person typed it or a coding agent ran it, and an operation that states no
// kind is recorded as a person.
//
// So the environment answers. A caller states the kind outright with
// KAPI_ACTOR. Otherwise a name or a session for an agent says that one is at
// work, and so does the marker variable an agent host exports to every command
// it runs.
//
// Reading a person as an agent costs a confirmation step; reading an agent as
// a person puts an unreviewed rule on the record with a person's standing. A
// marker therefore means agent. A person typing in an agent host's shell says
// so with KAPI_ACTOR=person, and the agent host is recorded on the actor
// (optypes.Actor.AgentHost) for a reviewer to see. The note stays what the
// person typed.
const (
	// EnvActor names the actor kind outright: "agent" or "person".
	EnvActor = "KAPI_ACTOR"
	// EnvAgentName is the agent's own name, for a host kapi does not recognise.
	// It fills optypes.Actor.Name, which `kapi context log --actor` matches.
	EnvAgentName = "KAPI_AGENT_NAME"
	// EnvAgentSession groups everything one agent run records, so a person can
	// read it back and review it together.
	EnvAgentSession = "KAPI_AGENT_SESSION"
)

// AgentHostMarker is one coding-agent host kapi recognises from the
// environment.
//
// The table is data, and a row joins it after somebody has seen the variable in
// that host's own shell rather than in its documentation. A row that names a
// host wrongly attributes a person's work to an agent, so a guess costs more
// here than a missing row does: an unrecognised host is covered by the KAPI_
// variables.
type AgentHostMarker struct {
	// Name is what an operation records as the agent's name.
	Name string
	// Marker is the variable the host exports to every command it runs. Its
	// presence is what says an agent is driving this one.
	Marker string
	// Session is a variable the host exports that holds still across one run of
	// it and differs between runs. Empty where a host exports none, and the
	// session is then derived from the host's own process.
	Session string
}

// agentHostMarkers is the table itself.
var agentHostMarkers = []AgentHostMarker{
	{Name: "claude-code", Marker: "CLAUDECODE", Session: "CLAUDE_CODE_SESSION_ID"},
	{Name: "codex", Marker: "CODEX_SESSION_ID", Session: "CODEX_SESSION_ID"},
}

// AgentHostMarkers returns every host kapi recognises from the environment.
func AgentHostMarkers() []AgentHostMarker {
	out := make([]AgentHostMarker, len(agentHostMarkers))
	copy(out, agentHostMarkers)
	return out
}

// ResolvedActor is who a command-line call is recorded as, and what the answer
// rested on.
type ResolvedActor struct {
	// Actor is the answer, ready to ride on a request.
	Actor optypes.Actor
	// Host is the agent host the environment named, empty when none did.
	Host string
	// PersonOverride reports that KAPI_ACTOR asked for a person under a host
	// the environment names.
	PersonOverride bool
}

// ResolveCommandActor answers who a command-line context operation belongs to,
// reading the environment through getenv.
//
// An unreadable KAPI_ACTOR is an error rather than a fallback: a typo that
// silently recorded an agent's work as a person's would be the very confusion
// the variable exists to settle.
func ResolveCommandActor(getenv func(string) string) (ResolvedActor, error) {
	agentHost := detectAgentHost(getenv)
	switch strings.ToLower(strings.TrimSpace(getenv(EnvActor))) {
	case string(optypes.ActorPerson):
		// A person in an agent host's shell: the host is recorded on the
		// actor, beside the note and never inside it.
		return ResolvedActor{
			Actor:          optypes.Actor{Kind: optypes.ActorPerson, AgentHost: agentHost.Name},
			Host:           agentHost.Name,
			PersonOverride: agentHost.Name != "",
		}, nil
	case string(optypes.ActorAgent):
		return ResolvedActor{Actor: agentActor(getenv, agentHost), Host: agentHost.Name}, nil
	case "":
		named := strings.TrimSpace(getenv(EnvAgentName)) != "" || strings.TrimSpace(getenv(EnvAgentSession)) != ""
		if agentHost.Name == "" && !named {
			return ResolvedActor{Actor: optypes.Actor{Kind: optypes.ActorPerson}}, nil
		}
		return ResolvedActor{Actor: agentActor(getenv, agentHost), Host: agentHost.Name}, nil
	default:
		return ResolvedActor{}, fmt.Errorf("%s takes %q or %q, not %q",
			EnvActor, optypes.ActorAgent, optypes.ActorPerson, getenv(EnvActor))
	}
}

// detectAgentHost finds the first row of the table whose marker the
// environment sets. An empty value counts as unset, which is how a harness
// clears a marker it inherited.
func detectAgentHost(getenv func(string) string) AgentHostMarker {
	for _, row := range agentHostMarkers {
		if strings.TrimSpace(getenv(row.Marker)) != "" {
			return row
		}
	}
	return AgentHostMarker{}
}

// otherAgentMarkers are variables that further agents export to the commands
// they run. They are not in agentHostMarkers, because nothing is attributed to
// an agent on their account: they only stop kapi from asking a question that no
// person would read (AgentInEnvironment).
var otherAgentMarkers = []string{
	"AI_AGENT", "CURSOR_AGENT", "GEMINI_CLI", "CODEX_SANDBOX", "OPENCODE", "AUGMENT_AGENT",
}

// AgentInEnvironment reports whether an agent runs this command, as far as the
// environment shows: a host in the table, one of the variables that further
// agents export, or a KAPI_ variable that names an agent.
func AgentInEnvironment(getenv func(string) string) bool {
	if detectAgentHost(getenv).Name != "" {
		return true
	}
	for _, name := range append([]string{EnvAgentName, EnvAgentSession}, otherAgentMarkers...) {
		if strings.TrimSpace(getenv(name)) != "" {
			return true
		}
	}
	return strings.EqualFold(strings.TrimSpace(getenv(EnvActor)), string(optypes.ActorAgent))
}

// agentActor builds the agent's identity: the name it goes by, and the session
// that groups one run of it.
func agentActor(getenv func(string) string, agentHost AgentHostMarker) optypes.Actor {
	name := strings.TrimSpace(getenv(EnvAgentName))
	if name == "" {
		name = agentHost.Name
	}
	return optypes.Actor{
		Kind:    optypes.ActorAgent,
		Name:    name,
		Session: agentSession(getenv, agentHost),
	}
}

// agentSession answers with the session one agent run records under, in three
// steps.
//
//	$KAPI_AGENT_SESSION       the run's own id, used as given
//	the host's session variable   the id that host calls this run
//	the host's process        a digest of the process that started the shell
//
// The last step is what a host with no session variable of its own falls back
// to, and AgentRunSession explains how it holds still across the separate kapi
// processes of one run.
func agentSession(getenv func(string) string, agentHost AgentHostMarker) string {
	if session := strings.TrimSpace(getenv(EnvAgentSession)); session != "" {
		return session
	}
	if agentHost.Session != "" {
		if session := strings.TrimSpace(getenv(agentHost.Session)); session != "" {
			return session
		}
	}
	return AgentRunSession()
}

// ActAs fixes who this App records context operations as, in place of the
// environment. A desktop app is the person's own surface: the person at the
// keyboard is the one acting, whatever shell launched the app, so an agent
// host's marker inherited from that shell must not turn their decisions into
// an assistant's and have the policy refuse them. A person actor with no name
// is named from version control the way a command line's is.
func (a *App) ActAs(actor optypes.Actor) {
	a.actingActor = &actor
}

// commandActor answers who a request that states no actor belongs to.
//
// While this process serves an MCP client, that is the client's agent, whatever
// the environment says: a tool that forgets to name the agent must not record its
// write as a person's.
//
// Inside a `go test` binary the environment is not consulted unless KAPI_ACTOR
// names the kind: a suite run from a coding agent's shell inherits that host's
// marker, and every operation a test recorded would read as the agent.
// ResolveCommandActor takes its environment as an argument, so the table is
// tested directly.
func (a *App) commandActor() (ResolvedActor, error) {
	if a.actingActor != nil {
		resolved := ResolvedActor{Actor: *a.actingActor}
		if resolved.Actor.Kind == optypes.ActorPerson && resolved.Actor.Name == "" {
			resolved.Actor.Name = vcsPersonName()
		}
		return resolved, nil
	}
	if a.servingMCP {
		agent := agentActor(os.Getenv, detectAgentHost(os.Getenv))
		agent.Session = MCPSessionID()
		return ResolvedActor{Actor: agent}, nil
	}
	if underTest() && os.Getenv(EnvActor) == "" {
		// A test binary names nobody unless its TestMain names a person
		// (SetTestCommandActor): a write that names nobody is refused.
		if a := testCommandActor.Load(); a != nil {
			return ResolvedActor{Actor: *a}, nil
		}
		return ResolvedActor{Actor: optypes.Actor{Kind: optypes.ActorPerson}}, nil
	}
	resolved, err := ResolveCommandActor(os.Getenv)
	if err != nil {
		return resolved, err
	}
	if resolved.Actor.Kind == optypes.ActorPerson && resolved.Actor.Name == "" {
		resolved.Actor.Name = vcsPersonName()
	}
	return resolved, nil
}

// agentRunning reports an agent driving this process: it serves an MCP
// client, the actor resolves to an agent, or an agent host's marker is set
// beside KAPI_ACTOR=person, which does not make an agent's answer a person's.
// An assistant that runs kapi with none of the variables is not detected.
func (a *App) agentRunning() bool {
	if a.servingMCP {
		return true
	}
	actor, err := a.commandActor()
	return err != nil || actor.Actor.Kind == optypes.ActorAgent || actor.PersonOverride
}

// testCommandActor is who a test binary's requests that state no actor
// belong to (SetTestCommandActor).
var testCommandActor atomic.Pointer[optypes.Actor]

// SetTestCommandActor names the actor a test binary's requests that state no
// actor belong to, in place of nobody. A test package whose tests write
// context as the person at the keyboard calls it from TestMain. It has no
// effect outside a test binary.
func SetTestCommandActor(actor optypes.Actor) {
	testCommandActor.Store(&actor)
}

// TestPerson is the person ActAsTestPerson names.
var TestPerson = optypes.Actor{Kind: optypes.ActorPerson, Name: "test-person"}

// ActAsTestPerson names TestPerson as who a test binary's requests that
// state no actor belong to (SetTestCommandActor), as a command on a machine
// with a version-control identity names its person.
func ActAsTestPerson() { SetTestCommandActor(TestPerson) }

// Who the person is.
//
// Two people on two machines of one team are two actors: what one of them
// kept reads on the other's machine as kept by that person, and `kapi context
// log --actor` tells them apart. The person's version-control identity names
// them, read once per process, because it is the identity every commit they
// make in the project already carries. A machine that configures none names
// them by their account on the machine. A person with no name names nobody,
// and the checkout's admission refuses what nobody writes.
var (
	vcsPersonOnce sync.Once
	vcsPerson     string
)

// accountName names the person by their account on the machine: its user
// name, else the name the environment gives, else the numeric user id, as a
// container that runs under an id with no account entry has nothing else.
// Empty where the platform has no account at all.
func accountName() string {
	if u, err := user.Current(); err == nil && strings.TrimSpace(u.Username) != "" {
		return strings.TrimSpace(u.Username)
	}
	for _, key := range []string{"USER", "LOGNAME", "USERNAME"} {
		if name := strings.TrimSpace(os.Getenv(key)); name != "" {
			return name
		}
	}
	if uid := os.Getuid(); uid >= 0 {
		return "uid " + strconv.Itoa(uid)
	}
	return ""
}

// vcsPersonName is the person's configured identity, empty when none is set.
func vcsPersonName() string {
	vcsPersonOnce.Do(func() {
		// Reading a config value is instant; the bound keeps a wedged tool from
		// holding a command that only wanted a name.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		vcsPerson = PersonName(func(key string) string {
			out, err := exec.CommandContext(ctx, vcsBinary, "config", "--get", key).Output()
			if err != nil {
				return ""
			}
			return string(out)
		})
		if vcsPerson == "" {
			vcsPerson = accountName()
		}
	})
	return vcsPerson
}

// vcsBinary is the version-control tool whose configuration names the person.
const vcsBinary = "git"

// PersonName is the name a person's operations are recorded under, read from
// their version-control configuration through config: the email, which is
// what tells two people apart, and the name when no email is configured.
func PersonName(config func(key string) string) string {
	if email := strings.TrimSpace(config("user.email")); email != "" {
		return email
	}
	return strings.TrimSpace(config("user.name"))
}
