package termslog

import (
	"fmt"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/bowrain/admission"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/workspace"
)

// Verdicts. When the server accepts an operation the gate refuses, it records
// a verdict (workspace.OpGateVerdict) naming it in its own segment of the
// project's log, in the transaction that stored the operation. Every reader
// of the log, on the server and on each checkout that pulls it, treats a
// named operation as a suggestion.
//
// A verdict counts only as a system write: from the server's own segment,
// marked as the server's own (admission.SystemWrite). A push carrying one is
// refused, and the gate drops one read from any other segment.

// NeedPermission is the server's permission for a need of the kind registry
// (admission.NeedPermission).
func NeedPermission(n contextop.Need) (platauth.Permission, bool) {
	return admission.NeedPermission(n)
}

// SubjectPermission is the permission a decision about a subject of kind
// needs (contextop.SubjectNeed). ok is false for a subject kind the registry
// does not declare, which nobody may decide about.
func SubjectPermission(kind optypes.SubjectKind) (platauth.Permission, bool) {
	need, ok := contextop.SubjectNeed(kind)
	if !ok {
		return 0, false
	}
	return NeedPermission(need)
}

// OpPermission is the permission an operation's author needs, as the log
// holding byID reads (contextop.NeedOf). A kind the registry does not list, a
// subject that cannot be read and a need no permission meets are refused
// with an error. A settings write is refused here: its need depends on the
// names it writes (contextop.SettingRuleOf).
func OpPermission(op workspace.Op, byID map[string]workspace.Op) (platauth.Permission, error) {
	need, err := contextop.NeedOf(op, byID)
	if err != nil {
		return 0, err
	}
	p, ok := NeedPermission(need)
	if !ok {
		return 0, fmt.Errorf("operation %s (%s) needs %q, which no permission meets", workspace.ShortOpID(op.ID), op.Kind, need)
	}
	return p, nil
}

// trustedVerdict reports whether a verdict is a system write: read from the
// server's own segment, marked as the server's own (admission.SystemWrite).
func trustedVerdict(e Entry) bool {
	return admission.SystemWrite(e)
}
