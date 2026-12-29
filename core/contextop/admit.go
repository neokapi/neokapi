package contextop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/contextop/optypes"

	"github.com/neokapi/neokapi/core/workspace"
)

// Admission. Admit decides what an append to a project's log does, on every
// venue. It judges each operation once, when the venue accepts it, by the
// principal that appends it where the effect lands, and hands the venue's
// transaction the operations with what it decided. Readers apply that record.
//
// A governed operation its author may not make stands as a suggestion. A
// viewer, unattributed input and unreadable input are refused, and so is a
// write nothing governs that its author may not make.

// Outcome is what admission decided about one operation.
type Outcome string

const (
	// Admitted operations take effect.
	Admitted Outcome = "admitted"
	// Suggested operations stand as suggestions until a person decides
	// about them.
	Suggested Outcome = "suggested"
	// Refused operations are not appended.
	Refused Outcome = "refused"
)

// Landing is where an operation's effect lands: projects by the venue's
// ids, and the whole workspace.
type Landing struct {
	Projects  []string
	Workspace bool
	// Points are the points a store write governs, for a principal whose
	// grants reach less than everything. A context operation's are read from
	// the operation.
	Points []Point
}

// Point is one point a write governs.
type Point struct {
	// At are its coordinates. With none it is the whole project.
	At map[string]string
	// Name says in the writer's words what the write puts there. It is empty
	// for something the writer did not name.
	Name string
}

// Authority is what a principal may do, as its venue resolves it.
type Authority interface {
	// Writes reports whether the principal may append to the project's log
	// at all. A viewer may not.
	Writes() bool
	// Holds reports whether the principal holds need at every place the
	// landing names. NeedNothing is held by any principal that writes.
	Holds(need Need, at Landing) bool
	// Reaches reports whether the principal's grants reach every point, each
	// a set of coordinates, in the log's project and in every project the
	// landing names; an empty point is the whole project.
	Reaches(points []map[string]string, at Landing) bool
}

// SystemAuthority is an Authority that vouches for a write the venue makes
// on its own account, one it checked against its closed set of system
// writes. No person decides such a write, so PersonDecides does not judge it.
type SystemAuthority interface {
	SystemWrite(ctx context.Context, op workspace.Op) bool
}

// systemWrite reports a write the authority vouches for as a system write.
func systemWrite(ctx context.Context, a Authority, op workspace.Op) bool {
	s, ok := a.(SystemAuthority)
	return ok && s.SystemWrite(ctx, op)
}

// AdmitPrincipal is who appends: the actor PersonDecides judges, and what it
// may do. An actor with no kind is unattributed, and refused.
type AdmitPrincipal struct {
	Actor     optypes.Actor
	Authority Authority
}

// AdmitProject is the project whose log an append lands in, and what Admit
// needs to read from its venue.
type AdmitProject struct {
	// Key is the project key every operation must carry.
	Key workspace.ProjectKey
	// Pushed reports that the operations came by push, from a checkout,
	// rather than through the venue's own routes. A setting that changes only
	// through those routes (SettingRule.Routed) is refused in a push.
	Pushed bool
	// Landing returns where an operation's effect lands beyond this project,
	// for a kind whose reach is wider than the project. Nil, or a nil
	// Landing, lands a shared write in this project alone and a workspace
	// write in the workspace.
	Landing func(ctx context.Context, op workspace.Op, rule KindRule, byID map[string]workspace.Op) (Landing, error)
	// SettingNames reads the names a settings write puts or removes. Nil
	// refuses every settings write.
	SettingNames func(ctx context.Context, op workspace.Op) ([]string, error)
	// Base reads the operation a write of a chained kind (KindRule.Chained)
	// was written over: "" for the first of its kind. Nil refuses every
	// write of a chained kind.
	Base func(ctx context.Context, op workspace.Op) (string, error)
	// Now is the venue's clock, which a write of a chained kind may not run
	// ahead of by more than MaxChainedAhead. Nil reads time.Now.
	Now func() time.Time
	// Answer reports that the operations are one answer, such as the two
	// sides of a decision: when any of them stands as a suggestion, every
	// governed one does (AsSuggestions). A push carries many answers and
	// leaves it false.
	Answer bool
	// Recorded checks the actor a fresh operation records in its payload
	// (PayloadActor), the zero Actor when it records none. An error refuses
	// the append. Nil checks nothing. An operation the log holds is not
	// checked: it arrives again as it was admitted.
	Recorded func(ctx context.Context, op workspace.Op, actor optypes.Actor) error
}

// Admission is what Admit hands a log transaction to write, all of it or
// nothing: the operations appended, in order, the governed operations that
// take effect, and those that stand as suggestions.
type Admission struct {
	Ops      []workspace.Op
	Admitted []string
	Demoted  []string
	// Reinstated names held operations an earlier verdict demoted that the
	// principal may make: the venue records that they now take effect.
	Reinstated []string
	// Latest is the newest operation id the log holds with the append, so a
	// verdict recorded beside it sorts after every operation it names.
	Latest string
}

// LogTx is a project's log on one transaction: what Admit reads, and where
// it writes what it decided. Select and Put run on the same transaction, so
// nothing appends between the reading and the writing.
type LogTx interface {
	// Select returns every operation the log holds, as the transaction reads
	// it.
	Select(ctx context.Context) ([]workspace.Op, error)
	// Put appends the operations and records the admission beside them.
	Put(ctx context.Context, a Admission) error
}

// Judgement is what admission decided about one operation.
type Judgement struct {
	Op      workspace.Op
	Outcome Outcome
	// Why says why an operation was kept as a suggestion or refused.
	Why string
	// Outside names what the operation puts outside the coordinates its
	// principal holds (Point.Name), when that is why it is a suggestion.
	Outside []string
}

// Judged is what Admit decided about each operation it was given that the
// log did not hold, in order. Held lists those the log held already, which
// change nothing.
type Judged struct {
	Ops  []Judgement
	Held []string
	// Reinstated names the held operations, demoted before, that this
	// append admits.
	Reinstated []string
	// Alone names the admitted operations that change a governed rule and would
	// have waited for another member's approval, had there been a member to give
	// it. The one who sent them decided them alone.
	Alone []string
}

// IDs returns the ids of the operations admission decided o for.
func (j Judged) IDs(o Outcome) []string {
	var out []string
	for _, x := range j.Ops {
		if x.Outcome == o {
			out = append(out, x.Op.ID)
		}
	}
	return out
}

// Outside names what the judged operations put outside the coordinates their
// principal holds (Judgement.Outside), each once, in order.
func (j Judged) Outside() []string {
	var out []string
	for _, x := range j.Ops {
		out = append(out, x.Outside...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Outcome returns what admission decided about the operation with id, and
// false for one it did not judge.
func (j Judged) Outcome(id string) (Outcome, bool) {
	for _, x := range j.Ops {
		if x.Op.ID == id {
			return x.Outcome, true
		}
	}
	return "", false
}

// RefusalReason classifies why admission refused an append.
type RefusalReason string

const (
	// RefusedUnattributed is input no principal is named for.
	RefusedUnattributed RefusalReason = "unattributed"
	// RefusedNoWrite is a principal that may not write to the log: a viewer.
	RefusedNoWrite RefusalReason = "no_write"
	// RefusedUnknownKind is a kind the registry does not list.
	RefusedUnknownKind RefusalReason = "unknown_kind"
	// RefusedSystem is a kind only the venue records.
	RefusedSystem RefusalReason = "system"
	// RefusedUnreadable is an operation whose subject, target or settings
	// cannot be read, or that carries another project's key.
	RefusedUnreadable RefusalReason = "unreadable"
	// RefusedConflict is an operation id the log holds with other content.
	RefusedConflict RefusalReason = "conflict"
	// RefusedStale is a write of a chained kind (KindRule.Chained) written
	// over governance that another write has since replaced, so its base
	// differs from the head of its kind. AdmitError.Head names the head.
	RefusedStale RefusalReason = "stale"
	// RefusedOrder is a write of a chained kind whose id does not sort after
	// its base and the head of its kind, or whose id names an instant more
	// than MaxChainedAhead past the venue's clock. A chain's ids rise with
	// the order the venue admitted its writes in, so no write can name a
	// future that places it after writes admitted later.
	RefusedOrder RefusalReason = "order"
	// RefusedRouted is a pushed write to a setting that changes only through
	// the venue's own routes.
	RefusedRouted RefusalReason = "routed"
	// RefusedPermission is a write nothing governs whose author lacks its
	// need, or a governing write with no suggestion form that its author may
	// not make. Neither has a suggestion form.
	RefusedPermission RefusalReason = "permission"
	// RefusedActor is an operation whose recorded actor the venue does not
	// accept from its author (AdmitProject.Recorded): one that names another
	// account than the one that sent it.
	RefusedActor RefusalReason = "actor"
	// RefusedBothChanged is a pushed write of a field that another member
	// changed too, when neither had seen what the other wrote. Err says which
	// term or voice it is about.
	RefusedBothChanged RefusalReason = "both_changed"
)

// AdmitError refuses an append, naming the operation and why. Nothing of the
// append is written. It wraps ErrRefused.
type AdmitError struct {
	Reason RefusalReason
	Op     string
	Kind   string
	// Need is set for RefusedPermission, and Setting for a settings write.
	Need    Need
	Setting string
	// Head is set for RefusedStale: the head the write was not written over,
	// "" when the log holds none.
	Head string
	Err  error
}

// staleWrite says why a write of a chained kind was refused (RefusedStale).
// governance.write is the one kind with a chain, and the person who pushed it
// knows it as kapi.yaml.
const staleWrite = "the settings in kapi.yaml were changed on the server after this checkout read them. " +
	"Bring that change into your kapi.yaml, then push again"

func (e *AdmitError) Error() string {
	if e.Reason == RefusedStale {
		return staleWrite
	}
	var b strings.Builder
	if e.Op != "" {
		fmt.Fprintf(&b, "operation %s (%s): ", workspace.ShortOpID(e.Op), e.Kind)
	}
	switch e.Reason {
	case RefusedUnattributed:
		b.WriteString("no principal is named for the write")
	case RefusedNoWrite:
		b.WriteString("the principal may not write to the project's context")
	case RefusedUnknownKind:
		b.WriteString("the kind is not one a project's context can contain")
	case RefusedSystem:
		b.WriteString("only the venue records an operation of this kind")
	case RefusedConflict:
		b.WriteString("the project has an operation with this id and other content")
	case RefusedOrder:
		b.WriteString("its id does not follow the head of its kind, or has a time ahead of the venue's clock")
	case RefusedActor:
		b.WriteString("it is recorded as another account's work")
	case RefusedBothChanged:
		b.WriteString("another member changed the same field")
	case RefusedRouted:
		fmt.Fprintf(&b, "the setting %s changes only through the venue's own routes", e.Setting)
	case RefusedPermission:
		if e.Setting != "" {
			fmt.Fprintf(&b, "the setting %s needs the %s permission", e.Setting, e.Need)
		} else {
			fmt.Fprintf(&b, "it needs the %s permission", e.Need)
		}
	default:
		b.WriteString("it cannot be read")
	}
	if e.Err != nil {
		b.WriteString(": ")
		b.WriteString(e.Err.Error())
	}
	return b.String()
}

// Is reports ErrRefused.
func (e *AdmitError) Is(target error) bool { return target == ErrRefused }

// Unwrap returns the cause.
func (e *AdmitError) Unwrap() error { return e.Err }

// Admit judges ops, which p appends to the project's log on tx, and writes
// them with what it decided. An operation the log holds already, with the
// same content, is left as it is. When any operation is refused, nothing is
// written and the error is an *AdmitError naming it; Judged then holds what
// was decided before it.
func Admit(ctx context.Context, tx LogTx, p AdmitPrincipal, project AdmitProject, ops []workspace.Op) (Judged, error) {
	out, adm, err := Judge(ctx, tx, p, project, ops)
	if err != nil {
		return out, err
	}
	if project.Answer && len(out.IDs(Suggested)) > 0 {
		out, adm = AsSuggestions(out, adm)
	}
	if err := tx.Put(ctx, adm); err != nil {
		return out, err
	}
	return out, nil
}

// AnswerWhy says why an operation of an answer stands as a suggestion when
// another operation of the same answer does.
const AnswerWhy = "another part of the same answer is beyond the principal's reach, and an answer applies as a whole or not at all"

// Judge decides ops as Admit does and returns what Admit would write,
// writing nothing. A venue that appends one answer to several logs judges
// each with Judge, and writes each with LogTx.Put once it knows whether the
// answer stands (AsSuggestions).
func Judge(ctx context.Context, tx LogTx, p AdmitPrincipal, project AdmitProject, ops []workspace.Op) (Judged, Admission, error) {
	var out Judged
	if p.Actor.Kind == "" {
		return out, Admission{}, &AdmitError{Reason: RefusedUnattributed}
	}
	if p.Authority == nil || !p.Authority.Writes() {
		return out, Admission{}, &AdmitError{Reason: RefusedNoWrite}
	}
	held, err := tx.Select(ctx)
	if err != nil {
		return out, Admission{}, err
	}
	byID := make(map[string]workspace.Op, len(held)+len(ops))
	latest := ""
	for _, op := range held {
		byID[op.ID] = op
		latest = max(latest, op.ID)
	}
	demoted := workspace.Demoted(held)
	var fresh, again []workspace.Op
	for _, op := range ops {
		if have, ok := byID[op.ID]; ok {
			if !SameOp(have, op) {
				return out, Admission{}, &AdmitError{Reason: RefusedConflict, Op: op.ID, Kind: op.Kind}
			}
			out.Held = append(out.Held, op.ID)
			if demoted[op.ID] {
				again = append(again, op)
			}
			continue
		}
		byID[op.ID] = op
		latest = max(latest, op.ID)
		fresh = append(fresh, op)
	}
	adm := Admission{Ops: fresh, Latest: latest}
	heads := chainHeads(held, demoted)
	// A judgement is upgraded, never downgraded. A held operation that
	// stands as a suggestion, arriving again with the same content from a
	// principal who may make it, is reinstated. A held operation that took
	// effect stays as it is, whoever sends it again.
	for _, op := range again {
		j, err := judge(ctx, p, project, op, byID)
		if err != nil {
			return out, Admission{}, err
		}
		// A suggestion of a chained kind is reinstated only over the head
		// it was written over. One written over governance that has since
		// been replaced stays a suggestion: taking effect now would undo
		// what replaced it.
		if rule, _ := RuleOf(op.Kind); rule.Chained && j.Outcome == Admitted {
			if checkBase(ctx, project, op, heads[op.Kind]) != nil {
				continue
			}
			heads[op.Kind] = op.ID
		}
		if j.Outcome == Admitted {
			adm.Reinstated = append(adm.Reinstated, op.ID)
			out.Reinstated = append(out.Reinstated, op.ID)
		}
	}
	for _, op := range fresh {
		if refused := checkShape(op); refused != nil {
			return out, Admission{}, refused
		}
		if project.Recorded != nil {
			if err := project.Recorded(ctx, op, PayloadActor(op)); err != nil {
				return out, Admission{}, err
			}
		}
		j, err := judge(ctx, p, project, op, byID)
		if err != nil {
			return out, Admission{}, err
		}
		rule, _ := RuleOf(op.Kind)
		if rule.Chained {
			if err := checkBase(ctx, project, op, heads[op.Kind]); err != nil {
				return out, Admission{}, err
			}
		}
		out.Ops = append(out.Ops, j)
		switch {
		case j.Outcome == Suggested:
			adm.Demoted = append(adm.Demoted, op.ID)
		case rule.Governs():
			adm.Admitted = append(adm.Admitted, op.ID)
			if rule.Chained {
				heads[op.Kind] = op.ID
			}
		}
	}
	return out, adm, nil
}

// chainHeads returns, for each chained kind (KindRule.Chained), the head the
// log holds: the last operation of the kind, in the order the log holds
// them, that no verdict demotes. The order is the venue's accept order
// (LogTx.Select), never the operations' ids: an id is the writer's to
// choose.
func chainHeads(held []workspace.Op, demoted map[string]bool) map[string]string {
	heads := map[string]string{}
	for _, op := range held {
		if rule, err := RuleOf(op.Kind); err == nil && rule.Chained && !demoted[op.ID] {
			heads[op.Kind] = op.ID
		}
	}
	return heads
}

// MaxChainedAhead is how far past the venue's clock the instant a chained
// write's id names may be.
const MaxChainedAhead = 10 * time.Minute

// checkBase refuses a write of a chained kind not written over head, or
// whose id does not sort after its base and head or runs ahead of the
// venue's clock (RefusedOrder).
func checkBase(ctx context.Context, project AdmitProject, op workspace.Op, head string) error {
	if project.Base == nil {
		return &AdmitError{Reason: RefusedUnreadable, Op: op.ID, Kind: op.Kind, Err: errors.New("the venue reads no base")}
	}
	base, err := project.Base(ctx, op)
	if err != nil {
		return &AdmitError{Reason: RefusedUnreadable, Op: op.ID, Kind: op.Kind, Err: err}
	}
	if base != head {
		return &AdmitError{Reason: RefusedStale, Op: op.ID, Kind: op.Kind, Head: head}
	}
	now := time.Now
	if project.Now != nil {
		now = project.Now
	}
	at, ok := workspace.OpIDTime(op.ID)
	if !ok || op.ID <= base || at.After(now().Add(MaxChainedAhead)) {
		return &AdmitError{Reason: RefusedOrder, Op: op.ID, Kind: op.Kind, Head: head}
	}
	return nil
}

// AsSuggestions turns an answer into a suggestion. An answer, such as a
// decision with two sides or one write recorded in several logs, stands or
// falls together: when any of its operations is beyond its principal's
// reach, every governed operation the admission would admit stands as a
// suggestion instead (AnswerWhy), and no held operation is reinstated.
func AsSuggestions(j Judged, a Admission) (Judged, Admission) {
	return AsSuggestionsOf(j, a, func(string) bool { return true })
}

// AsSuggestionsOf is AsSuggestions for an append with several answers: in
// reports the operations, by id, of the answers that become suggestions. The
// others stay as they were judged.
func AsSuggestionsOf(j Judged, a Admission, in func(id string) bool) (Judged, Admission) {
	demote := map[string]bool{}
	a.Demoted = slices.Clone(a.Demoted)
	var admitted []string
	for _, id := range a.Admitted {
		if in(id) {
			demote[id] = true
			a.Demoted = append(a.Demoted, id)
		} else {
			admitted = append(admitted, id)
		}
	}
	a.Admitted = admitted
	a.Reinstated = slices.DeleteFunc(slices.Clone(a.Reinstated), in)
	j.Reinstated = slices.DeleteFunc(slices.Clone(j.Reinstated), in)
	ops := slices.Clone(j.Ops)
	for i := range ops {
		if demote[ops[i].Op.ID] {
			ops[i].Outcome, ops[i].Why = Suggested, AnswerWhy
		}
	}
	j.Ops = ops
	return j, a
}

// JudgeHeld decides an operation the log holds as if p made it now, where byID
// holds the log by operation id. It records nothing.
func JudgeHeld(ctx context.Context, p AdmitPrincipal, project AdmitProject, op workspace.Op, byID map[string]workspace.Op) (Judgement, error) {
	return judge(ctx, p, project, op, byID)
}

// judge decides one operation against the log as byID holds it.
func judge(ctx context.Context, p AdmitPrincipal, project AdmitProject, op workspace.Op, byID map[string]workspace.Op) (Judgement, error) {
	refuse := func(reason RefusalReason, err error) (Judgement, error) {
		return Judgement{}, &AdmitError{Reason: reason, Op: op.ID, Kind: op.Kind, Err: err}
	}
	if op.ID == "" {
		return refuse(RefusedUnreadable, errors.New("the operation has no id"))
	}
	if project.Key != "" && op.Project != project.Key {
		return refuse(RefusedUnreadable, fmt.Errorf("it has project key %s, not %s", op.Project, project.Key))
	}
	rule, err := RuleOf(op.Kind)
	if err != nil {
		return refuse(RefusedUnknownKind, nil)
	}
	if rule.System {
		return refuse(RefusedSystem, nil)
	}
	needs, err := needsOf(ctx, project, op, rule, byID)
	if err != nil {
		return Judgement{}, err
	}
	landing, err := landingOf(ctx, project, op, rule, byID)
	if err != nil {
		return refuse(RefusedUnreadable, err)
	}

	why := ""
	actor := actorOf(p.Actor, op, rule)
	if t, ok := transitionOf(actor, op, rule); ok && !ownedByMembers(rule, needs) && !systemWrite(ctx, p.Authority, op) {
		if err := PersonDecides(t); err != nil {
			why = err.Error()
		}
	}
	for _, n := range needs {
		if !p.Authority.Holds(n.need, landing) {
			if why == "" {
				why = fmt.Sprintf("it needs the %s permission where it lands", n.need)
			}
			if !rule.Governs() || !rule.Suggests {
				return Judgement{}, &AdmitError{Reason: RefusedPermission, Op: op.ID, Kind: op.Kind, Need: n.need, Setting: n.setting}
			}
		}
	}
	var outside []string
	if why == "" && rule.Governs() {
		points := landing.Points
		if rule.Context() {
			at, err := pointsOf(ctx, op, byID)
			if err != nil {
				return refuse(RefusedUnreadable, err)
			}
			points = make([]Point, len(at))
			for i, coordinates := range at {
				points[i].At = coordinates
			}
		}
		for _, point := range points {
			if p.Authority.Reaches([]map[string]string{point.At}, landing) {
				continue
			}
			why = "it governs a point outside the coordinates the principal holds"
			if point.Name != "" && !slices.Contains(outside, point.Name) {
				outside = append(outside, point.Name)
			}
		}
	}
	if why == "" {
		return Judgement{Op: op, Outcome: Admitted}, nil
	}
	if rule.Governs() && rule.Suggests {
		return Judgement{Op: op, Outcome: Suggested, Why: why, Outside: outside}, nil
	}
	return Judgement{}, &AdmitError{Reason: RefusedPermission, Op: op.ID, Kind: op.Kind, Err: errors.New(why)}
}

// ownedByMembers reports a settings write whose every setting needs nothing,
// such as a pinned collection: it belongs to the members who pin and governs
// no content, so no PersonDecides applies to it.
func ownedByMembers(rule KindRule, needs []opNeed) bool {
	if rule.Need != NeedSetting || len(needs) == 0 {
		return false
	}
	for _, n := range needs {
		if n.need != NeedNothing {
			return false
		}
	}
	return true
}

// opNeed is one need of an operation, and the setting it is for.
type opNeed struct {
	need    Need
	setting string
}

// needsOf returns what an operation's author needs: one need, or one per
// setting a settings write names.
func needsOf(ctx context.Context, project AdmitProject, op workspace.Op, rule KindRule, byID map[string]workspace.Op) ([]opNeed, error) {
	unreadable := func(err error) ([]opNeed, error) {
		return nil, &AdmitError{Reason: RefusedUnreadable, Op: op.ID, Kind: op.Kind, Err: err}
	}
	if rule.Need != NeedSetting {
		need, err := NeedOf(op, byID)
		if err != nil {
			return unreadable(err)
		}
		if need == NeedRefused {
			return unreadable(errors.New("no permission meets what it needs"))
		}
		return []opNeed{{need: need}}, nil
	}
	if project.SettingNames == nil {
		return unreadable(errors.New("the venue reads no setting names"))
	}
	names, err := project.SettingNames(ctx, op)
	if err != nil {
		return unreadable(err)
	}
	out := make([]opNeed, 0, len(names))
	for _, name := range names {
		r := SettingRuleOf(name)
		if r.Routed && project.Pushed {
			return nil, &AdmitError{Reason: RefusedRouted, Op: op.ID, Kind: op.Kind, Setting: name}
		}
		if r.Need == NeedRefused {
			return nil, &AdmitError{Reason: RefusedPermission, Op: op.ID, Kind: op.Kind, Setting: name}
		}
		out = append(out, opNeed{need: r.Need, setting: name})
	}
	return out, nil
}

// landingOf returns where an operation's effect lands.
func landingOf(ctx context.Context, project AdmitProject, op workspace.Op, rule KindRule, byID map[string]workspace.Op) (Landing, error) {
	if rule.Reach != ReachProject && project.Landing != nil {
		return project.Landing(ctx, op, rule, byID)
	}
	if rule.Reach == ReachWorkspace {
		return Landing{Workspace: true}, nil
	}
	return Landing{}, nil
}

// actorOf is the actor PersonDecides judges an operation by: the
// principal's, unless the principal is a person and the operation's payload
// names an agent or a tool. A payload may narrow who acts, never widen it.
func actorOf(principal optypes.Actor, op workspace.Op, rule KindRule) optypes.Actor {
	if principal.Kind != optypes.ActorPerson || !rule.Context() {
		return principal
	}
	if a := PayloadActor(op); a.Kind != "" && a.Kind != optypes.ActorPerson {
		return a
	}
	return principal
}

// PayloadActor is the actor an operation's payload records under "actor",
// the zero Actor when it records none or cannot be read.
func PayloadActor(op workspace.Op) optypes.Actor {
	var body struct {
		Actor optypes.Actor `json:"actor"`
	}
	if len(op.Payload) == 0 || json.Unmarshal(op.Payload, &body) != nil {
		return optypes.Actor{}
	}
	return body.Actor
}

// transitionOf is the transition PersonDecides judges an operation as. A
// store write is a direct edit, and one that lands in the whole workspace
// widens too. A withdrawal is its author's to decide in the ledger that
// records it, against the suggestion it takes back, so admission asks
// nothing of it; nor of a write that governs nothing outside the ledger.
func transitionOf(actor optypes.Actor, op workspace.Op, rule KindRule) (Transition, bool) {
	if !rule.Context() {
		if !rule.Governs() {
			return Transition{}, false
		}
		return Transition{Actor: actor, Kind: KindEdit, Widening: rule.Reach == ReachWorkspace}, true
	}
	kind := Kind(strings.TrimPrefix(op.Kind, OpKindPrefix))
	if kind == KindWithdraw {
		return Transition{}, false
	}
	return Transition{Actor: actor, Kind: kind, Widening: kind == KindWiden}, true
}

// SameOp reports whether two readings of one operation id say the same
// thing.
func SameOp(a, b workspace.Op) bool {
	if a.ID != b.ID || a.Kind != b.Kind || a.Project != b.Project || a.Address != b.Address ||
		a.Subject != b.Subject || !a.At.Equal(b.At) {
		return false
	}
	return compactPayload(a.Payload) == compactPayload(b.Payload)
}

// compactPayload renders a payload without insignificant whitespace, and as
// it stands when it is not JSON.
func compactPayload(raw []byte) string {
	var buf bytes.Buffer
	if json.Compact(&buf, raw) != nil {
		return string(raw)
	}
	return buf.String()
}

// pointsOf returns the points a governing context operation governs. An
// operation that acts on another governs the point of the operation it
// names, and its own coordinates when it carries any; a widening governs the
// point it widens to even when that is the whole project. Any other
// operation governs its own coordinates, and one with none governs the
// whole project. An establishment settling records over the log follows from
// the log rather than anyone's reach, and governs no point of its author's.
func pointsOf(ctx context.Context, op workspace.Op, byID map[string]workspace.Op) ([]map[string]string, error) {
	kind := Kind(strings.TrimPrefix(op.Kind, OpKindPrefix))
	if kind == KindEstablish && FollowsFromLog(ctx, op, byID) {
		return nil, nil
	}
	own, target := ScopeOf(op)
	var points []map[string]string
	if target == "" || len(own) > 0 || kind == KindWiden {
		points = append(points, own)
	}
	if target != "" {
		t, ok := byID[target]
		if !ok {
			return nil, &UnreadableError{ID: op.ID, Kind: op.Kind, Target: target}
		}
		at, _ := ScopeOf(t)
		points = append(points, at)
	}
	if len(points) == 0 {
		points = append(points, nil)
	}
	return points, nil
}

// ScopeOf reads the coordinates and the target a context operation's
// payload carries.
func ScopeOf(op workspace.Op) (coordinates map[string]string, target string) {
	var body struct {
		Scope struct {
			Coordinates map[string]string `json:"coordinates"`
		} `json:"scope"`
		Target string `json:"target"`
	}
	if len(op.Payload) > 0 {
		_ = json.Unmarshal(op.Payload, &body)
	}
	return body.Scope.Coordinates, body.Target
}

// FollowsFromLog reports whether an establish operation is one settling
// records over the operations byID holds below its id, under PersonDecides,
// with its content address and its payload byte for byte. Such an
// establishment follows from the log rather than from anyone's say-so.
func FollowsFromLog(ctx context.Context, op workspace.Op, byID map[string]workspace.Op) bool {
	log := &settleLog{}
	for id, held := range byID {
		// Settling records an operation with an id above every one it read,
		// so only those below the establishment's id were its evidence.
		if id < op.ID {
			log.ops = append(log.ops, held)
		}
	}
	slices.SortFunc(log.ops, func(a, b workspace.Op) int { return strings.Compare(a.ID, b.ID) })
	for i := range log.ops {
		log.ops[i].Seq = int64(i + 1)
	}
	if _, err := NewLedger(log, PersonDecides).Settle(ctx, Filter{}); err != nil {
		return false
	}
	for _, rec := range log.recorded {
		if rec.Address == op.Address && compactPayload(rec.Payload) == compactPayload(op.Payload) {
			return true
		}
	}
	return false
}

// settleLog is a log settling reads and records into without writing
// anything: what it records is kept apart, for FollowsFromLog to compare.
type settleLog struct {
	ops      []workspace.Op
	recorded []workspace.Op
}

func (l *settleLog) Select(_ context.Context, q workspace.OpQuery) ([]workspace.Op, error) {
	out := []workspace.Op{}
	for _, op := range l.ops {
		if op.Seq <= q.After ||
			(q.KindPrefix != "" && !strings.HasPrefix(op.Kind, q.KindPrefix)) ||
			(q.Project != "" && op.Project != q.Project) ||
			(q.Subject != "" && op.Subject != q.Subject) {
			continue
		}
		out = append(out, op)
	}
	return out, nil
}

func (l *settleLog) Record(_ context.Context, ops ...workspace.Op) ([]workspace.Op, error) {
	out := make([]workspace.Op, len(ops))
	for i, op := range ops {
		if op.ID == "" {
			op.ID = workspace.NewOpID(time.Now().UTC(), "")
		}
		l.recorded = append(l.recorded, op)
		out[i] = op
	}
	return out, nil
}
