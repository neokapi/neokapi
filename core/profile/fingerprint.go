package profile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// Fingerprint is a digest of everything in the profile that decides what a
// check of content against it reports: every serialized field, the word rules
// its file carries and the scope it was resolved for. Two profiles with the
// same fingerprint hold content to the same rules. A nil profile has the
// fingerprint "".
//
// The fields the wire form leaves out (carried, constraintScope, plain, unnoted) are
// folded in here, beside the type that owns them, so a field added to the
// profile is either serialized or added to this digest. TestFingerprintCoversEveryField
// fails on an unexported field that is not in its list.
func (p *VoiceProfile) Fingerprint() string {
	if p == nil {
		return ""
	}
	b, err := json.Marshal(struct {
		Profile *VoiceProfile   `json:"profile"`
		Carried CarriedTerms    `json:"carried"`
		Scope   ConstraintScope `json:"scope"`
		Plain   string          `json:"plain,omitempty"`
		Unnoted string          `json:"unnoted,omitempty"`
	}{p, p.carried, p.constraintScope, p.plain.Fingerprint(), p.unnoted.Fingerprint()})
	if err != nil {
		// A profile that will not serialize has no stable digest; an empty
		// fingerprint would match a nil profile, so name the failure instead.
		return "unserializable:" + err.Error()
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
