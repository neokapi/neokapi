package jobs

import "time"

// ExtractionJobStatus represents the lifecycle state of an extraction job.
type ExtractionJobStatus string

const (
	ExtractionStatusQueued     ExtractionJobStatus = "queued"
	ExtractionStatusProcessing ExtractionJobStatus = "processing"
	ExtractionStatusCompleted  ExtractionJobStatus = "completed"
	ExtractionStatusFailed     ExtractionJobStatus = "failed"
	// ExtractionStatusHeld is a file's extraction that the workspace's AI
	// usage limit refused. It is no job yet: it names no push, sits on no
	// queue and counts for no step. The project's next extraction trigger
	// that finds the limit lifted turns it into a queued job. A file whose
	// workspace has no credits left is held too (ExtractionJob.WaitsFor).
	ExtractionStatusHeld ExtractionJobStatus = "held"
	// ExtractionStatusLeftOut is a file that a sync stored and that is not
	// read until a person starts it (LeavesOut). It is no job yet, as a held
	// one, but nothing turns it into one by itself.
	ExtractionStatusLeftOut ExtractionJobStatus = "left_out"
)

// WaitsForCredits is a held file whose workspace has no AI credits left. It is
// read when the workspace has credits again.
const WaitsForCredits = "credits"

// ExtractionJob represents an async entity/term extraction request.
type ExtractionJob struct {
	ID            string `json:"id"`
	WorkspaceSlug string `json:"workspace_slug"`
	// WorkspaceID is the billing identity of the same workspace, which is what
	// a credit deduction and an ai_usage row are written against. An empty
	// value meters nothing.
	WorkspaceID string              `json:"workspace_id,omitempty"`
	ProjectID   string              `json:"project_id"`
	ItemName    string              `json:"item_name"`
	Locale      string              `json:"locale"`
	PushID      string              `json:"push_id,omitempty"`
	StepID      string              `json:"step_id,omitempty"` // automation step ID (Bowrain AD-013)
	Model       string              `json:"model,omitempty"`
	Status      ExtractionJobStatus `json:"status"`
	// WaitsFor is what a held file waits for: WaitsForCredits, or empty for
	// the AI usage limit, a subscription or a later round.
	WaitsFor string `json:"waits_for,omitempty"`
	// ConnectorID is the connector whose sync left the file out.
	ConnectorID  string `json:"connector_id,omitempty"`
	TotalBlocks  int    `json:"total_blocks"`
	DoneBlocks   int    `json:"done_blocks"`
	ItemsCreated int    `json:"items_created"` // review queue items created
	// SkippedBlocks counts the blocks the job did not send to the model
	// because an earlier extraction had already read the same text under the
	// same settings.
	SkippedBlocks int       `json:"skipped_blocks"`
	Error         string    `json:"error,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`

	// waits is set by the run that left a part of the file for later.
	waits bool
}
