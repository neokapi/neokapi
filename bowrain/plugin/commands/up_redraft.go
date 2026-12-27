package commands

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/bowrain/plugin/commands/output"
	"github.com/neokapi/neokapi/core/tool"
	"github.com/neokapi/neokapi/core/venue"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/project"
	bconn "github.com/neokapi/neokapi/host/venue/source"
	"github.com/spf13/cobra"
)

// projectSettingsReader reads the settings a person set on the project on
// the platform. Tests replace it.
var projectSettingsReader = func(ctx context.Context, proj *project.Project) (map[string]string, error) {
	conn, err := bconn.NewSourceConnector(ctx, app, proj, app.FormatReg)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	client := conn.Client()
	if client == nil {
		return nil, nil
	}
	meta, err := client.GetProjectMetadata(ctx)
	if err != nil {
		return nil, err
	}
	return meta.Properties, nil
}

// applyProjectRedraftPolicy hands a local run of a connected project the
// project's redraft_on_contract_change, so `kapi up --local` treats AI
// translations made with an older prompt the way the server does. --redraft
// wins, and then nothing is read. A setting that cannot be read leaves the
// question to the person at a terminal, and the run says so.
func applyProjectRedraftPolicy(cmd *cobra.Command, proj *project.Project) {
	if f := cmd.Flags().Lookup("redraft"); f != nil && f.Changed {
		return
	}
	props, err := projectSettingsReader(cmd.Context(), proj)
	if err != nil {
		if !app.Quiet {
			fmt.Fprintf(cmd.ErrOrStderr(), "Note: could not read the project's %s setting (%v), so kapi prompts you about AI translations made with an older prompt at a terminal and keeps them otherwise.\n",
				venue.PropertyRedraftOnContractChange, err)
		}
		return
	}
	policy, ok := venue.ParseRedraftPolicy(props[venue.PropertyRedraftOnContractChange])
	if !ok {
		return
	}
	app.SetRedraftPolicy(policy)
}

// serverRedraft reads --redraft for a server run, so a value the server would
// refuse is refused before anything is pushed.
func serverRedraft(cmd *cobra.Command) (string, error) {
	v, _ := cmd.Flags().GetString("redraft")
	switch tool.OlderPrompt(v) {
	case "", tool.OlderPromptKeep, tool.OlderPromptRedraft:
		return v, nil
	}
	return "", fmt.Errorf("--redraft takes keep or redraft, got %q", v)
}

// reportRunOlderPrompt says what the server did with --redraft: how many AI
// translations made with an older prompt it kept or translates again in this
// run. A server that predates --redraft answers nothing, and the run says the
// flag had no effect. Under --json it is one older_prompt record.
func reportRunOlderPrompt(cmd *cobra.Command, stream *output.NDJSONStream, redraft string, got *apiclient.ConvergenceRunOlderPrompt) {
	if redraft == "" {
		return
	}
	if stream != nil {
		rec := struct {
			Type     string `json:"type"`
			Decision string `json:"decision"`
			Count    int    `json:"count"`
			Applied  bool   `json:"applied"`
		}{Type: "older_prompt", Decision: redraft, Applied: got != nil}
		if got != nil {
			rec.Count = got.Count
		}
		stream.Emit(rec)
		return
	}
	if app != nil && app.Quiet {
		return
	}
	w := cmd.ErrOrStderr()
	switch {
	case got == nil:
		fmt.Fprintln(w, "Note: the server did not act on --redraft, because it predates the flag. "+
			"A project manager can decide on the project's Home page in Bowrain.")
	case got.Count == 0:
	case got.Decision == string(tool.OlderPromptRedraft):
		fmt.Fprintf(w, "%d AI translation(s) made with an older prompt are translated again.\n", got.Count)
	default:
		fmt.Fprintf(w, "Kept %d AI translation(s) made with an older prompt.\n", got.Count)
	}
}
