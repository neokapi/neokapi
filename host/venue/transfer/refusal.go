package transfer

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// ContextRefusedError is a push the venue refused because of the project
// context it carried. The push is one transaction, so the content was not
// stored either.
type ContextRefusedError struct {
	// Operations counts the recorded context operations the push carried.
	Operations int
	// Permission reports that the member may not write what it carried.
	Permission bool
	// Certain reports that the venue named the context as the cause. A venue
	// that answers a refused commit with no code leaves it open.
	Certain bool
	Err     error
}

func (e *ContextRefusedError) Error() string {
	ops := fmt.Sprintf("%d context operations", e.Operations)
	if e.Operations == 1 {
		ops = "1 context operation"
	}
	lead := fmt.Sprintf("the server refused the project context in this push: %s recorded on this machine, such as a rule, a note or a term. Nothing was stored, your content changes included.", ops)
	if !e.Certain {
		lead = fmt.Sprintf("the server refused this push, and nothing was stored. Beside the content, the push carried %s recorded on this machine, such as a rule, a note or a term, which may be what it refused.", ops)
	}
	next := "`kapi context log` lists what was recorded"
	if e.Permission {
		next = "Ask a project admin for a role that may write the project's context, then push again. " + next
	}
	return fmt.Sprintf("%s %s: %v", lead, next, e.Err)
}

func (e *ContextRefusedError) Unwrap() error { return e.Err }

// contextPermissionCodes answer a write its member may not make.
var contextPermissionCodes = []string{apiclient.ContextNoWriteCode, apiclient.ContextOutsideReachCode}

// contextRefusalCodes are the other codes a venue refuses the context part
// of a push with. The ones that answer the recipe's governance
// (governance_moved, context_pinned_namespace) are not among them: the push
// carries that beside the recorded operations, and the answer names it.
var contextRefusalCodes = []string{
	apiclient.ContextObjectExistsCode, apiclient.ContextObjectInvalidCode, apiclient.ContextKeyMismatchCode,
	apiclient.ContextCheckoutKeyCode, apiclient.ContextInvalidSegmentCode, apiclient.ContextOperationConflictCode,
	apiclient.ContextVerdictCode, apiclient.ContextReservedWriterCode, apiclient.ContextOperationOrderCode, apiclient.ContextForeignActorCode,
	apiclient.ContextWriterAccountCode,
}

// explainRefusal names the context part of a push the venue refused at
// commit. Any other error, and the refusal of a push that carried no
// context, comes back as it is.
func explainRefusal(err error, ledger *workspace.StagedPush) error {
	refused, ok := errors.AsType[*apiclient.StatusError](err)
	if !ok || ledger == nil || refused.Path != apiclient.PushCommitOp {
		return err
	}
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal([]byte(refused.Body), &body)
	out := &ContextRefusedError{Operations: ledger.Pushed, Certain: true, Err: err}
	switch {
	case slices.Contains(contextPermissionCodes, body.Code):
		out.Permission = true
	case slices.Contains(contextRefusalCodes, body.Code):
	case refused.StatusCode == http.StatusForbidden && body.Code == "":
		out.Permission, out.Certain = true, false
	default:
		return err
	}
	return out
}
