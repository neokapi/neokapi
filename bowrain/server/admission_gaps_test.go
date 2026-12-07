package server

// matrixGaps are the cells of the authorization matrix that fail today, each
// with the redesign PR (#4112) expected to close it. Each is a gap in the
// server's authorization, listed so main stays green while it is open; none
// is an exemption. runCell holds every listed cell to still failing, so a PR
// that closes one deletes it here and lowers matrixGapCeiling.
// The spec branch lists no gaps, so every failing cell fails.
var matrixGaps = map[string]matrixGap{}

// matrixGapCeiling is the size of matrixGaps. It only falls
// (TestAdmissionMatrix_GapListOnlyShrinks): raising it lists a failing cell
// instead of fixing it, which is a loosened check.
const matrixGapCeiling = 0
