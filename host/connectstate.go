package host

import (
	"context"

	"github.com/neokapi/neokapi/host/screens/screentypes"
)

// ConnectAllHosts lists every assistant kapi connect writes files for, in the
// order kapi connect lists them.
func ConnectAllHosts() []AgentHost {
	out := make([]AgentHost, 0, len(connectHostLabels))
	for _, l := range connectHostLabels {
		out = append(out, l.host)
	}
	return out
}

// State is the state of the assistant's own files, from a dry run of kapi
// connect:
//
//   - connected: every file is in place. A file a person changed is kept, so
//     it is in place.
//   - outdated: every file is in place, and at least one is kapi's own as an
//     older release wrote it, or for other settings of the project. Connecting
//     it again updates that file.
//   - not_connected: a file is missing, or an MCP configuration has no server
//     called kapi.
//
// A hook of the kapi Claude Code plugin counts as in place while it waits for a
// person, because enabling the plugin happens outside the project.
func (h ConnectHost) State() string {
	state := screentypes.AssistantConnected
	for _, f := range h.Files {
		switch {
		case f.Kind == ConnectHook && (f.Action == ConnectKept || f.Action == ConnectPending):
		case f.Action == ConnectKept:
		case f.outdated:
			state = screentypes.AssistantOutdated
		case f.refreshed:
		default:
			return screentypes.AssistantNotConnected
		}
	}
	return state
}

// AssistantState is one state for the assistants of the project at root:
// outdated when one of them is, connected when at least one is, and
// not_connected otherwise, which includes a project with no rules files. It
// writes nothing. A state it cannot read is not_connected.
func (a *App) AssistantState(ctx context.Context, recipe, root string) string {
	if !HasRulesFiles(root) {
		return screentypes.AssistantNotConnected
	}
	cmd := NewEnvCommand(ctx, "connect")
	cmd.Flags().String("project", recipe, "")
	res, err := a.ConnectHosts(ctx, cmd, ConnectOptions{Dir: root, Hosts: ConnectAllHosts(), HostsOnly: true})
	if err != nil {
		return screentypes.AssistantNotConnected
	}
	state := screentypes.AssistantNotConnected
	for _, h := range res.Hosts {
		switch h.State() {
		case screentypes.AssistantOutdated:
			return screentypes.AssistantOutdated
		case screentypes.AssistantConnected:
			state = screentypes.AssistantConnected
		}
	}
	return state
}
