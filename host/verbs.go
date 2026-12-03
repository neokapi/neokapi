package host

import "github.com/neokapi/neokapi/host/kapiverb"

// The explain command's name, re-exported from kapiverb for the packages that
// already import host.
const (
	ExplainVerb = kapiverb.Explain
	CmdExplain  = kapiverb.CmdExplain
)
