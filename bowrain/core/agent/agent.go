// Package agent defines the domain types and store interface for the
// @bravo AI agent system (Bowrain AD-016).
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Owner is the user a conversation belongs to, in the workspace it was
// started in. Every read and write of a conversation, its messages and its
// tool calls is keyed by the owner as well as by the id.
type Owner struct {
	WorkspaceID string
	UserID      string
}

// OwnerOf returns the owner a conversation is stored under.
func OwnerOf(c *Conversation) Owner {
	return Owner{WorkspaceID: c.WorkspaceID, UserID: c.UserID}
}

// ErrConversationNotFound is returned when no conversation with the id
// belongs to the owner.
var ErrConversationNotFound = errors.New("conversation not found")

// ErrToolCallNotFound is returned when no tool call with the id belongs to
// the conversation and its owner.
var ErrToolCallNotFound = errors.New("tool call not found")

// ConversationStatus represents the state of a conversation.
type ConversationStatus string

const (
	ConversationActive    ConversationStatus = "active"
	ConversationCompleted ConversationStatus = "completed"
	ConversationFailed    ConversationStatus = "failed"
)

// MessageRole identifies who sent a message.
type MessageRole string

const (
	RoleUser      MessageRole = "user"
	RoleAssistant MessageRole = "assistant"
	RoleSystem    MessageRole = "system"
	RoleTool      MessageRole = "tool"
)

// ToolCallStatus tracks the lifecycle of a tool invocation.
type ToolCallStatus string

const (
	ToolCallPending       ToolCallStatus = "pending"
	ToolCallRunning       ToolCallStatus = "running"
	ToolCallCompleted     ToolCallStatus = "completed"
	ToolCallFailed        ToolCallStatus = "failed"
	ToolCallNeedsApproval ToolCallStatus = "needs_approval"
	ToolCallDenied        ToolCallStatus = "denied"
)

// Conversation is a chat session between a user and @bravo.
type Conversation struct {
	ID          string             `json:"id"`
	WorkspaceID string             `json:"workspace_id"`
	UserID      string             `json:"user_id"`
	ProjectID   string             `json:"project_id,omitempty"`
	Title       string             `json:"title"`
	Status      ConversationStatus `json:"status"`
	CreatedAt   time.Time          `json:"created_at"`
	UpdatedAt   time.Time          `json:"updated_at"`
}

// Message is a single turn in a conversation.
type Message struct {
	ID             string      `json:"id"`
	ConversationID string      `json:"conversation_id"`
	Role           MessageRole `json:"role"`
	Content        string      `json:"content"`
	ToolCalls      []ToolCall  `json:"tool_calls,omitempty"`
	InputTokens    int         `json:"input_tokens,omitempty"`
	OutputTokens   int         `json:"output_tokens,omitempty"`
	CreatedAt      time.Time   `json:"created_at"`
}

// ToolCall is an MCP tool invocation by @bravo.
type ToolCall struct {
	ID        string          `json:"id"`
	MessageID string          `json:"message_id"`
	ToolName  string          `json:"tool_name"`
	Input     json.RawMessage `json:"input"`
	Output    json.RawMessage `json:"output,omitempty"`
	Status    ToolCallStatus  `json:"status"`
	Duration  time.Duration   `json:"duration"`
	Error     string          `json:"error,omitempty"`
}

// AgentConfig is the per-workspace @bravo configuration.
type AgentConfig struct {
	WorkspaceID     string   `json:"workspace_id"`
	Enabled         bool     `json:"enabled"`
	AllowedTools    []string `json:"allowed_tools,omitempty"`
	DeniedTools     []string `json:"denied_tools,omitempty"`
	RequireApproval []string `json:"require_approval,omitempty"`
	CodeExecEnabled bool     `json:"code_exec_enabled"`
	MaxConcurrent   int      `json:"max_concurrent"`
}

// UsageRecord captures a metering event — either token usage or container time.
type UsageRecord struct {
	ID             string    `json:"id"`
	WorkspaceID    string    `json:"workspace_id"`
	UserID         string    `json:"user_id"`
	ConversationID string    `json:"conversation_id"`
	MessageID      string    `json:"message_id,omitempty"`
	Kind           string    `json:"kind"` // "tokens" or "container_time"
	InputTokens    int       `json:"input_tokens,omitempty"`
	OutputTokens   int       `json:"output_tokens,omitempty"`
	DurationSec    float64   `json:"duration_sec,omitempty"` // container wall-clock seconds
	CreatedAt      time.Time `json:"created_at"`
}

// UsageSummary aggregates usage over a time range.
type UsageSummary struct {
	WorkspaceID       string  `json:"workspace_id"`
	TotalInputTokens  int64   `json:"total_input_tokens"`
	TotalOutputTokens int64   `json:"total_output_tokens"`
	TotalContainerSec float64 `json:"total_container_sec"`
	MessageCount      int64   `json:"message_count"`
}

// AgentStore persists agent conversations, messages, tool calls, and config.
type AgentStore interface {
	// Conversations. A conversation is found only through its owner: an id
	// that names another user's conversation, or one in another workspace,
	// answers ErrConversationNotFound.
	CreateConversation(ctx context.Context, conv *Conversation) error
	GetConversation(ctx context.Context, owner Owner, id string) (*Conversation, error)
	ListConversations(ctx context.Context, workspaceID, userID string, limit, offset int) ([]*Conversation, int, error)
	// UpdateConversation writes conv under the owner it carries.
	UpdateConversation(ctx context.Context, conv *Conversation) error
	DeleteConversation(ctx context.Context, owner Owner, id string) error

	// Messages, written to and read from the owner's conversation only.
	AddMessage(ctx context.Context, owner Owner, msg *Message) error
	ListMessages(ctx context.Context, owner Owner, conversationID string, limit, offset int) ([]*Message, error)

	// Tool calls. UpdateToolCall changes a tool call only when it belongs to
	// a message of the owner's conversation, and answers ErrToolCallNotFound
	// otherwise.
	AddToolCall(ctx context.Context, tc *ToolCall) error
	UpdateToolCall(ctx context.Context, owner Owner, conversationID string, tc *ToolCall) error

	// Config
	GetAgentConfig(ctx context.Context, workspaceID string) (*AgentConfig, error)
	SaveAgentConfig(ctx context.Context, cfg *AgentConfig) error

	// Usage metering
	RecordUsage(ctx context.Context, rec *UsageRecord) error
	GetUsageSummary(ctx context.Context, workspaceID string, from, to time.Time) (*UsageSummary, error)

	Close() error
}
