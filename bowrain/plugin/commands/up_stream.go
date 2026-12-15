package commands

import (
	"context"
	"fmt"

	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// A connected `kapi up` converges a stream, and a stream can take more than
// one view of the server's reconciler to converge: a push that lands while a
// view works marks work the next view takes. So `up` follows the stream's
// views until no server works the stream, and reports what the stream still
// owes, from its state, beside the outcome of the view it watched.

// maxFollowedViews bounds how many views of the stream one `kapi up`
// follows after its own, so a stream marked again and again does not keep
// the command waiting for good.
const maxFollowedViews = 5

// nextView returns the stream's running view when it is not the one the
// command just watched, and nil when no server works the stream or when the
// server predates stream state.
func nextView(ctx context.Context, client *apiclient.Client, watched string) *apiclient.ConvergenceRun {
	st, err := client.GetConvergenceStream(ctx, "")
	if err != nil || st == nil || st.LatestRun == nil {
		return nil
	}
	if st.LatestRun.ID == watched || st.LatestRun.State != "running" {
		return nil
	}
	return st.LatestRun
}

// streamStateNow reads the state of the command's stream for the record,
// and nil from a server that predates stream state or when it cannot be
// read: the run's own state stands then.
func streamStateNow(ctx context.Context, client *apiclient.Client) *host.ServerStream {
	if client == nil {
		return nil
	}
	readCtx, cancel := context.WithTimeout(ctx, runStateDeadline)
	defer cancel()
	st, err := client.GetConvergenceStream(readCtx, "")
	if err != nil || st == nil {
		return nil
	}
	return toServerStream(st)
}

// toServerStream is a stream's state as the shared result carries it.
func toServerStream(st *apiclient.ConvergenceStream) *host.ServerStream {
	out := &host.ServerStream{
		Name:        st.Stream,
		State:       st.State,
		HoldReason:  st.HoldReason,
		Owed:        st.Work.NeedsWork,
		Held:        st.Work.Held,
		NeedsPerson: st.Work.NeedsPerson,
	}
	for _, l := range st.Languages {
		if l.State != "passed" {
			out.Behind = append(out.Behind, l.Locale)
		}
	}
	return out
}

// followingLine tells a person that the command follows another view of
// the stream.
func followingLine(next, watched string) string {
	return fmt.Sprintf("Run %s opened on the stream while run %s worked; following it.", runName(next), runName(watched))
}
