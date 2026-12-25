package formats_test

import "github.com/neokapi/neokapi/core/internal/testutil/claimtest"

// The helpers of the claims tests. The ones about tables are in
// core/formats/internal/tableclaims.
var (
	officeFile    = claimtest.OfficeFile
	work          = claimtest.Work
	readTableFile = claimtest.Read
	zipOf         = claimtest.Zip
)

// fewCells is how many of what a claim repeats the smaller of its two files has.
const fewCells = 2000
