package server

// matrixGaps are the cells of the authorization matrix that fail today, each
// with the redesign PR (#4112) expected to close it. Each is a gap in the
// server's authorization, listed so main stays green while it is open; none
// is an exemption. runCell holds every listed cell to still failing, so a PR
// that closes one deletes it here and lowers matrixGapCeiling.
var matrixGaps = map[string]matrixGap{
	"L2.term/tool-token/own-project/local": {prAdmit, "the apply call takes a person or an agent as its actor and refuses a tool as invalid input, so a tool's term never reaches admission"},
}

// matrixGapCeiling is the size of matrixGaps. It only falls
// (TestAdmissionMatrix_GapListOnlyShrinks): raising it lists a failing cell
// instead of fixing it, which is a loosened check.
const matrixGapCeiling = 1
