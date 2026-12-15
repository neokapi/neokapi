package observe

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Circuit-breaker and outbound-dependency series. The "dependency" label is a
// breaker name from bowrain/resilience: a bounded, code-declared identifier
// such as "ai:bedrock" or "connector:figma", never a workspace, URL, or job ID.
var (
	// BreakerState is the current position of each dependency's circuit:
	// 0 = closed, 1 = half-open, 2 = open. Ordered by severity so max() over
	// instances answers "is anything tripped anywhere".
	// PromQL: max by (dependency) (bowrain_dependency_breaker_state)
	// Alert:  max by (dependency) (bowrain_dependency_breaker_state) == 2
	BreakerState = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "bowrain",
			Subsystem: "dependency",
			Name:      "breaker_state",
			Help:      "Circuit breaker state per dependency (0=closed, 1=half-open, 2=open).",
		},
		[]string{"dependency", "kind"},
	)

	// BreakerTransitionsTotal counts state changes. A high open→half-open→open
	// rate means the dependency is flapping rather than down.
	// PromQL: rate(bowrain_dependency_breaker_transitions_total{to="open"}[15m])
	BreakerTransitionsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "bowrain",
			Subsystem: "dependency",
			Name:      "breaker_transitions_total",
			Help:      "Circuit breaker state transitions by dependency and direction.",
		},
		[]string{"dependency", "kind", "from", "to"},
	)

	// BreakerRejectionsTotal counts calls short-circuited without being
	// attempted. This is the load an open breaker is shedding, and the number to
	// quote when explaining why work was deferred rather than run.
	// PromQL: rate(bowrain_dependency_breaker_rejections_total[5m])
	BreakerRejectionsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "bowrain",
			Subsystem: "dependency",
			Name:      "breaker_rejections_total",
			Help:      "Calls rejected without being attempted because the circuit was open.",
		},
		[]string{"dependency", "kind"},
	)

	// DependencyCallsTotal counts attempted outbound calls by outcome:
	// success | failure (upstream trouble, counts toward tripping) |
	// rejected_upstream (the dependency answered with a permanent refusal) |
	// ignored (caller cancelled or caller-side fault) | rejected (open circuit).
	// PromQL: sum by (dependency) (rate(bowrain_dependency_calls_total{outcome="failure"}[5m]))
	DependencyCallsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "bowrain",
			Subsystem: "dependency",
			Name:      "calls_total",
			Help:      "Outbound dependency calls by dependency and outcome.",
		},
		[]string{"dependency", "kind", "outcome"},
	)

	// DependencyCallDuration measures outbound call latency. Rejections are not
	// observed here: they took no upstream time and would flatten the quantiles.
	// PromQL: histogram_quantile(0.99, rate(bowrain_dependency_call_duration_seconds_bucket[5m]))
	DependencyCallDuration = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "bowrain",
			Subsystem: "dependency",
			Name:      "call_duration_seconds",
			Help:      "Outbound dependency call duration in seconds.",
			// LLM calls run to tens of seconds, so the default buckets (which
			// top out at 10s) would put every AI call in +Inf.
			Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 20, 30, 60, 120},
		},
		[]string{"dependency", "kind"},
	)

	// JobsDeferredTotal counts jobs parked because a dependency was known-down.
	// A deferral is not a retry: it costs the job no attempt budget, so this
	// series is how an outage's cost shows up as waiting rather than failures.
	// PromQL: rate(bowrain_jobs_deferred_total[5m])
	JobsDeferredTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "bowrain",
			Subsystem: "jobs",
			Name:      "deferred_total",
			Help:      "Jobs deferred (requeued without consuming a retry attempt) because a dependency was unavailable.",
		},
		[]string{"queue", "dependency"},
	)

	// AIRateWaitSeconds is how long a model call waited for the shared rate
	// limit before it was sent: a request, token or concurrency budget of the
	// provider, or the pause a 429 opened. A burst shows up here as waiting
	// rather than as refusals from the provider.
	// PromQL: histogram_quantile(0.95, sum by (le, provider) (rate(bowrain_ai_rate_wait_seconds_bucket[5m])))
	AIRateWaitSeconds = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "bowrain",
			Subsystem: "ai_rate",
			Name:      "wait_seconds",
			Help:      "Time a model call waited for the shared provider rate limit before it was sent.",
			Buckets:   []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120},
		},
		[]string{"provider", "source"},
	)

	// AIRateThrottledTotal counts calls a provider answered 429 for a rate
	// limit (not an exhausted quota). Each one paused every caller of the
	// same provider key and was sent again.
	// PromQL: rate(bowrain_ai_rate_throttled_total[5m])
	AIRateThrottledTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "bowrain",
			Subsystem: "ai_rate",
			Name:      "throttled_total",
			Help:      "Model calls the provider refused with a rate limit, which paused the provider key and were sent again.",
		},
		[]string{"provider", "source"},
	)

	// EventsDroppedTotal counts events the in-process bus threw away because a
	// subscriber's buffer was full. It has no pending list and no redelivery,
	// so a drop here is permanent. This series is the only evidence it
	// happened, and a non-zero rate is the signal that the deployment has
	// outgrown the in-process bus and needs Redis.
	// PromQL: rate(bowrain_events_dropped_total[5m])
	EventsDroppedTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "bowrain",
			Subsystem: "events",
			Name:      "dropped_total",
			Help:      "Events dropped by the in-process event bus because a subscriber's buffer was full.",
		},
		[]string{"event_type"},
	)

	// EventsDeadLetteredTotal counts events a consumer group's handler on the
	// in-process bus still failed after every retry. Each is logged at error
	// level and reported to Sentry with the event's id; the event is not
	// delivered to that group.
	// PromQL: increase(bowrain_events_dead_lettered_total[1h]) > 0
	EventsDeadLetteredTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "bowrain",
			Subsystem: "events",
			Name:      "dead_lettered_total",
			Help:      "Events whose consumer-group handler on the in-process event bus failed after every retry.",
		},
		[]string{"group", "event_type"},
	)

	// EventStreamCapDroppedTotal counts entries the Redis event bus trimmed
	// from its stream at the hard cap, below the position of a consumer
	// group that had not read them. The bus otherwise trims only what every
	// group has read, so any increase means a group stopped reading and lost
	// events; the error log line names the group.
	// PromQL: increase(bowrain_events_stream_cap_dropped_total[1h]) > 0
	EventStreamCapDroppedTotal = promauto.NewCounter(
		prometheus.CounterOpts{
			Namespace: "bowrain",
			Subsystem: "events",
			Name:      "stream_cap_dropped_total",
			Help:      "Event stream entries trimmed at the hard cap before every consumer group had read them.",
		},
	)

	// EventStreamLength is the Redis event stream's length after the last
	// trim. It stays far below the hard cap (200,000) while every group
	// reads; each append also caps the stream there, and that drop is not
	// counted, so the alert is on the length approaching the cap.
	// PromQL: max(bowrain_events_stream_length)
	// Alert:  max(bowrain_events_stream_length) > 160000
	EventStreamLength = promauto.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "bowrain",
			Subsystem: "events",
			Name:      "stream_length",
			Help:      "Length of the Redis event stream after the last trim.",
		},
	)
)
