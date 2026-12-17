package observe

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"

	sentry "github.com/getsentry/sentry-go"
	"github.com/neokapi/neokapi/core/panics"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestContain(t *testing.T) {
	var logged bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	defer slog.SetDefault(prev)

	counter := PanicsContainedTotal.WithLabelValues("contain-test")
	before := testutil.ToFloat64(counter)
	boom := errors.New("boom")
	if err := Contain(t.Context(), "contain-test", func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("an error passes through, got %v", err)
	}
	if err := Contain(t.Context(), "contain-test", func() error { return context.Canceled }); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancellation passes through, got %v", err)
	}
	if logged.Len() != 0 {
		t.Fatalf("an ordinary error is the caller's to log, got %s", logged.String())
	}

	err := Contain(t.Context(), "contain-test", func() error { panic("lost") })
	caught, ok := errors.AsType[*panics.Error](err)
	if !ok || caught.Value != "lost" {
		t.Fatalf("a panic is returned as a *panics.Error, got %v", err)
	}
	if !bytes.Contains(logged.Bytes(), []byte("lost")) || !bytes.Contains(logged.Bytes(), []byte("contain_test.go")) {
		t.Fatalf("the log carries the value and the stack, got %s", logged.String())
	}
	if n := testutil.ToFloat64(counter) - before; n != 1 {
		t.Fatalf("one panic is counted, got %v", n)
	}
}

// The error tracker gets the stack of the code that panicked, under the
// correlation id the context carries.
func TestContain_ReportsTheStack(t *testing.T) {
	var sent []*sentry.Event
	prev := sentry.CurrentHub().Client()
	client, err := sentry.NewClient(sentry.ClientOptions{
		Dsn: "https://key@example.invalid/1",
		BeforeSend: func(ev *sentry.Event, _ *sentry.EventHint) *sentry.Event {
			sent = append(sent, ev)
			return nil // nothing leaves the test
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sentry.CurrentHub().BindClient(client)
	sentryEnabled = true
	defer func() {
		sentryEnabled = false
		sentry.CurrentHub().BindClient(prev)
	}()

	_ = Contain(WithRequestID(t.Context(), "job-9"), "contain-report-test", func() error { return outOfRange() })
	if len(sent) != 1 {
		t.Fatalf("one report, got %d", len(sent))
	}
	if sent[0].Tags["request_id"] != "job-9" || sent[0].Tags["work"] != "contain-report-test" {
		t.Fatalf("the report carries its tags, got %v", sent[0].Tags)
	}
	last := sent[0].Exception[len(sent[0].Exception)-1]
	if last.Stacktrace == nil || !slices.ContainsFunc(last.Stacktrace.Frames, func(f sentry.Frame) bool { return f.Function == "outOfRange" }) {
		t.Fatalf("the report names the function that panicked, got %+v", last.Stacktrace)
	}
}

func outOfRange() error { panic("index out of range") }
