package functionrunner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"google.golang.org/protobuf/proto"

	runnerv1 "github.com/neokapi/neokapi/bowrain/proto/functionrunner/v1"
)

// LambdaMaxPayload is the most encoded protobuf the runner puts in one
// Lambda payload. A synchronous invocation carries at most 6 MB each way, as
// JSON, and base64 makes bytes a third larger, so 4,000,000 bytes leave room
// for the envelope.
const LambdaMaxPayload = 4_000_000

// LambdaEvent is the payload of one invocation of the runner on AWS Lambda.
// Exactly one field is set.
type LambdaEvent struct {
	// Invoke is an encoded InvokeRequest. encoding/json carries it as base64.
	Invoke []byte `json:"invoke,omitempty"`
	// Health asks whether the runner accepts invocations.
	Health bool `json:"health,omitempty"`
}

// LambdaResult is the runner's answer on AWS Lambda.
type LambdaResult struct {
	// Response is an encoded InvokeResponse, for an Invoke event the runner
	// accepted.
	Response []byte `json:"response,omitempty"`
	// Refusal says why the runner refuses every invocation. Empty when it
	// accepts them.
	Refusal string `json:"refusal,omitempty"`
}

// HandleLambda answers one Lambda event. Lambda sends one event at a time to
// an execution environment, so it runs no admission queue. An error means
// the event could not be read; every outcome of an invocation is a status in
// the response.
func (r *Runner) HandleLambda(ctx context.Context, ev LambdaEvent) (LambdaResult, error) {
	if reason := r.Refusal(); reason != "" {
		return LambdaResult{Refusal: reason}, nil
	}
	if ev.Health {
		return LambdaResult{}, nil
	}
	if len(ev.Invoke) == 0 {
		return LambdaResult{}, errors.New("function runner: the event carries no request")
	}
	in := &runnerv1.InvokeRequest{}
	if err := proto.Unmarshal(ev.Invoke, in); err != nil {
		return LambdaResult{}, fmt.Errorf("function runner: unreadable request: %w", err)
	}
	out, err := proto.Marshal(r.Invoke(ctx, in))
	if err != nil {
		return LambdaResult{}, fmt.Errorf("function runner: encode response: %w", err)
	}
	return LambdaResult{Response: out}, nil
}

// LambdaAPI is the part of the AWS Lambda client the runner client uses.
type LambdaAPI interface {
	Invoke(ctx context.Context, in *lambda.InvokeInput, optFns ...func(*lambda.Options)) (*lambda.InvokeOutput, error)
}

// SpillReader reads back the object the caller presigned as a request's
// response slot, by the slot's id.
type SpillReader func(ctx context.Context, slotID string) ([]byte, error)

// LambdaClient calls the runner deployed as an AWS Lambda function.
type LambdaClient struct {
	api      LambdaAPI
	function string
	spill    SpillReader
}

// NewLambdaClient returns a client for the runner function, by name or ARN.
// spill reads a response the runner wrote to a response slot; nil makes such
// a response an error.
func NewLambdaClient(api LambdaAPI, function string, spill SpillReader) *LambdaClient {
	return &LambdaClient{api: api, function: function, spill: spill}
}

// Health asks the runner whether it accepts invocations.
func (c *LambdaClient) Health(ctx context.Context) error {
	res, err := c.call(ctx, LambdaEvent{Health: true})
	if err != nil {
		return err
	}
	if res.Refusal != "" {
		return fmt.Errorf("runner refuses invocations: %s", res.Refusal)
	}
	return nil
}

// Invoke sends one request. A request larger than LambdaMaxPayload is
// refused before it is sent: the module then has to travel by
// Module.get_url. A response the runner wrote to the response slot is read
// back with the client's SpillReader.
func (c *LambdaClient) Invoke(ctx context.Context, in *runnerv1.InvokeRequest) (*runnerv1.InvokeResponse, error) {
	body, err := proto.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("encode invoke request: %w", err)
	}
	if len(body) > LambdaMaxPayload {
		return nil, fmt.Errorf("invoke request is %d bytes, over the %d a Lambda payload carries; send the module by URL", len(body), LambdaMaxPayload)
	}
	res, err := c.call(ctx, LambdaEvent{Invoke: body})
	if err != nil {
		return nil, err
	}
	if res.Refusal != "" {
		return nil, fmt.Errorf("runner refuses invocations: %s", res.Refusal)
	}
	out := &runnerv1.InvokeResponse{}
	if err := proto.Unmarshal(res.Response, out); err != nil {
		return nil, fmt.Errorf("decode invoke response: %w", err)
	}
	if out.GetSpilledTo() == "" {
		return out, nil
	}
	if c.spill == nil {
		return nil, fmt.Errorf("the runner wrote its response to slot %q and the client has no spill reader", out.GetSpilledTo())
	}
	raw, err := c.spill(ctx, out.GetSpilledTo())
	if err != nil {
		return nil, fmt.Errorf("read spilled response: %w", err)
	}
	full := &runnerv1.InvokeResponse{}
	if err := proto.Unmarshal(raw, full); err != nil {
		return nil, fmt.Errorf("decode spilled response: %w", err)
	}
	return full, nil
}

// InvokeModuleURL runs the module named by digest. The runner uses the
// module it holds, or fetches it from getURL. in.Module is set by this call.
func (c *LambdaClient) InvokeModuleURL(ctx context.Context, in *runnerv1.InvokeRequest, digest, getURL string) (*runnerv1.InvokeResponse, error) {
	in = proto.CloneOf(in)
	in.ProtocolVersion = runnerv1.ProtocolVersion_PROTOCOL_VERSION_1
	in.Module = &runnerv1.Module{Digest: digest, GetUrl: getURL}
	return c.Invoke(ctx, in)
}

func (c *LambdaClient) call(ctx context.Context, ev LambdaEvent) (LambdaResult, error) {
	payload, err := json.Marshal(ev)
	if err != nil {
		return LambdaResult{}, err
	}
	out, err := c.api.Invoke(ctx, &lambda.InvokeInput{
		FunctionName:   aws.String(c.function),
		InvocationType: types.InvocationTypeRequestResponse,
		Payload:        payload,
	})
	if err != nil {
		return LambdaResult{}, fmt.Errorf("invoke runner function: %w", err)
	}
	if out.FunctionError != nil {
		return LambdaResult{}, fmt.Errorf("runner function failed (%s): %s", aws.ToString(out.FunctionError), strings.TrimSpace(string(out.Payload)))
	}
	var res LambdaResult
	if err := json.Unmarshal(out.Payload, &res); err != nil {
		return LambdaResult{}, fmt.Errorf("decode runner answer: %w", err)
	}
	return res, nil
}
