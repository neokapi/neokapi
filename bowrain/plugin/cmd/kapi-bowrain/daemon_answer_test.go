package main

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// A workspace at another address answers the call with the line to change, and
// without the step the push was at. Other errors come as they are.
func TestAnswerAlone(t *testing.T) {
	fail := func(err error) error {
		_, got := answerAlone(t.Context(), nil, nil, func(context.Context, any) (any, error) { return nil, err })
		return got
	}
	moved := &apiclient.WorkspaceMovedError{Address: "harbour", URL: "https://app.bowrain.cloud/harbour/p1"}
	st, _ := status.FromError(fail(fmt.Errorf("read the server's governance: %w", moved)))
	assert.Equal(t, codes.FailedPrecondition, st.Code())
	assert.Equal(t, moved.Error(), st.Message())

	other := errors.New("disk full")
	assert.Equal(t, other, fail(other))
}
