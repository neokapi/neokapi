package functionrunner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	runnerv1 "github.com/neokapi/neokapi/bowrain/proto/functionrunner/v1"
)

// lambdaMaxJSON is the synchronous payload limit of AWS Lambda, each way.
const lambdaMaxJSON = 6 << 20

// fakeLambda stands in for the Lambda service: it carries each event as JSON
// to a runner's HandleLambda, as the service carries it to the runtime, and
// refuses payloads over the service's limit.
type fakeLambda struct {
	r        *Runner
	calls    int
	function string
}

func (f *fakeLambda) Invoke(ctx context.Context, in *lambda.InvokeInput, _ ...func(*lambda.Options)) (*lambda.InvokeOutput, error) {
	f.calls++
	f.function = aws.ToString(in.FunctionName)
	if len(in.Payload) > lambdaMaxJSON {
		return nil, errors.New("RequestEntityTooLargeException")
	}
	var ev LambdaEvent
	if err := json.Unmarshal(in.Payload, &ev); err != nil {
		return nil, errors.New("InvalidRequestContentException")
	}
	res, err := f.r.HandleLambda(ctx, ev)
	if err != nil {
		msg, _ := json.Marshal(map[string]string{"errorMessage": err.Error()})
		return &lambda.InvokeOutput{StatusCode: 200, FunctionError: aws.String("Unhandled"), Payload: msg}, nil
	}
	out, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	if len(out) > lambdaMaxJSON {
		return &lambda.InvokeOutput{StatusCode: 200, FunctionError: aws.String("Unhandled"), Payload: []byte(`{"errorMessage":"response too large"}`)}, nil
	}
	return &lambda.InvokeOutput{StatusCode: 200, Payload: out}, nil
}

func lambdaRunner(t *testing.T, opts Options) (*Runner, *fakeLambda) {
	t.Helper()
	opts.InvokeAuthorized = true
	r := New(opts)
	t.Cleanup(func() { r.Close(context.Background()) })
	return r, &fakeLambda{r: r}
}

func TestLambdaModuleByURLKeptOnDisk(t *testing.T) {
	t.Parallel()
	s3 := newFakeS3(t)
	s3.objects["modules/tiny.wasm"] = tinyModule
	dir := t.TempDir()
	_, api := lambdaRunner(t, Options{Local: true, ModuleCache: 1, ModuleDir: dir})
	client := NewLambdaClient(api, "bowrain-prod-function-runner", nil)
	digest := Digest(tinyModule)
	url := s3.presign(http.MethodGet, "modules/tiny.wasm")
	invoke := func(limits *runnerv1.Limits) *runnerv1.InvokeResponse {
		t.Helper()
		req := checkRequest("tiny", nil)
		req.Limits = limits
		resp, err := client.InvokeModuleURL(t.Context(), req, digest, url)
		require.NoError(t, err)
		// The tiny module returns without a response, which breaks the ABI.
		require.Equal(t, runnerv1.Status_STATUS_ABI, resp.GetStatus(), resp.GetError())
		return resp
	}
	gets := func() int {
		s3.mu.Lock()
		defer s3.mu.Unlock()
		return s3.gets
	}

	assert.False(t, invoke(nil).GetStats().GetModuleCached())
	assert.Equal(t, 1, gets(), "the first call fetches the module")
	assert.Equal(t, "bowrain-prod-function-runner", api.function)
	stored, err := os.ReadFile(filepath.Join(dir, "modules", strings.TrimPrefix(digest, "sha256:")+".wasm"))
	require.NoError(t, err)
	assert.Equal(t, tinyModule, stored)

	assert.True(t, invoke(nil).GetStats().GetModuleCached())
	// Another memory cap is another compiled entry, and with room for one it
	// evicts the first. The bytes come from disk, not from the URL.
	assert.False(t, invoke(&runnerv1.Limits{MemoryPages: 100}).GetStats().GetModuleCached())
	assert.False(t, invoke(nil).GetStats().GetModuleCached())
	assert.Equal(t, 1, gets(), "evicted modules are rebuilt from disk")
}

func TestLambdaModuleURLRefusals(t *testing.T) {
	t.Parallel()
	s3 := newFakeS3(t)
	s3.objects["modules/other.wasm"] = append([]byte(nil), tinyModule[:len(tinyModule)-1]...)
	_, api := lambdaRunner(t, Options{Local: true})
	client := NewLambdaClient(api, "runner", nil)
	digest := Digest(tinyModule)

	resp, err := client.InvokeModuleURL(t.Context(), checkRequest("tiny", nil), digest, s3.presign(http.MethodGet, "modules/other.wasm"))
	require.NoError(t, err)
	assert.Equal(t, runnerv1.Status_STATUS_BAD_REQUEST, resp.GetStatus())
	assert.Contains(t, resp.GetError(), "hash to")

	resp, err = client.InvokeModuleURL(t.Context(), checkRequest("tiny", nil), digest, s3.presign(http.MethodGet, "modules/missing.wasm"))
	require.NoError(t, err)
	assert.Equal(t, runnerv1.Status_STATUS_BLOB_TRANSFER, resp.GetStatus())
	assert.NotContains(t, resp.GetError(), "X-Amz-Signature", "a presigned URL never reaches a response")

	// Outside Local mode the module URL must name an allowed host.
	strict := New(Options{InvokeAuthorized: true, URLs: URLPolicy{Hosts: []string{"exchange.s3.eu-north-1.amazonaws.com"}}})
	t.Cleanup(func() { strict.Close(context.Background()) })
	in := checkRequest("tiny", nil)
	in.ProtocolVersion = runnerv1.ProtocolVersion_PROTOCOL_VERSION_1
	in.Module = &runnerv1.Module{Digest: digest, GetUrl: "https://elsewhere.example.com/tiny.wasm"}
	got := strict.Invoke(t.Context(), in)
	assert.Equal(t, runnerv1.Status_STATUS_BAD_REQUEST, got.GetStatus())
	assert.Contains(t, got.GetError(), "module URL")
}

func TestLambdaResponseSpill(t *testing.T) {
	t.Parallel()
	wasm := moduleBytes(t, namesModule)
	s3 := newFakeS3(t)
	s3.objects["modules/names.wasm"] = wasm
	_, api := lambdaRunner(t, Options{Local: true, MaxInlineResponse: 120})
	read := func(_ context.Context, slotID string) ([]byte, error) {
		s3.mu.Lock()
		defer s3.mu.Unlock()
		b, ok := s3.objects[slotID]
		if !ok {
			return nil, errors.New("no object")
		}
		return b, nil
	}
	client := NewLambdaClient(api, "runner", read)
	url := s3.presign(http.MethodGet, "modules/names.wasm")
	req := checkRequest("names", map[string]string{"names": "neokapi"},
		block("b1", "Install NeoKapi first."),
		block("b2", "NEOKAPI again."),
		block("b3", "Neokapi and neokapi."),
	)

	// Without a slot, an oversized response is a limit, not a truncation.
	resp, err := client.InvokeModuleURL(t.Context(), req, Digest(wasm), url)
	require.NoError(t, err)
	assert.Equal(t, runnerv1.Status_STATUS_LIMIT, resp.GetStatus())
	assert.Contains(t, resp.GetError(), "no response slot")
	assert.Empty(t, resp.GetFindings())

	req.ResponseSlot = &runnerv1.OutputSlot{Id: "responses/r1.pb", PutUrl: s3.presign(http.MethodPut, "responses/r1.pb")}
	resp, err = client.InvokeModuleURL(t.Context(), req, Digest(wasm), url)
	require.NoError(t, err)
	require.Equal(t, runnerv1.Status_STATUS_OK, resp.GetStatus(), resp.GetError())
	assert.Empty(t, resp.GetSpilledTo(), "the client returns the full response")
	require.Len(t, resp.GetFindings(), 3)
	assert.Equal(t, "b2", resp.GetFindings()[1].GetBlockId())
	assert.Contains(t, resp.GetLog(), "checked 3 blocks")

	// What the runner itself answered: the status and the slot, no findings.
	short, err := api.r.HandleLambda(t.Context(), LambdaEvent{Invoke: mustMarshal(t, withModule(req, Digest(wasm), url))})
	require.NoError(t, err)
	answer := &runnerv1.InvokeResponse{}
	require.NoError(t, proto.Unmarshal(short.Response, answer))
	assert.Equal(t, "responses/r1.pb", answer.GetSpilledTo())
	assert.Empty(t, answer.GetFindings())
	assert.Empty(t, answer.GetLog())
	assert.LessOrEqual(t, proto.Size(answer), 120)
}

func withModule(in *runnerv1.InvokeRequest, digest, url string) *runnerv1.InvokeRequest {
	in = proto.CloneOf(in)
	in.ProtocolVersion = runnerv1.ProtocolVersion_PROTOCOL_VERSION_1
	in.Module = &runnerv1.Module{Digest: digest, GetUrl: url}
	return in
}

func mustMarshal(t *testing.T, m proto.Message) []byte {
	t.Helper()
	b, err := proto.Marshal(m)
	require.NoError(t, err)
	return b
}

func TestLambdaHealthAndRefusal(t *testing.T) {
	t.Parallel()
	// Lambda authorizes the call, so no token is needed, but a blob host is.
	_, api := lambdaRunner(t, Options{})
	err := NewLambdaClient(api, "runner", nil).Health(t.Context())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no blob hosts")
	assert.NotContains(t, err.Error(), "no token")

	_, api = lambdaRunner(t, Options{URLs: URLPolicy{Hosts: []string{"exchange.s3.eu-north-1.amazonaws.com"}}})
	require.NoError(t, NewLambdaClient(api, "runner", nil).Health(t.Context()))

	// Without InvokeAuthorized the token is still required.
	plain := New(Options{URLs: URLPolicy{Hosts: []string{"exchange.s3.eu-north-1.amazonaws.com"}}})
	t.Cleanup(func() { plain.Close(context.Background()) })
	res, err := plain.HandleLambda(t.Context(), LambdaEvent{Health: true})
	require.NoError(t, err)
	assert.Contains(t, res.Refusal, "no token")
}

func TestLambdaClientRefusesOversizedRequests(t *testing.T) {
	t.Parallel()
	_, api := lambdaRunner(t, Options{Local: true})
	client := NewLambdaClient(api, "runner", nil)
	in := checkRequest("big", nil)
	in.ProtocolVersion = runnerv1.ProtocolVersion_PROTOCOL_VERSION_1
	big := make([]byte, LambdaMaxPayload)
	in.Module = &runnerv1.Module{Digest: Digest(big), Wasm: big}
	_, err := client.Invoke(t.Context(), in)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "send the module by URL")
	assert.Zero(t, api.calls, "nothing is sent")

	// The largest request the client sends fits the service's limit.
	in.Module.Wasm = big[:LambdaMaxPayload-200]
	in.Module.Digest = Digest(in.Module.Wasm)
	_, err = client.Invoke(t.Context(), in)
	require.NoError(t, err)
	assert.Equal(t, 1, api.calls)
}

func TestLambdaFunctionError(t *testing.T) {
	t.Parallel()
	_, api := lambdaRunner(t, Options{Local: true})
	client := NewLambdaClient(api, "runner", nil)
	_, err := client.call(t.Context(), LambdaEvent{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the event carries no request")
}

func TestConfigFromEnvLambda(t *testing.T) {
	t.Setenv(EnvEnabled, "true")
	t.Setenv(EnvURL, "")
	t.Setenv(EnvToken, "")
	t.Setenv(EnvFunction, " bowrain-prod-function-runner ")
	cfg, err := ConfigFromEnv()
	require.NoError(t, err, "a Lambda runner needs no URL or token")
	assert.Equal(t, "bowrain-prod-function-runner", cfg.Function)
	assert.Equal(t, "lambda:bowrain-prod-function-runner", cfg.Target())

	t.Setenv(EnvFunction, "")
	_, err = ConfigFromEnv()
	require.Error(t, err, "without a function, the URL is required again")
}
