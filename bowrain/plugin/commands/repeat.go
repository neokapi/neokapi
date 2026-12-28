package commands

import (
	"context"
	"fmt"
	"io"

	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// repeatPauses is how push, pull and up repeat their requests. A test sets
// shorter pauses than the defaults of the client.
var repeatPauses apiclient.Repeats

// RepeatRequests returns ctx for a push, a pull or an up, whose requests to
// the server are repeated while the server is away for a moment, and writes
// one line about it to w. A command that only reads for a person, such as
// status, does not use it: it shows at once that the server is away.
func RepeatRequests(ctx context.Context, w io.Writer) context.Context {
	r := repeatPauses
	r.Tell = func(line string) {
		if app == nil || !app.Quiet {
			fmt.Fprintln(w, line)
		}
	}
	return apiclient.WithRepeats(ctx, r)
}
