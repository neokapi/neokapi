package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/neokapi/neokapi/bowrain/billing"
	platagent "github.com/neokapi/neokapi/bowrain/core/agent"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/observe"
	"github.com/neokapi/neokapi/bowrain/service"
)

// AgentWorkerDeps holds dependencies for the agent job worker.
type AgentWorkerDeps struct {
	Queue        Queue                // job queue for bravo-jobs
	AgentStore   platagent.AgentStore // conversations + messages
	Pool         *service.AgentPool   // container lifecycle
	PubSub       *service.AgentPubSub // Redis pub/sub for SSE relay
	JWTSecret    string               // Bowrain JWT secret for creating MCP auth tokens
	BillingHooks *billing.UsageHooks  // optional; nil disables billing credit deduction
	QuotaStore   *QuotaStoreDB        // optional; nil disables runner usage recording
}

// RunAgentWorker runs the agent job processing loop.
// It dequeues agent job messages, spawns containers, streams responses,
// and publishes SSE events to Redis for the API server to relay.
func RunAgentWorker(ctx context.Context, deps *AgentWorkerDeps) error {
	slog.Info("Agent worker started")
	for {
		rawMsg, ack, _, err := deps.Queue.Dequeue(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Info("Agent worker: dequeue error", "error", err)
			sleepCtx(ctx, 2*time.Second)
			continue
		}

		// Named by the queue; an agent conversation id would aggregate nothing
		// and is the sort of identifier a transaction name must not carry.
		traceCtx, endTrace := observe.Transaction(ctx, "queue.task", "agent")
		agentErr := processAgentJob(traceCtx, deps, rawMsg)
		endTrace(agentErr)
		if err := agentErr; err != nil {
			slog.Info("Agent worker: job failed", "error", err)
			// Publish error to Redis so the client sees it.
			convID := extractConversationID(rawMsg)
			errData, _ := json.Marshal(service.ErrorData{Error: err.Error()})
			_ = deps.PubSub.Publish(ctx, convID, service.SSEEvent{
				Event: service.SSEError,
				Data:  errData,
			})
		}
		ack()
	}
}

func processAgentJob(ctx context.Context, deps *AgentWorkerDeps, rawMessage string) error {
	var job AgentJobMessage
	if err := json.Unmarshal([]byte(rawMessage), &job); err != nil {
		return fmt.Errorf("unmarshal agent job: %w", err)
	}

	slog.Info("agent worker: processing", "conversation_id", job.ConversationID, "user_id", job.UserID, "mode", job.Mode)
	// The job names the conversation's owner; every store call is keyed by it.
	owner := platagent.Owner{WorkspaceID: job.WorkspaceID, UserID: job.UserID}

	// Create a proper Bowrain JWT for MCP authentication.
	// The MCP server validates these using the same JWT secret as the REST API.
	agentJWT, err := platauth.GenerateToken(&platauth.User{
		ID:    job.UserID,
		Email: "bravo-agent@bowrain.internal",
		Name:  "@bravo",
	}, deps.JWTSecret, 30*time.Minute)
	if err != nil {
		return fmt.Errorf("create agent JWT: %w", err)
	}

	// Acquire a container from the pool.
	containerStart := time.Now()
	container, err := deps.Pool.Acquire(ctx, service.ContainerConfig{
		ConversationID: job.ConversationID,
		WorkspaceID:    job.WorkspaceID,
		UserID:         job.UserID,
		AgentToken:     agentJWT,
	})
	if err != nil {
		return fmt.Errorf("acquire container: %w", err)
	}

	// Stream from gateway, publishing SSE events to Redis.
	sink := &redisSinkWriter{
		pubsub:         deps.PubSub,
		conversationID: job.ConversationID,
		ctx:            ctx,
	}

	result, err := service.StreamFromGateway(ctx, container, deps.AgentStore, owner, job.ConversationID, job.Content, job.Mode, nil, sink)
	containerDuration := time.Since(containerStart)
	if err != nil {
		return fmt.Errorf("gateway stream: %w", err)
	}

	// Record container time usage and deduct billing credits. Fail-open by
	// policy — the container has already run, and the reply is already on its
	// way to the user — but the discarded record is logged and counted, since
	// unmetered runner time is unbilled runner time.
	if deps.QuotaStore != nil && job.WorkspaceID != "" {
		if err := deps.QuotaStore.RecordRunnerUsage(ctx, RunnerUsageRecord{
			WorkspaceID: job.WorkspaceID,
			Operation:   "bravo_container",
			DurationSec: containerDuration.Seconds(),
			ReferenceID: job.ConversationID,
		}); err != nil {
			observe.MeteringDiscarded(ctx, observe.MeterRunnerSeconds, containerDuration.Seconds(), err,
				"operation", "bravo_container", "workspace_id", job.WorkspaceID,
				"conversation_id", job.ConversationID)
		}
	}
	if deps.BillingHooks != nil && job.WorkspaceID != "" {
		// Reference id is per-deduction-unique: each worker job serves one message
		// with its own slice of container time, so key on the message id (stable on
		// retry). The conversation id would collapse every message in a conversation
		// into one Stripe meter event, since the pool reuses one container across
		// them. Fall back to the container id, then the conversation id.
		refID := conversationRefID(result, container, job.ConversationID)
		deps.BillingHooks.DeductContainerTime(ctx, job.WorkspaceID, containerDuration, refID)
	}

	// Record token usage. Fail-open by policy — the message is answered and the
	// tokens are spent — and logged + counted so the loss is not silent.
	if result != nil && (result.InputTokens > 0 || result.OutputTokens > 0) {
		if err := deps.AgentStore.RecordUsage(ctx, &platagent.UsageRecord{
			WorkspaceID:    job.WorkspaceID,
			UserID:         job.UserID,
			ConversationID: job.ConversationID,
			MessageID:      result.MessageID,
			Kind:           "tokens",
			InputTokens:    result.InputTokens,
			OutputTokens:   result.OutputTokens,
		}); err != nil {
			observe.MeteringDiscarded(ctx, observe.MeterAgentTokens,
				float64(result.InputTokens+result.OutputTokens), err,
				"operation", "bravo_message", "workspace_id", job.WorkspaceID,
				"conversation_id", job.ConversationID, "message_id", result.MessageID)
		}

		// Deduct billing credits + report the Stripe meter for the message tokens.
		// In queue mode this worker is the only place @bravo message tokens are
		// billed — the server's sendQueuedStream path never touches billingHooks
		// (Epic 004). Mirrors service/agent.go's in-process path. Reference id is
		// the per-message id (unique per deduction, stable on retry), NOT the
		// conversation id, which would collapse every message in a conversation
		// into one Stripe meter event.
		if deps.BillingHooks != nil && job.WorkspaceID != "" {
			totalTokens := result.InputTokens + result.OutputTokens
			refID := result.MessageID
			if refID == "" {
				refID = job.ConversationID
			}
			deps.BillingHooks.DeductTokens(ctx, job.WorkspaceID, totalTokens, "bravo_message", refID)
		}
	}

	// Update conversation timestamp.
	conv, _ := deps.AgentStore.GetConversation(ctx, owner, job.ConversationID)
	if conv != nil {
		_ = deps.AgentStore.UpdateConversation(ctx, conv)
	}

	return nil
}

// conversationRefID picks a per-deduction-unique, retry-stable reference id for a
// container-time billing deduction (Epic 004). It prefers the message id — each
// worker job serves exactly one message with its own slice of container time —
// then the container-session id, then the conversation id. Keying on the
// conversation id alone would collapse every message in a conversation into a
// single Stripe meter event, since the pool reuses one container across them.
func conversationRefID(result *service.GatewayResult, container *service.AgentContainer, conversationID string) string {
	if result != nil && result.MessageID != "" {
		return result.MessageID
	}
	if container != nil && container.ID != "" {
		return container.ID
	}
	return conversationID
}

// redisSinkWriter implements service.EventSink by publishing events to Redis.
type redisSinkWriter struct {
	pubsub         *service.AgentPubSub
	conversationID string
	ctx            context.Context
}

func (w *redisSinkWriter) WriteEvent(event string, data any) error {
	jsonData, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return w.pubsub.Publish(w.ctx, w.conversationID, service.SSEEvent{
		Event: event,
		Data:  jsonData,
	})
}

// extractConversationID tries to parse the conversation ID from a raw job message.
func extractConversationID(raw string) string {
	var job AgentJobMessage
	if json.Unmarshal([]byte(raw), &job) == nil && job.ConversationID != "" {
		return job.ConversationID
	}
	return "unknown"
}
