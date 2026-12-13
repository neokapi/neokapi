package backend

// The Bowrain context backend registers on import, as it does in the kapi
// binary, so a project sharing its context through Bowrain shows its sync
// state in the desktop too.
import (
	_ "github.com/neokapi/neokapi/host/venue/contextbackend"
)
