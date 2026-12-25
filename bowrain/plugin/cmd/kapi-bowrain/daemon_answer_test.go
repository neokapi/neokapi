package main

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/neokapi/neokapi/bowrain/plugin/commands"
	pb "github.com/neokapi/neokapi/core/plugin/proto/v1"
	"github.com/neokapi/neokapi/host"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
	"github.com/neokapi/neokapi/host/venue/source"
)

// A workspace at another address answers the call with the line to change, and
// without the step the push was at. A kapi.yaml changed on both sides answers
// with the way out. Other errors come as they are.
func TestAnswerAlone(t *testing.T) {
	fail := func(err error) error {
		_, got := answerAlone(t.Context(), nil, nil, func(context.Context, any) (any, error) { return nil, err })
		return got
	}
	moved := &apiclient.WorkspaceMovedError{Address: "harbour", URL: "https://app.bowrain.cloud/harbour/p1"}
	st, _ := status.FromError(fail(fmt.Errorf("read the server's governance: %w", moved)))
	assert.Equal(t, codes.FailedPrecondition, st.Code())
	assert.Equal(t, moved.Error(), st.Message())

	both := &host.GovernanceConflictError{Commit: "0123456789abcdef"}
	st, _ = status.FromError(fail(both))
	assert.Equal(t, codes.FailedPrecondition, st.Code())
	assert.Equal(t, both.Error(), st.Message())

	other := errors.New("disk full")
	assert.Equal(t, other, fail(other))
}

// A push the server did not apply answers with its sentence alone, and carries
// the report `kapi push --json` prints.
func TestRefusedPush(t *testing.T) {
	err := &source.PushNotAppliedError{ID: "p1", Reason: "the settings in kapi.yaml were changed on the server"}
	rep := &commands.PushReport{Ingest: "failed", PushID: "p1", Reason: err.Reason, Stream: "main"}
	st, _ := status.FromError(refusedPush(err, rep))
	assert.Equal(t, codes.FailedPrecondition, st.Code())
	assert.Equal(t, err.Error(), st.Message())
	require.Len(t, st.Details(), 1)
	detail, ok := st.Details()[0].(*pb.PushResponse)
	require.True(t, ok)
	assert.JSONEq(t, `{"blocks_pushed":0,"word_count":0,"files_scanned":0,"stream":"main","ingest":"failed","push_id":"p1",`+
		`"reason":"the settings in kapi.yaml were changed on the server"}`, detail.GetReportJson())
}
