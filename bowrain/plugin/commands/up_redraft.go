package commands

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/core/venue"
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
			fmt.Fprintf(cmd.ErrOrStderr(), "Note: could not read the project's %s setting (%v), so AI translations made with an older prompt are asked about at a terminal and kept otherwise.\n",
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
