package server

// matrixGaps are the cells of the authorization matrix that fail today, each
// with the redesign PR (#4112) expected to close it. Each is a gap in the
// server's authorization, listed so main stays green while it is open; none
// is an exemption. runCell holds every listed cell to still failing, so a PR
// that closes one deletes it here and lowers matrixGapCeiling.
var matrixGaps = map[string]matrixGap{
	"L1.keep/unattributed/own-project/local":      {prAdmit, "an empty actor becomes an unnamed person and the keep is established"},
	"L1.keep/unattributed/workspace/local":        {prAdmit, "an empty actor becomes an unnamed person and the widening keep is established"},
	"L2.term/unattributed/own-project/local":      {prAdmit, "a change set with no actor applies as a person's"},
	"L3.projector/unattributed/own-project/local": {prAdmit, "the projector writes with no principal and no judgement"},
	"L1.keep/tool-token/own-project/local":        {prAdmit, "the entry point refuses a governed edit its author may not make, where the policy records it as a suggestion"},
	"L1.keep/tool-token/workspace/local":          {prAdmit, "the entry point refuses a governed edit its author may not make, where the policy records it as a suggestion"},
	"L2.term/tool-token/own-project/local":        {prAdmit, "the entry point refuses a governed edit its author may not make, where the policy records it as a suggestion"},
}

// matrixGapCeiling is the size of matrixGaps. It only falls
// (TestAdmissionMatrix_GapListOnlyShrinks): raising it lists a failing cell
// instead of fixing it, which is a loosened check.
const matrixGapCeiling = 7
