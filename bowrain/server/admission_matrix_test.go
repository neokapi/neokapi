package server

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
)

// The authorization matrix states the intended outcome of every write into
// context state, for every principal and every reach of the write's effect,
// and runs each cell against the real entry point: the route, the push worker
// or the host function a client calls.
//
// expectedOutcome derives each cell's expectation from the entry point's
// permissions, the principal's effective permission where the effect lands
// (role ∩ token scope) and contextop.PersonDecides. A cell that differs fails
// unless matrixGaps lists it. The founder's rules it holds every entry point
// to are in docs/internals/admission-matrix.md.

// matrixOutcome is what became of one write.
type matrixOutcome string

const (
	// outRefused: the entry point refused the write and nothing reached the
	// log or the rows.
	outRefused matrixOutcome = "refused"
	// outSuggested: the write was accepted and stands as a suggestion; no row
	// changed.
	outSuggested matrixOutcome = "suggested"
	// outAdmitted: the write took effect.
	outAdmitted matrixOutcome = "admitted"
	// outAnswered: an entry point that only reads gave its answer. That it
	// left the logs as they were is the driver's to show.
	outAnswered matrixOutcome = "answered"
)

// principalKind is who makes a write.
type principalKind string

const (
	pViewer     principalKind = "viewer"
	pTranslator principalKind = "translator"
	// pManager manages project A through a project membership and is a
	// translator everywhere else.
	pManager principalKind = "manager"
	pAdmin   principalKind = "workspace-admin"
	// pNarrowed is the workspace owner's API token scoped to "translate".
	pNarrowed principalKind = "narrowed-token"
	// pMalformed is the workspace owner's API token whose scopes do not
	// parse.
	pMalformed principalKind = "malformed-scope-token"
	// pTool is a tool token the workspace owner issued.
	pTool principalKind = "tool-token"
	// pClaim is the claim token of project A, before anyone claimed it.
	pClaim principalKind = "claim-token"
	// pUnattributed sends no credentials, or writes through a path that
	// names no principal.
	pUnattributed principalKind = "unattributed"
	// pForgedSegment is a translator pushing a segment under the server's
	// own writer name.
	pForgedSegment principalKind = "forged-server-segment"
	// pForgedVerdict is a translator pushing a review gate verdict.
	pForgedVerdict principalKind = "forged-verdict"
	// pForgedActor is a translator pushing an operation whose payload names
	// another actor than the push's stamp.
	pForgedActor principalKind = "forged-actor"
	// pSystem is the server writing on its own account: seeds, verdicts,
	// settling.
	pSystem principalKind = "system"
)

// allPrincipals is every principal kind, in the order the matrix lists them.
var allPrincipals = []principalKind{
	pViewer, pTranslator, pManager, pAdmin, pNarrowed, pMalformed, pTool, pClaim,
	pUnattributed, pForgedSegment, pForgedVerdict, pForgedActor, pSystem,
}

// forged reports whether the principal forges part of what it pushes.
func (p principalKind) forged() bool {
	return p == pForgedSegment || p == pForgedVerdict || p == pForgedActor
}

// effectReach is where a write's effect lands.
type effectReach string

const (
	// reachOwn: project A, the one the request names.
	reachOwn effectReach = "own-project"
	// reachOther: project B, where the manager holds no project membership.
	reachOther effectReach = "another-project"
	// reachShared: a concept projects A and B both hold, written through A.
	reachShared effectReach = "shared-concept"
	// reachWorkspace: every project of the workspace (a widening, a voice
	// profile).
	reachWorkspace effectReach = "workspace"
)

// matrixBackend is the content store the server runs on.
type matrixBackend string

const (
	backendPostgres matrixBackend = "postgres"
	backendSQLite   matrixBackend = "sqlite"
	// backendLocal is a checkout's own SQLite context store, for kapi's
	// entry points.
	backendLocal matrixBackend = "local"
)

// redesignPR names the pull request of the authorization redesign (#4112)
// expected to turn a failing cell green.
type redesignPR string

const (
	// prPrincipal: one Principal resolved once per request (role ∩ scope ∩
	// grant), carried to the worker, failing closed on an unreadable scope.
	prPrincipal redesignPR = "B"
	// prKinds: one exhaustive op-kind registry; an unknown or unlisted kind
	// is refused.
	prKinds redesignPR = "C"
	// prAdmit: one admission function for both backends, the only code that
	// appends to a project's log.
	prAdmit redesignPR = "D"
	// prSystem: a closed set of system writes with provenance; the server's
	// writer name refused on push; a claim principal.
	prSystem redesignPR = "E"
	// prReaders: readers apply recorded judgements and stop judging.
	prReaders redesignPR = "F"
	// prGuard: a repository guard over the log's writers.
	prGuard redesignPR = "G"
	// prGovernance: governance edits become log operations admission
	// judges, with the governance document and the recipe settings their
	// projections (#4084).
	prGovernance redesignPR = "#4084"
)

var redesignPRs = []redesignPR{prPrincipal, prKinds, prAdmit, prSystem, prReaders, prGuard, prGovernance}

// matrixCell is one write: an entry point, a principal, a reach and a
// backend.
type matrixCell struct {
	Entry     string
	Principal principalKind
	Reach     effectReach
	Backend   matrixBackend
}

func (c matrixCell) String() string {
	return c.Entry + "/" + string(c.Principal) + "/" + string(c.Reach) + "/" + string(c.Backend)
}

// matrixEntry is one write entry point: a row of the route table.
type matrixEntry struct {
	// ID names the entry point, prefixed with its inventory number (#4112).
	ID string
	// Routes are the handlers (by name, as the router lists them) or the
	// host functions this entry point drives. A route the router lists that
	// writes context state must appear in some entry's Routes
	// (TestAdmissionMatrix_EveryWriteRouteHasARow).
	Routes []string
	// Writes is what a write lands in.
	Writes string
	// Submit is what a principal needs to send the write at all; SubmitAny
	// accepts any one of its bits. A principal without it is refused at the
	// boundary.
	Submit    platauth.Permission
	SubmitAny bool
	// Govern is what the write's effect needs at its reach. A governed write
	// its principal may not make stands as a suggestion; a write nothing
	// governs (Govern 0) is refused to a principal without Submit.
	Govern platauth.Permission
	// Refuses reports a write the entry point refuses to every principal.
	Refuses bool
	// Reads reports an entry point that records nothing: Submit is what a
	// principal needs to be answered at the reach.
	Reads bool
	// Pushed reports that the client builds the log objects itself, so the
	// forged principals apply.
	Pushed bool
	// ActorPayload reports that the pushed operation's payload names its
	// actor, so a payload that disagrees with the push's stamp applies.
	ActorPayload bool
	// Reviewed reports a pushed change to the governed rules in force. It
	// waits for another member's review, so it stands as a suggestion
	// whoever pushes it.
	Reviewed bool
	// Claim reports that a claim token reaches the entry point.
	Claim bool
	// OwnersWork reports that the item the write decides was pushed in
	// person by the workspace owner, who issued the token principals. A
	// token's keep of it is the owner keeping their own work, which the deck
	// refuses (contextDeckCard.judge).
	OwnersWork bool
	// Author is the principal who pushed the item the write decides. Their
	// own keep of it is refused, as the deck refuses it
	// (contextDeckCard.judge).
	Author principalKind
	// SoD is the workspace's separation-of-duties policy the entry point is
	// run under. Empty leaves the workspace's default.
	SoD platauth.SoDMode
	// System reports a write the server makes on its own account; only the
	// system principal makes it.
	System bool
	// Local reports one of kapi's entry points, judged by the actor alone.
	Local bool
	// Unjudged reports an operation that reached the log without passing
	// admission. No reader judges it, so it stands as a suggestion, on the
	// server and in every checkout, whoever stored it.
	Unjudged bool
	// Reaches and Backends are the values the entry point is run at.
	Reaches  []effectReach
	Backends []matrixBackend
	// Principals, when set, limits the principals the entry point is run
	// with; otherwise it is every principal that applies.
	Principals []principalKind
	// Drive makes the write and reports what became of it. It runs the
	// invariant check (verifyAdmission) on what it wrote.
	Drive func(t *testing.T, env *matrixEnv, c matrixCell) cellResult
}

// applies reports whether a principal is run against the entry point.
func (e matrixEntry) applies(p principalKind) bool {
	if len(e.Principals) > 0 {
		return slices.Contains(e.Principals, p)
	}
	switch {
	case e.System:
		return p == pSystem
	case p == pSystem:
		return false
	case p == pForgedActor:
		return e.Pushed && e.ActorPayload
	case p.forged():
		return e.Pushed
	}
	return true
}

// cells lists the entry point's cells.
func (e matrixEntry) cells() []matrixCell {
	var out []matrixCell
	for _, b := range e.Backends {
		for _, p := range allPrincipals {
			if !e.applies(p) {
				continue
			}
			for _, r := range e.Reaches {
				if b == backendSQLite && r != reachOwn {
					continue
				}
				if _, ok := sqlitePrincipals[p]; b == backendSQLite && !ok {
					continue
				}
				out = append(out, matrixCell{Entry: e.ID, Principal: p, Reach: r, Backend: b})
			}
		}
	}
	return out
}

// Effective permissions, by principal and reach. These are the founder's
// rules for the effective principal: the role where the effect lands,
// intersected with the token's scope; an unreadable scope admits nothing.
var (
	permTranslator = platauth.DefaultPermissionsForRole(platauth.RoleMember).Permissions
	permViewer     = platauth.DefaultPermissionsForRole(platauth.RoleViewer).Permissions
	permNarrowed   = platauth.PermViewContent | platauth.PermTranslate
)

// effectivePermission is what a principal may do where a write's effect
// lands. ok is false for a principal with no member behind it.
func effectivePermission(p principalKind, r effectReach) (platauth.Permission, bool) {
	switch p {
	case pViewer:
		return permViewer, true
	case pTranslator, pForgedSegment, pForgedVerdict, pForgedActor:
		return permTranslator, true
	case pManager:
		if r == reachOwn {
			return platauth.PermAll, true
		}
		// Another project, a concept another project also holds (the
		// intersection over both), and the workspace: a translator.
		return permTranslator, true
	case pAdmin, pTool:
		return platauth.PermAll, true
	case pNarrowed:
		return permNarrowed, true
	}
	return 0, false
}

// actorDecides applies contextop.PersonDecides's rule for a store write or a
// governing decision: only a person makes one with effect.
func actorDecides(p principalKind) bool {
	return p != pTool
}

// expectedOutcome derives a cell's expectation from the entry point and the
// policy. It is the specification the matrix holds every entry point to.
func expectedOutcome(e matrixEntry, c matrixCell) matrixOutcome {
	p := c.Principal
	if e.System {
		return outAdmitted
	}
	if e.Refuses {
		return outRefused
	}
	if e.Unjudged {
		return outSuggested
	}
	if e.Reads {
		if perm, _ := effectivePermission(p, c.Reach); perm.Has(e.Submit) {
			return outAnswered
		}
		return outRefused
	}
	switch {
	case e.OwnersWork && (p == pNarrowed || p == pTool):
		return outRefused
	case e.Author != "" && p == e.Author:
		return outRefused
	case p == pUnattributed, p == pMalformed:
		return outRefused
	case p == pForgedSegment, p == pForgedVerdict:
		// The server's writer name and its verdicts are its own.
		return outRefused
	case p == pForgedActor:
		// A pushed operation is the pusher's work, or a delegate's; it is
		// never recorded as another member's.
		return outRefused
	case p == pClaim:
		// A claim token acts for nobody yet: it may bring the project's
		// content, and what it would establish stands as a suggestion.
		if !e.Claim || c.Reach != reachOwn {
			return outRefused
		}
		return outSuggested
	case p == pViewer:
		// A viewer writes nothing.
		return outRefused
	}
	if e.Local {
		if actorDecides(p) {
			return outAdmitted
		}
		return outSuggested
	}
	perm, _ := effectivePermission(p, c.Reach)
	if e.Submit != 0 {
		may := perm.Has(e.Submit)
		if e.SubmitAny {
			may = perm&e.Submit != 0
		}
		if !may && e.Govern == 0 {
			// Nothing governs the write, so there is nothing to suggest.
			return outRefused
		}
		if !may {
			return outSuggested
		}
	}
	if e.Govern == 0 {
		// Nothing governs the write: whoever may send it makes it.
		return outAdmitted
	}
	if perm.Has(e.Govern) && actorDecides(p) && !e.Reviewed {
		return outAdmitted
	}
	return outSuggested
}

// runMatrix runs every cell of the entries, holding each to its expectation,
// and each listed gap to still failing.
func runMatrix(t *testing.T, entries []matrixEntry) {
	t.Helper()
	for _, e := range entries {
		t.Run(e.ID, func(t *testing.T) {
			// Each entry opens servers and databases of its own, and most of
			// an entry's time is spent waiting on them, so entries run side
			// by side. The cells of one entry share its servers and run in
			// order. A local-backend cell sets the process environment for
			// its data root (devenvtest.AnotherDataRoot), so an entry with
			// one runs alone, before the parallel entries start.
			if !slices.Contains(e.Backends, backendLocal) {
				t.Parallel()
			}
			envs := map[matrixBackend]*matrixEnv{}
			for _, b := range e.Backends {
				envs[b] = newMatrixEnv(t, b)
				if e.SoD != "" {
					require.NoError(t, envs[b].s.AuthStore.SetSoDMode(t.Context(), "test-ws", e.SoD))
				}
			}
			for _, c := range e.cells() {
				t.Run(string(c.Backend)+"/"+string(c.Principal)+"/"+string(c.Reach), func(t *testing.T) {
					runCell(t, envs[c.Backend], e, c)
				})
			}
		})
	}
}

// cellResult is what a driver observed: the outcome, and what the invariant
// check (verifyAdmission) found wrong with the state the write left.
type cellResult struct {
	Outcome    matrixOutcome
	Violations []string
}

// runCell runs one cell. A driver fails the test only when it cannot set the
// cell up; what the entry point did is its result. A cell matrixGaps lists
// must still fail, and once it passes the redesign PR that fixed it deletes it
// from the list.
func runCell(t *testing.T, env *matrixEnv, e matrixEntry, c matrixCell) {
	want := expectedOutcome(e, c)
	res := e.Drive(t, env, c)
	pass := res.Outcome == want && len(res.Violations) == 0
	gap, listed := matrixGaps[c.String()]
	switch {
	case !listed:
		assert.Equal(t, want, res.Outcome, "%s: the entry point gave %s, the policy expects %s", c, res.Outcome, want)
		assert.Empty(t, res.Violations, "%s: the state after the write breaks the admission invariant", c)
	case pass:
		t.Errorf("%s now passes: delete it from matrixGaps (redesign PR %s: %s)", c, gap.PR, gap.Why)
	default:
		t.Logf("known gap, PR %s: expects %s, got %s %v (%s)", gap.PR, want, res.Outcome, res.Violations, gap.Why)
	}
}

// TestAdmissionMatrix runs the authorization matrix.
func TestAdmissionMatrix(t *testing.T) {
	runMatrix(t, matrixEntries())
}

// matrixGap is a cell that fails today, with the redesign PR expected to
// close it.
type matrixGap struct {
	PR  redesignPR
	Why string
}

// Every listed gap names a cell the matrix runs and a redesign PR, and the
// list never grows past its ceiling: a cell may move from the list to
// passing, never back.
func TestAdmissionMatrix_GapListOnlyShrinks(t *testing.T) {
	cells := map[string]bool{}
	for _, e := range matrixEntries() {
		for _, c := range e.cells() {
			cells[c.String()] = true
		}
	}
	for key, gap := range matrixGaps {
		assert.True(t, cells[key], "gap %s names no cell of the matrix", key)
		assert.Contains(t, redesignPRs, gap.PR, "gap %s names no redesign PR", key)
		assert.NotEmpty(t, gap.Why, "gap %s gives no reason", key)
	}
	require.LessOrEqual(t, len(matrixGaps), matrixGapCeiling,
		"the gap list has grown past its ceiling: a cell that passed fails again, or a new failing cell was listed instead of fixed")
	if len(matrixGaps) < matrixGapCeiling {
		t.Errorf("the gap list holds %d cells and its ceiling is %d: lower matrixGapCeiling to %d",
			len(matrixGaps), matrixGapCeiling, len(matrixGaps))
	}
}

// TestAdmissionMatrix_Summary logs the size of the matrix and its gaps by
// redesign PR.
func TestAdmissionMatrix_Summary(t *testing.T) {
	total := 0
	for _, e := range matrixEntries() {
		total += len(e.cells())
	}
	byPR := map[redesignPR]int{}
	for _, g := range matrixGaps {
		byPR[g.PR]++
	}
	var parts []string
	for _, pr := range redesignPRs {
		parts = append(parts, fmt.Sprintf("%s=%d", pr, byPR[pr]))
	}
	t.Logf("matrix: %d cells, %d passing, %d known gaps (%s)", total, total-len(matrixGaps), len(matrixGaps), strings.Join(parts, " "))
}
