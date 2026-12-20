// Command function-runner runs hosted function modules for the Bowrain server
// and worker, one invocation per request, with no credentials of its own.
//
// It serves the protocol in bowrain/proto/functionrunner/v1:
//
//	GET  /healthz    200 while it accepts invocations
//	POST /v1/invoke  one invocation
//
// Its only outbound requests are the presigned blob and module URLs a
// request carries.
//
// On AWS Lambda (AWS_LAMBDA_RUNTIME_API is set) it serves Lambda events
// instead of HTTP: functionrunner.LambdaEvent in, LambdaResult out. Lambda
// authorizes every invocation, so no token is required; modules and compiled
// code are kept under /tmp for the life of the execution environment; a
// response over functionrunner.LambdaMaxPayload goes to the request's
// response slot. The port, concurrency and queue settings do not apply.
//
// Environment:
//
//	BOWRAIN_FUNCTION_RUNNER_PORT          listen port (default 8090)
//	BOWRAIN_FUNCTION_RUNNER_CONCURRENCY   invocations at once (default 2)
//	BOWRAIN_FUNCTION_RUNNER_MODULE_CACHE  compiled modules kept (default 4)
//	BOWRAIN_FUNCTION_RUNNER_QUEUE         requests admitted beyond those running (default 2)
//	BOWRAIN_FUNCTION_RUNNER_BLOB_HOSTS    comma-separated hosts blob URLs may name (required)
//	BOWRAIN_FUNCTIONS_RUNNER_TOKEN        bearer token every invoke must carry (required; a secret)
//	BOWRAIN_FUNCTIONS_RUNNER_TOKEN_PREVIOUS  a token also accepted while the secret is rotated
//	                                      (optional; a secret; ignored without the token)
//	BOWRAIN_FUNCTION_RUNNER_LOCAL         "true" on a developer's machine only: no token, http
//	                                      and private blob addresses allowed (default false)
//	BOWRAIN_LOG_FORMAT                    "json" for JSON logs
//
// Without the token or a blob host, and outside local mode, the runner
// starts, answers /healthz, and refuses every invoke with 503.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/aws/aws-lambda-go/lambda"

	"github.com/neokapi/neokapi/bowrain/functionrunner"
	"github.com/neokapi/neokapi/core/version"
)

func main() {
	var handler slog.Handler = slog.NewTextHandler(os.Stderr, nil)
	if os.Getenv("BOWRAIN_LOG_FORMAT") == "json" {
		handler = slog.NewJSONHandler(os.Stderr, nil)
	}
	slog.SetDefault(slog.New(handler).With("service", "function-runner"))

	if err := run(); err != nil {
		slog.Error("function runner failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	opts, port, err := optionsFromEnv()
	if err != nil {
		return err
	}
	if os.Getenv("AWS_LAMBDA_RUNTIME_API") != "" {
		return runLambda(opts)
	}
	runner := functionrunner.New(opts)
	opts = runner.Options()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Addr:              ":" + strconv.Itoa(port),
		Handler:           runner.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// A request body is at most opts.MaxRequestBytes; an invocation at
		// most the ceiling's timeout plus its blob transfers.
		ReadTimeout:  2 * time.Minute,
		WriteTimeout: 5 * time.Minute,
		IdleTimeout:  2 * time.Minute,
	}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", srv.Addr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	slog.Info("function runner listening",
		"addr", ln.Addr().String(),
		"version", version.Version, "commit", version.Commit,
		"concurrency", opts.Concurrency, "module_cache", opts.ModuleCache,
		"queue", opts.Queue, "blob_hosts", strings.Join(opts.URLs.Hosts, ","),
		"local", opts.Local, "token", opts.Token != "", "previous_token", opts.PreviousToken != "")
	if reason := runner.Refusal(); reason != "" {
		slog.Error("function runner refuses every invoke", "reason", reason)
	}
	if opts.Local {
		slog.Warn("function runner is in local mode: no token, http and private blob addresses are allowed")
	}

	select {
	case err := <-errCh:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}
	slog.Info("shutdown signal received; draining")
	runner.Drain()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("shutdown: %w", err)
	}
	runner.Close(shutdownCtx)
	slog.Info("function runner stopped")
	return nil
}

// lambdaModuleDir is where the runner keeps modules on Lambda. /tmp is the
// only writable path there, and lasts as long as the execution environment.
const lambdaModuleDir = "/tmp/function-runner"

// runLambda serves Lambda events until the environment is shut down.
func runLambda(opts functionrunner.Options) error {
	// The execution role's credentials are in the environment. The runner
	// makes no AWS call and needs none, so it removes them before it loads
	// any module.
	for _, name := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"} {
		_ = os.Unsetenv(name)
	}
	opts.InvokeAuthorized = true
	opts.Concurrency = 1
	opts.ModuleDir = lambdaModuleDir
	opts.MaxInlineResponse = functionrunner.LambdaMaxPayload
	runner := functionrunner.New(opts)
	opts = runner.Options()
	slog.Info("function runner serving Lambda events",
		"version", version.Version, "commit", version.Commit,
		"module_cache", opts.ModuleCache, "module_dir", opts.ModuleDir,
		"blob_hosts", strings.Join(opts.URLs.Hosts, ","))
	if reason := runner.Refusal(); reason != "" {
		slog.Error("function runner refuses every invoke", "reason", reason)
	}
	lambda.Start(runner.HandleLambda)
	return nil
}

func optionsFromEnv() (functionrunner.Options, int, error) {
	var opts functionrunner.Options
	port, err := intEnv("BOWRAIN_FUNCTION_RUNNER_PORT", 8090)
	if err != nil {
		return opts, 0, err
	}
	if opts.Concurrency, err = intEnv("BOWRAIN_FUNCTION_RUNNER_CONCURRENCY", 0); err != nil {
		return opts, 0, err
	}
	if opts.ModuleCache, err = intEnv("BOWRAIN_FUNCTION_RUNNER_MODULE_CACHE", 0); err != nil {
		return opts, 0, err
	}
	queue, err := intEnv("BOWRAIN_FUNCTION_RUNNER_QUEUE", -1)
	if err != nil {
		return opts, 0, err
	}
	switch queue {
	case -1: // unset: the default
	case 0:
		opts.Queue = -1 // none
	default:
		opts.Queue = queue
	}
	if opts.Local, err = boolEnv("BOWRAIN_FUNCTION_RUNNER_LOCAL"); err != nil {
		return opts, 0, err
	}
	for h := range strings.SplitSeq(os.Getenv("BOWRAIN_FUNCTION_RUNNER_BLOB_HOSTS"), ",") {
		if h = strings.TrimSpace(h); h != "" {
			opts.URLs.Hosts = append(opts.URLs.Hosts, h)
		}
	}
	opts.Token = os.Getenv(functionrunner.EnvToken)
	opts.PreviousToken = os.Getenv(functionrunner.EnvPreviousToken)
	return opts, port, nil
}

func intEnv(name string, def int) (int, error) {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid %s %q", name, v)
	}
	return n, nil
}

func boolEnv(name string) (bool, error) {
	v := strings.TrimSpace(os.Getenv(name))
	if v == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("invalid %s %q", name, v)
	}
	return b, nil
}
