package functionrunner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"google.golang.org/protobuf/proto"

	"github.com/neokapi/neokapi/bowrain/observe"
	runnerv1 "github.com/neokapi/neokapi/bowrain/proto/functionrunner/v1"
)

// The variables the server and worker read. The infrastructure sets them
// (bowrain-infra modules/function-runner, composed in 40-services).
const (
	EnvEnabled = "BOWRAIN_FUNCTIONS_ENABLED"
	EnvURL     = "BOWRAIN_FUNCTIONS_RUNNER_URL"
	EnvToken   = "BOWRAIN_FUNCTIONS_RUNNER_TOKEN"
	// EnvPreviousToken is the token the runner still accepts while the
	// secret is rotated. Only the runner reads it.
	EnvPreviousToken = "BOWRAIN_FUNCTIONS_RUNNER_TOKEN_PREVIOUS"
	// EnvFunction names the runner's AWS Lambda function. When set, the
	// server and worker invoke it through the Lambda API, and EnvURL and
	// EnvToken are not used.
	EnvFunction = "BOWRAIN_FUNCTIONS_RUNNER_FUNCTION"
)

// Config is the server and worker side of the switch.
type Config struct {
	// Enabled says that hosted functions are on.
	Enabled bool
	// URL is the runner's base address, such as http://host:8090.
	URL string
	// Token is sent as a bearer token on invoke requests. Required when
	// Enabled with a URL: the runner refuses every invoke without it.
	Token string
	// Function is the runner's Lambda function name or ARN. When set, it is
	// used instead of URL and Token.
	Function string
}

// Target names where the runner is, for logs.
func (c Config) Target() string {
	if c.Function != "" {
		return "lambda:" + c.Function
	}
	return c.URL
}

// Invoker is a runner client: over HTTP (Client) or AWS Lambda
// (LambdaClient).
type Invoker interface {
	Health(ctx context.Context) error
	Invoke(ctx context.Context, in *runnerv1.InvokeRequest) (*runnerv1.InvokeResponse, error)
}

// ConfigFromEnv reads the switch. An unparsable BOWRAIN_FUNCTIONS_ENABLED, or
// functions enabled with no usable runner URL or no token, is an error, so a
// deployment that turns functions on learns at start-up that it cannot use
// them.
func ConfigFromEnv() (Config, error) {
	cfg := Config{
		URL:      strings.TrimRight(strings.TrimSpace(os.Getenv(EnvURL)), "/"),
		Token:    os.Getenv(EnvToken),
		Function: strings.TrimSpace(os.Getenv(EnvFunction)),
	}
	if v := strings.TrimSpace(os.Getenv(EnvEnabled)); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return cfg, fmt.Errorf("invalid %s %q: %w", EnvEnabled, v, err)
		}
		cfg.Enabled = b
	}
	if !cfg.Enabled || cfg.Function != "" {
		return cfg, nil
	}
	if cfg.URL == "" {
		return cfg, fmt.Errorf("%s is true but %s is empty", EnvEnabled, EnvURL)
	}
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return cfg, fmt.Errorf("%s %q is not an http(s) URL", EnvURL, cfg.URL)
	}
	if cfg.Token == "" {
		return cfg, fmt.Errorf("%s is true but %s is empty; the runner refuses every invoke without it", EnvEnabled, EnvToken)
	}
	return cfg, nil
}

// Client calls a runner.
type Client struct {
	base  string
	token string
	http  *http.Client
}

// NewClient returns a client for the runner at baseURL. A nil httpClient
// takes one with a 60 second timeout.
func NewClient(baseURL, token string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 60 * time.Second}
	}
	return &Client{base: strings.TrimRight(baseURL, "/"), token: token, http: httpClient}
}

// Health asks the runner whether it accepts invocations.
func (c *Client) Health(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+HealthPath, nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("runner health answered %s", resp.Status)
	}
	return nil
}

// Invoke sends one request as it is.
func (c *Client) Invoke(ctx context.Context, in *runnerv1.InvokeRequest) (*runnerv1.InvokeResponse, error) {
	body, err := proto.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("encode invoke request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+InvokePath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", ContentType)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("read invoke response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("runner answered %s: %s", resp.Status, strings.TrimSpace(string(raw)))
	}
	out := &runnerv1.InvokeResponse{}
	if err := proto.Unmarshal(raw, out); err != nil {
		return nil, fmt.Errorf("decode invoke response: %w", err)
	}
	return out, nil
}

// InvokeModule runs wasm, sending only its digest first and the bytes when
// the runner does not hold the module. in.Module is set by this call.
func (c *Client) InvokeModule(ctx context.Context, in *runnerv1.InvokeRequest, wasm []byte) (*runnerv1.InvokeResponse, error) {
	in = proto.CloneOf(in)
	in.ProtocolVersion = runnerv1.ProtocolVersion_PROTOCOL_VERSION_1
	digest := Digest(wasm)
	in.Module = &runnerv1.Module{Digest: digest}
	resp, err := c.Invoke(ctx, in)
	if err != nil || resp.GetStatus() != runnerv1.Status_STATUS_MODULE_NOT_CACHED {
		return resp, err
	}
	in.Module.Wasm = wasm
	return c.Invoke(ctx, in)
}

// ProbeStatus is what the last health probe found.
type ProbeStatus struct {
	// Status is "unconfigured" when functions are off, "pending" before the
	// first probe, then "up" or "down".
	Status    string
	Error     string
	LatencyMs int64
	CheckedAt time.Time
}

// Probe checks the runner's health at start-up and then periodically, logs
// every change, and holds the last result for readiness reports.
type Probe struct {
	cfg      Config
	client   Invoker
	interval time.Duration
	log      *slog.Logger

	configErr error

	mu   sync.RWMutex
	last ProbeStatus
}

// NewProbe returns a probe for cfg. With functions off it reports
// "unconfigured" and never calls anything.
func NewProbe(cfg Config, interval time.Duration, logger *slog.Logger) *Probe {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	if logger == nil {
		logger = slog.Default()
	}
	p := &Probe{cfg: cfg, interval: interval, log: logger, last: ProbeStatus{Status: "unconfigured"}}
	if !cfg.Enabled {
		return p
	}
	p.last = ProbeStatus{Status: "pending"}
	if cfg.Function == "" {
		p.client = NewClient(cfg.URL, cfg.Token, &http.Client{Timeout: 5 * time.Second})
		return p
	}
	awsCfg, err := awsconfig.LoadDefaultConfig(context.Background())
	if err != nil {
		p.configErr = fmt.Errorf("load AWS configuration for the runner function: %w", err)
		p.last = ProbeStatus{Status: "down", Error: p.configErr.Error(), CheckedAt: time.Now()}
		return p
	}
	// Invocations are not retried by the SDK: a retried invoke would run the
	// function twice.
	api := lambda.NewFromConfig(awsCfg, func(o *lambda.Options) { o.RetryMaxAttempts = 1 })
	p.client = NewLambdaClient(api, cfg.Function, nil)
	return p
}

// ProbeFromEnv builds the probe the server and worker run. A configuration
// error does not stop the process: functions are not yet used by any request,
// so the probe reports "down" with the error, and Run logs it.
func ProbeFromEnv(logger *slog.Logger) *Probe {
	cfg, err := ConfigFromEnv()
	if err != nil {
		p := NewProbe(Config{}, 0, logger)
		p.configErr = err
		p.last = ProbeStatus{Status: "down", Error: err.Error(), CheckedAt: time.Now()}
		return p
	}
	return NewProbe(cfg, 0, logger)
}

// Client returns the runner client, nil when functions are off.
func (p *Probe) Client() Invoker { return p.client }

// Status returns the last probe result.
func (p *Probe) Status() ProbeStatus {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.last
}

// Run probes now and then every interval until ctx ends. With functions off
// it logs that once and returns.
func (p *Probe) Run(ctx context.Context) {
	if p.configErr != nil {
		p.log.Error("hosted functions are misconfigured; the runner is not probed", "error", p.configErr)
		return
	}
	if !p.cfg.Enabled {
		p.log.Info("hosted functions are off", "env", EnvEnabled)
		return
	}
	p.log.Info("hosted functions are on; probing the runner", "runner", p.cfg.Target(), "interval", p.interval.String())
	t := time.NewTicker(p.interval)
	defer t.Stop()
	for {
		_ = observe.Contain(ctx, "function runner probe", func() error {
			p.Check(ctx)
			return nil
		})
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Check probes once and records the result. The first result and every
// change are logged.
func (p *Probe) Check(ctx context.Context) ProbeStatus {
	if !p.cfg.Enabled || p.client == nil {
		return p.Status()
	}
	start := time.Now()
	err := p.client.Health(ctx)
	if err != nil && errors.Is(ctx.Err(), context.Canceled) {
		return p.Status()
	}
	st := ProbeStatus{Status: "up", LatencyMs: time.Since(start).Milliseconds(), CheckedAt: time.Now()}
	if err != nil {
		st.Status, st.Error = "down", err.Error()
	}
	p.mu.Lock()
	prev := p.last
	p.last = st
	p.mu.Unlock()
	if prev.Status != st.Status {
		if st.Status == "up" {
			p.log.Info("function runner is up", "runner", p.cfg.Target(), "latency_ms", st.LatencyMs)
		} else {
			p.log.Error("function runner is down", "runner", p.cfg.Target(), "error", st.Error)
		}
	}
	return st
}
