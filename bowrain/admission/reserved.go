package admission

// The calls below write a project's context log or build an operation only
// admission records. TestOnlyAdmissionWritesTheContextLog holds every use of
// them under bowrain/ to the package that may make it, and the event-emitting
// store's capability parity test reads them to leave unforwarded the
// interfaces that carry one: a decorator outside admission that forwarded such
// a call would be a writer the guard refuses.
var (
	// LogWriteCalls are the store calls that write context objects.
	// Admission calls them; the store packages implement them.
	LogWriteCalls = []string{"PutContextObjects", "PutContextObjectsThen", "PutContextObjectsOn"}

	// VerdictCalls build a review gate verdict, a system operation only
	// admission records.
	VerdictCalls = []string{"GateVerdict", "GateVerdictOf", "GateVerdictBy", "GateVerdictOn", "GateApproval", "GateLapse"}

	// FirstSegmentCalls build the server's first segment of a new project's
	// log, which the store writes in the transaction that creates the
	// project.
	FirstSegmentCalls = []string{"FirstSegment"}
)

// ReservedCalls are the calls of LogWriteCalls, VerdictCalls and
// FirstSegmentCalls together.
func ReservedCalls() []string {
	var out []string
	for _, list := range [][]string{LogWriteCalls, VerdictCalls, FirstSegmentCalls} {
		out = append(out, list...)
	}
	return out
}
