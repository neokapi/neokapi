package jobs

import (
	"time"

	bstore "github.com/neokapi/neokapi/bowrain/store"
)

// JobStatus represents the lifecycle state of a translation job.
type JobStatus string

const (
	StatusQueued     JobStatus = "queued"
	StatusProcessing JobStatus = "processing"
	StatusCompleted  JobStatus = "completed"
	StatusFailed     JobStatus = "failed"
)

// TranslationJob represents an async translation request.
type TranslationJob struct {
	ID            string `json:"id"`
	WorkspaceSlug string `json:"workspace_slug"`
	WorkspaceID   string `json:"workspace_id,omitempty"` // billing workspace ID (set when created from workspace context)
	ProjectID     string `json:"project_id"`
	ItemName      string `json:"item_name"`
	// Stream scopes the job's reads and writes (targets are per-stream
	// overlays). Empty means "main": the worker defaults it, so an old row
	// or a stream-naive caller works on main. The __sync_push__ row carries
	// the stream in TargetLocale for display only; content-affecting code
	// reads this field.
	Stream           string `json:"stream,omitempty"`
	TargetLocale     string `json:"target_locale"`
	ProviderConfigID string `json:"provider_config_id"`
	Model            string `json:"model,omitempty"` // deployment/model name (e.g. "gpt-4o", "gpt-4o-mini")
	PushID           string `json:"push_id,omitempty"`
	StepID           string `json:"step_id,omitempty"` // automation step ID for run visibility (Bowrain AD-013)
	// CreatedBy identifies the requesting user for failure notifications. Empty
	// for platform-initiated jobs, whose failures are routed to workspace owners.
	CreatedBy string `json:"created_by,omitempty"`
	// RedraftBlock names one block of the item, by its platform id, that a
	// person asked to be drafted again into TargetLocale. The job then drafts
	// that block alone, whatever its decision says, and never recycles the
	// answer it holds: the draft is made with its prior version and the
	// governance in force now, and lands in review like any draft. Empty for
	// every other translation job.
	RedraftBlock string `json:"redraft_block,omitempty"`
	// RedraftEdition is the edition of RedraftBlock the re-draft names, in
	// its text form ("fr", "fr;tone=formal").
	RedraftEdition string `json:"redraft_edition,omitempty"`
	// RedraftCleared records that the requester held review permission for
	// RedraftEdition's language when they asked. Only a cleared re-draft
	// may replace an approved translation, and only in RedraftEdition: an
	// uncleared one keeps an approved translation, including one approved
	// after the request.
	RedraftCleared bool `json:"redraft_cleared,omitempty"`
	// RedraftAccess is the access state RedraftBlock had (open, restricted or
	// published) when its draft was asked for and permitted. The draft is
	// written only while the block still has it. Empty reads as open.
	RedraftAccess string    `json:"redraft_access,omitempty"`
	Status        JobStatus `json:"status"`
	Progress      int       `json:"progress"` // 0-100
	TotalBlocks   int       `json:"total_blocks"`
	DoneBlocks    int       `json:"done_blocks"`
	// ViaMemory and ViaAI count blocks reused from content memory and sent to AI.
	// Convergence sums them across jobs for each locale.
	ViaMemory   int    `json:"via_memory"`
	ViaAI       int    `json:"via_ai"`
	BatchSize   int    `json:"batch_size,omitempty"`
	Concurrency int    `json:"concurrency,omitempty"`
	TokensUsed  int    `json:"tokens_used"`
	Error       string `json:"error,omitempty"`
	// ErrorClass says whose the failure in Error is (resilience.FailureClass),
	// decided from the error's types where the failure happened. What the
	// workspace is told, and whether a run pauses, read it rather than Error.
	ErrorClass string `json:"error_class,omitempty"`
	// ErrorQuota says the failure was an AI provider refusing for a used-up
	// quota (resilience.IsProviderQuota), recorded beside ErrorClass, which
	// says whose account it was.
	ErrorQuota bool `json:"error_quota,omitempty"`
	// RecycleOnly makes the job recycle what content memory holds and call no
	// provider, as an overlay's job does. The server queues one when an AI
	// budget gate refuses drafting, so the work it holds is only what memory
	// could not answer.
	RecycleOnly bool `json:"recycle_only,omitempty"`
	// LeftOut names what is bound at the item and does not govern the job's
	// drafts, each with the reason and what puts it right
	// (GoverningContext.LeftOut).
	LeftOut   []string  `json:"left_out,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// LeftOutLine is the sentence a run says once for each thing the drafts of its
// jobs leave out (TranslationJob.LeftOut).
func LeftOutLine(why string) string {
	return "Drafts are written without a part of their context: " + why + "."
}

// WorkspaceProviderConfig is the ProviderConfigID of a job created while the
// server could not read which AI provider the workspace saved. The worker reads
// it before the job drafts (settleProvider).
const WorkspaceProviderConfig = "workspace"

// IsPlatformProvider returns true if the job should use the platform-provided
// Azure OpenAI service (managed identity auth) rather than a user-configured provider.
func (j *TranslationJob) IsPlatformProvider() bool {
	return j.ProviderConfigID == "" || j.ProviderConfigID == "platform"
}

// SyncPushItemName is the sentinel ItemName that marks a job row as a sync
// protocol push rather than a translation, alongside ForgeIngestItemName and
// ModelSweepItemName. The literal predates the constant, which is why the
// router still reads the way it does.
const SyncPushItemName = bstore.SyncPushItemName

// CommitDigest returns the SHA-256 of the commit body that made a sync push.
// A push uses no AI provider, so its row stores the digest in the provider's
// field, as it stores the key of the manifest in the model's.
func (j *TranslationJob) CommitDigest() string { return j.ProviderConfigID }

// Kind names what this job is, for the humans who read about it rather than
// for the router. The queue carries four kinds of work on one table and tells
// them apart by sentinel ItemNames; a notification that said "job failed" and
// nothing else would make the reader open the queue to learn which one.
func (j *TranslationJob) Kind() string {
	switch {
	case j.ItemName == SyncPushItemName:
		return "sync"
	case j.IsForgeIngest():
		return "ingest"
	case j.IsModelSweep():
		return "model-sweep"
	case j.IsProjectCheck():
		return "project-check"
	default:
		return "translation"
	}
}

// workspaceUnknown reports whether the job names a workspace by its address
// alone. Such a job opens no store of a workspace: without the id its rows
// would be the ones that all unclaimed projects share.
func (j *TranslationJob) workspaceUnknown() bool {
	return j.WorkspaceID == "" && j.WorkspaceSlug != "" && j.WorkspaceSlug != unclaimedSlug
}

// unclaimedSlug is the address a job of a project without a workspace carries.
const unclaimedSlug = "_anon"
