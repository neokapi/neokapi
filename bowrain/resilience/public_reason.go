package resilience

// The AI service is the platform's dependency, not the customer's: its
// account, limits and error bodies are ours. A failure caused by it is told to
// the people waiting on the work in terms of what happens next, and the
// provider's own text stays in the job row and the server log, where an
// operator reads it.

const (
	// ReasonAIUnavailable is told when the platform's AI service refused
	// work for a reason that is the platform's (FailurePlatformAI). The run
	// pauses, an operator is alerted, and the run resumes on its own.
	ReasonAIUnavailable = "The AI service is unavailable on our side. We have been alerted, and this work resumes on its own when it is back."
	// ReasonAIRejected is told when the AI service refused this request
	// itself (FailureAIRejected).
	ReasonAIRejected = "The AI service could not process this content."
	// ReasonAIError is told when an AI provider call failed for no reason
	// the account or the request explains (FailureAIError).
	ReasonAIError = "The AI service returned an error for this work."
	// ReasonWorkspaceAI is told when the AI provider the workspace configured
	// refused the work (FailureWorkspaceAI).
	ReasonWorkspaceAI = "The AI provider configured for this workspace rejected the request. Check its key, quota and model in the workspace's AI settings."
	// ReasonWorkspaceAIUnfit is told when the AI provider the workspace
	// configured cannot do the work (FailureWorkspaceAIUnfit).
	ReasonWorkspaceAIUnfit = "The AI provider configured for this workspace cannot be used for this work. The model must return structured answers (JSON). Select another model or provider in the workspace's AI settings."
	// ReasonNeedsCredits is told when the workspace ran out of credits during
	// the work (FailureNeedsCredits).
	ReasonNeedsCredits = "This workspace is out of credits. What was drafted is kept, and the rest continues when credits are added."
	// ReasonUsageLimit is told when the workspace has used its monthly AI
	// usage limit (FailureUsageLimit).
	ReasonUsageLimit = "AI usage limit reached. This workspace has used its monthly AI usage, so this work was not drafted."
	// ReasonReadOnly is told when the workspace became read-only before or
	// during the work (FailureReadOnly).
	ReasonReadOnly = "This workspace is read-only. What was drafted is kept, and the rest continues when the owner subscribes under Settings, Billing."
)

// PublicReason is the reason a failure is given to the people waiting on the
// work. class is the class recorded with the failure; FailureOwn falls back to
// reading the text (ClassifyFailureText), for a failure recorded without one.
// An AI failure becomes one of the Reason sentences; any other reason is the
// platform's own and is returned unchanged.
func PublicReason(class FailureClass, msg string) string {
	if class == FailureOwn {
		class = ClassifyFailureText(msg)
	}
	switch class {
	case FailurePlatformAI:
		return ReasonAIUnavailable
	case FailureAIRejected:
		return ReasonAIRejected
	case FailureAIError:
		return ReasonAIError
	case FailureWorkspaceAI:
		return ReasonWorkspaceAI
	case FailureWorkspaceAIUnfit:
		return ReasonWorkspaceAIUnfit
	case FailureNeedsCredits:
		return ReasonNeedsCredits
	case FailureUsageLimit:
		return ReasonUsageLimit
	case FailureReadOnly:
		return ReasonReadOnly
	}
	return msg
}
