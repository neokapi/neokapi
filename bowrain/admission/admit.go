// Package admission is the server's one append point to a project's log.
// Admit judges every operation a principal appends, once, with the one
// judgement core/contextop.Admit makes on every venue, and writes the
// operations, the verdict naming each it keeps as a suggestion and the
// judgement naming each governed operation it admits, in one transaction of
// the store: PostgreSQL or SQLite alike.
//
// Readers apply that record. A governed operation takes effect only when a
// judgement names it and no verdict does.
package admission

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/contextop/optypes"
	"github.com/neokapi/neokapi/core/graph"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termsinput"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// Project is the project an append lands in.
type Project struct {
	ID  string
	Key workspace.ProjectKey
}

// Batch is what a principal appends.
type Batch struct {
	// Ops are the operations to judge.
	Ops []workspace.Op
	// Objects, when set, are a push's objects, stored as they are: the
	// segments holding Ops, and the blobs and checkpoints beside them. With
	// none, Admit encodes the operations it appends into one segment under
	// Writer.
	Objects []platstore.ContextObject
	// Pushed reports that the batch came by push from a checkout rather
	// than through the server's own routes.
	Pushed bool
	// Bind binds an unbound project's context to the project's key on the
	// same transaction, so a refused append binds nothing.
	Bind bool
	// Answer reports that the operations are one answer, which stands or
	// falls together (contextop.AdmitProject.Answer): a decision, or one
	// write the server records. A push carries many answers and leaves it
	// false.
	Answer bool
	// Answers divides an Answer batch into several answers: it gives, by
	// operation id, the answer each operation belongs to. The operations of one
	// answer stand or fall together, in every part of the append, and those of
	// another don't follow them. Without it the batch is one answer. A batch that
	// decides about rules (carriesOut) is always one answer.
	Answers map[string]string
	// Repeats lists the operations of an Answer batch for which the log has an open
	// suggestion with the same content. An answer that stands as a suggestion and
	// consists of such operations, in every part of the append, is left out, and
	// Judged.Held lists its operations.
	Repeats []string
	// brings reports that the operations make what a push or an answer put in
	// force hold in another log (bring). That was judged with the first. byPush
	// says that it was a push: what an answer or an approval changes of the rules
	// in force asks for the review permission in the other project too.
	brings, byPush bool
	// carried are the operations, by id, that carry out what an answer or an
	// approval decides about term rules (carryOut).
	carried map[string]bool
	// People answers whether a name a pushed operation records is an
	// account on the server (boundActor). A pushed batch with no People
	// accepts no recorded name but its pusher's.
	People People
	// Alone names the operations of an Answer that the owner of the workspace
	// decided while nobody else could approve them, as its approval records. The
	// server records it of each that takes effect.
	Alone []string
	// Others lists the members besides an owner who review, so that a push by
	// the owner takes effect where nobody else could approve it (decidesAlone).
	// Without it every change to a governed rule in a push waits.
	Others Others
}

// People reports whether id names an account on the server: an id the
// server's readers would show as that account's.
type People func(ctx context.Context, id string) (bool, error)

// ErrKeyMismatch refuses an append that would bind a project's context to
// one key when it is bound to another. The error is a *KeyMismatchError.
var ErrKeyMismatch = errors.New("the project's context is bound to another project key")

// KeyMismatchError names the key a project's context is bound to.
type KeyMismatchError struct{ Bound, Pushed workspace.ProjectKey }

func (e *KeyMismatchError) Error() string {
	return fmt.Sprintf("the project's context is bound to project key %s, not %s", e.Bound, e.Pushed)
}

// Is reports ErrKeyMismatch.
func (e *KeyMismatchError) Is(target error) bool { return target == ErrKeyMismatch }

// Admit judges what p appends to a project's log, and writes it on tx with
// the record of the judgement: the operations, a verdict naming each kept as
// a suggestion, and a judgement naming each governed operation admitted. The
// caller commits tx. A refused append writes nothing and returns a
// *contextop.AdmitError.
//
// Every append holds the workspace's lock (ContextTx.LockWorkspace) and then
// its project's, so judgement order is append order and an append whose
// effect lands beyond its project reads the other projects' logs as they
// stand when it writes. The workspace's lock comes first on every path,
// before the terms store's own lock (termslog.Log.LockFirst) and before any
// project's, so two transactions never wait on each other in opposite
// orders.
func Admit(ctx context.Context, tx platstore.ContextTx, p principal.Principal, project Project, batch Batch) (contextop.Judged, error) {
	judged, err := AdmitAnswer(ctx, tx, p, []Part{{Project: project, Batch: batch}})
	if len(judged) == 0 {
		return contextop.Judged{}, err
	}
	return judged[0], err
}

// Part is one project's share of an append: what AdmitAnswer writes to that
// project's log.
type Part struct {
	Project Project
	Batch   Batch
}

// AdmitAnswer admits one answer that lands in several projects' logs, such as
// a terms or voice write the server records in each bound project. Every part
// is judged first. When any part's batch is an answer (Batch.Answer) and any
// operation of any part stands as a suggestion, every governed operation of
// every part does (contextop.AsSuggestions). An append with several answers
// (Batch.Answers), such as an import of terms, does so for each answer. It
// returns what was decided for each part, in order. A refused part refuses the
// whole append, and nothing is written. An answer that would add a suggestion which
// is open already is left out (Batch.Repeats).
//
// An answer about a term rule carries the write of the terms that puts the rule
// in force, or takes it out (carryOut), and stands or falls with it.
func AdmitAnswer(ctx context.Context, tx platstore.ContextTx, p principal.Principal, parts []Part) ([]contextop.Judged, error) {
	if len(parts) == 0 {
		return nil, nil
	}
	if err := tx.LockWorkspace(ctx, parts[0].Project.ID); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(parts))
	for _, part := range parts {
		ids = append(ids, part.Project.ID)
	}
	slices.Sort(ids)
	for _, id := range slices.Compact(ids) {
		if err := tx.LockContext(ctx, id); err != nil {
			return nil, err
		}
	}
	type judgedPart struct {
		lt  *logTx
		j   contextop.Judged
		adm contextop.Admission
		// carried is what the server writes with the answer (carriesOut).
		carried contextop.Admission
	}
	out := make([]judgedPart, len(parts))
	logs := &sharedReading{tx: tx}
	answer := false
	// suggested are the answers that stand as suggestions, by Batch.Answers. An
	// append that is one answer has it under the empty name.
	suggested := map[string]bool{}
	within := landsWithin(parts)
	for i, part := range parts {
		project, batch := part.Project, part.Batch
		if batch.Bind && project.Key != "" {
			now, err := tx.BindContextKey(ctx, project.ID, string(project.Key))
			if err != nil {
				return nil, err
			}
			if now != string(project.Key) {
				return nil, &KeyMismatchError{Bound: workspace.ProjectKey(now), Pushed: project.Key}
			}
		}
		lt := &logTx{
			tx: tx, project: project, pusher: p.Pusher(), batch: batch,
			logs: logs, limited: p.Limited(),
			canRead: p.At(project.ID).Has(platauth.PermViewContent),
		}
		judgedAs := Principal(p, project.ID)
		if p.Kind == principal.System {
			if err := checkSystemBatch(ctx, p, lt, batch); err != nil {
				return nil, err
			}
			judgedAs.Authority = authority{p: p, project: project.ID, system: true}
		}
		if err := lt.settleRepeat(ctx); err != nil {
			return nil, err
		}
		in := contextop.AdmitProject{
			Key:          project.Key,
			Pushed:       batch.Pushed,
			Landing:      lt.landing,
			SettingNames: lt.settingNames,
			Base:         lt.base,
			Answer:       batch.Answer,
			Recorded:     lt.recorded,
		}
		j, adm, err := contextop.Judge(ctx, lt, judgedAs, in, lt.batch.Ops)
		if err != nil {
			return nil, err
		}
		if err := errors.Join(lt.checkWrites(ctx), checkScopes(adm.Ops)); err != nil {
			return nil, err
		}
		j.Held = append(j.Held, lt.repeated...)
		if err := lt.checkAnswers(adm.Ops); err != nil {
			return nil, err
		}
		if j, adm, err = lt.waitForReview(ctx, p, j, adm); err != nil {
			return nil, err
		}
		if j, adm, err = lt.leaveToReview(ctx, p, j, adm); err != nil {
			return nil, err
		}
		if err := lt.bothChanged(ctx, adm); err != nil {
			return nil, err
		}
		if batch.Answer && p.Kind != principal.System {
			waits, err := lt.waitsWhereItLands(ctx, p, adm, within)
			if err != nil {
				return nil, err
			}
			for _, name := range waits {
				suggested[name] = true
			}
		}
		carried, holds, err := lt.carriesOut(ctx, p, judgedAs, in, adm)
		if err != nil {
			return nil, err
		}
		if len(batch.Answers) > 0 && (!holds || len(carried.Ops) > 0) {
			return nil, errors.New("admission: an append with several answers decides about no rule")
		}
		answer = answer || batch.Answer
		if !holds {
			suggested[""] = true
		}
		for _, id := range j.IDs(contextop.Suggested) {
			suggested[batch.Answers[id]] = true
		}
		out[i] = judgedPart{lt: lt, j: j, adm: adm, carried: carried}
	}
	judged := make([]contextop.Judged, len(parts))
	var before *Shared
	again := repeatedAnswers(parts, suggested)
	for i := range out {
		jp := &out[i]
		if len(again) > 0 {
			jp.j, jp.adm = jp.lt.leaveOut(jp.j, jp.adm, again)
		}
		if answer && len(suggested) > 0 {
			jp.j, jp.adm = contextop.AsSuggestionsOf(jp.j, jp.adm, func(id string) bool { return suggested[jp.lt.batch.Answers[id]] })
		}
		// The writes that carry an answer out would wait as suggestions that nobody
		// made where the answer does, so they are left out.
		if !answer || !suggested[""] {
			if err := jp.lt.carry(&jp.adm, jp.carried); err != nil {
				return nil, err
			}
		}
		if err := jp.lt.reviewedAnswer(ctx, p, jp.adm); err != nil {
			return nil, err
		}
		for _, id := range jp.lt.batch.Alone {
			if slices.Contains(jp.adm.Admitted, id) {
				jp.lt.alone = append(jp.lt.alone, id)
			}
		}
		if before == nil {
			var err error
			if before, err = jp.lt.beforeWrites(ctx, jp.lt.storeWrites(jp.adm)); err != nil {
				return nil, err
			}
		}
		judged[i] = jp.j
	}
	for _, jp := range out {
		if err := jp.lt.Put(ctx, jp.adm); err != nil {
			return nil, err
		}
	}
	// Every log has its own share by now, so none of it is brought to another
	// a second time.
	for _, jp := range out {
		writes := jp.lt.storeWrites(jp.adm)
		if err := bring(ctx, tx, p, jp.lt.project, writes, before, brought{
			whole:  len(jp.lt.batch.carried) > 0,
			byPush: jp.lt.batch.Pushed || jp.lt.batch.byPush,
			alone:  !slices.ContainsFunc(writes, func(op workspace.Op) bool { return !slices.Contains(jp.lt.alone, op.ID) }),
		}); err != nil {
			return nil, err
		}
	}
	return judged, nil
}

// landsWithin are the projects whose logs each answer of an append is recorded
// in, by Batch.Answers.
func landsWithin(parts []Part) map[string][]string {
	out := map[string][]string{}
	for _, part := range parts {
		if len(part.Batch.Answers) == 0 {
			out[""] = appendNew(out[""], part.Project.ID)
			continue
		}
		for _, name := range part.Batch.Answers {
			out[name] = appendNew(out[name], part.Project.ID)
		}
	}
	return out
}

// checkSystemBatch refuses what the system principal appends unless every
// operation is a system write it may make through admission. The principal
// writes only in the log of the project it names. One system write is a
// settling that follows from the log, as Settle records it over the
// operations the log holds, byte for byte (contextop.FollowsFromLog). The
// other is a terms write that files the context scan's candidates and nothing
// else, each limited to this project (platstore.IsScanFilingIn). A filing
// puts only concepts no write has touched or that the scan alone wrote
// (ScanWork), so it never takes over a concept a person wrote. The server's
// verdicts and judgements are written by Put, and a project's first operation
// by the store. A pushed batch is never the system's. A store accepts the
// server's mark only on a segment of system writes (platstore.SystemOp).
func checkSystemBatch(ctx context.Context, p principal.Principal, lt *logTx, batch Batch) error {
	if batch.Pushed {
		return &contextop.AdmitError{Reason: contextop.RefusedUnattributed,
			Err: errors.New("the server records its own writes; it pushes none")}
	}
	if p.ProjectID == "" || p.ProjectID != lt.project.ID {
		return &contextop.AdmitError{Reason: contextop.RefusedPermission,
			Err: errors.New("the server writes on its own account only in the log of the project it acts in")}
	}
	held, err := lt.Select(ctx)
	if err != nil {
		return err
	}
	byID := make(map[string]workspace.Op, len(held))
	for _, op := range held {
		byID[op.ID] = op
	}
	settle := contextop.OpKindPrefix + string(contextop.KindEstablish)
	filed := map[string]string{}
	for _, op := range batch.Ops {
		if op.Kind == projector.KindTerms {
			if !platstore.IsScanFilingIn(op, lt.project.ID) {
				return &contextop.AdmitError{Reason: contextop.RefusedPermission, Op: op.ID, Kind: op.Kind,
					Err: errors.New("the server writes terms on its own account only to file the context scan's candidates in the project it acts in")}
			}
			change, err := projector.InlineTermsChangeOf(op)
			if err != nil {
				return err
			}
			for _, c := range change.PutConcepts {
				filed[c.ID] = op.ID
			}
			continue
		}
		if op.Kind != settle {
			return &contextop.AdmitError{Reason: contextop.RefusedPermission, Op: op.ID, Kind: op.Kind,
				Err: errors.New("the server writes on its own account only the closed set of system writes")}
		}
		if !contextop.FollowsFromLog(ctx, op, byID) {
			return &contextop.AdmitError{Reason: contextop.RefusedUnreadable, Op: op.ID, Kind: op.Kind,
				Err: errors.New("the settling does not follow from the operations in the log")}
		}
	}
	if len(filed) == 0 {
		return nil
	}
	ids := make(map[string]bool, len(filed))
	for id := range filed {
		ids[id] = true
	}
	entries, err := ReadProjectLog(ctx, lt.tx, lt.project.ID, lt.project.Key)
	if err != nil {
		return err
	}
	scan, touched, err := ScanWork(ctx, lt.reader(), entries, ids)
	if err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		if touched[id] && !scan[id] {
			return &contextop.AdmitError{Reason: contextop.RefusedPermission, Op: filed[id], Kind: projector.KindTerms,
				Err: fmt.Errorf("concept %s was written by someone other than the context scan, so the scan may not write it", id)}
		}
	}
	return nil
}

// checkWrites refuses a push with a write of terms or voices that a later read
// of the log could not make (projector.CheckWrite), also where the write would
// stand as a suggestion: reads take suggestions in too. What the write says it
// changed is then in the record it puts, which is what the checks of the
// content (termsinput), a reviewer and the review policy look at.
func (l *logTx) checkWrites(ctx context.Context) error {
	if !l.batch.Pushed {
		return nil
	}
	for _, op := range l.batch.Ops {
		if op.Kind != projector.KindTerms && op.Kind != projector.KindVoice {
			continue
		}
		if err := projector.CheckWrite(ctx, l.reader(), op); err != nil {
			return &contextop.AdmitError{Reason: contextop.RefusedUnreadable, Op: op.ID, Kind: op.Kind, Err: err}
		}
	}
	return nil
}

// checkScopes refuses a context operation whose rule holds in a time that the
// terms cannot keep (termsinput.Validity), also where it would only suggest the
// rule: nobody could put it in force.
func checkScopes(ops []workspace.Op) error {
	for _, op := range ops {
		if !strings.HasPrefix(op.Kind, contextop.OpKindPrefix) {
			continue
		}
		var body struct {
			Scope contextop.Scope `json:"scope"`
		}
		if json.Unmarshal(op.Payload, &body) != nil {
			continue
		}
		if err := ScopeWritable(body.Scope); err != nil {
			return &contextop.AdmitError{Reason: contextop.RefusedUnreadable, Op: op.ID, Kind: op.Kind, Err: err}
		}
	}
	return nil
}

// ScopeWritable refuses a scope whose dates the terms cannot keep.
func ScopeWritable(s contextop.Scope) error {
	return termsinput.Validity(&graph.Validity{ValidFrom: s.ValidFrom, ValidTo: s.ValidTo})
}

// WarnUnread names the operations of a project's log that a read of it could
// not read, or could read in part (projector.TermsFold.Unread).
func WarnUnread(ctx context.Context, projectID string, ops []string) {
	for _, op := range ops {
		slog.WarnContext(ctx, "admission: an operation of the log cannot be read in full; the read goes on", "project", projectID, "op", op)
	}
}

// recorded refuses a pushed operation whose recorded actor names another
// account than its pusher's: a person actor's name, or the member an agent
// or a tool ran for (contextop.AdmitProject.Recorded). The server's readers
// show a recorded name that is an account's id as that account, so such a
// name would credit a colleague with the pusher's work. A name no account
// answers to, such as the name version control gives a checkout's person,
// credits nobody and passes. An agent's or a tool's name passes too: it is
// the pusher's delegate. A write through the server's own routes records the
// actor the server resolved and is not checked.
func (l *logTx) recorded(ctx context.Context, op workspace.Op, a optypes.Actor) error {
	if !l.batch.Pushed {
		return nil
	}
	names := []string{a.OnBehalfOf}
	if a.Kind == "" || a.Kind == optypes.ActorPerson {
		names = append(names, a.Name)
	}
	for _, name := range names {
		if name == "" || name == l.pusher.UserID {
			continue
		}
		if l.batch.People != nil {
			account, err := l.batch.People(ctx, name)
			if err != nil {
				return fmt.Errorf("admission: read whether a recorded actor is an account: %w", err)
			}
			if !account {
				continue
			}
		}
		return &contextop.AdmitError{Reason: contextop.RefusedActor, Op: op.ID, Kind: op.Kind,
			Err: errors.New("its actor is not the account that pushed it")}
	}
	return nil
}

// logTx is a project's log on the store's transaction (contextop.LogTx).
type logTx struct {
	tx      platstore.ContextTx
	project Project
	pusher  platstore.Pusher
	batch   Batch
	// logs reads the logs of the workspace, for where a write lands.
	logs *sharedReading
	// wrote is what the operations judged so far in this append put, by
	// where each lands (landing).
	wrote batchWrites
	// limited reports that the principal's grants reach less than everything
	// (principal.Principal.Limited), so landing works out the points of a
	// write.
	limited bool

	// A repeated removal needs evidence from this project's readable log
	// as it stood before the push. The batch cannot supply its own proof.
	canRead bool
	history []Entry
	prior   *projector.TermsFold
	// kinds are the kinds of the operations the log holds, by id (Select).
	kinds map[string]string
	// review are the operations of the append that wait for review
	// (waitForReview).
	review []string
	// alone are the operations of the append that change a governed rule and
	// take effect without another member's approval (decidesAlone).
	alone []string
	// over names the head a pushed governance write that repeats it counts
	// as written over, by the write's id, and repeated lists those left out
	// of the append (settleRepeat).
	over     map[string]string
	repeated []string
}

// Select implements contextop.LogTx.
func (l *logTx) Select(ctx context.Context) ([]workspace.Op, error) {
	entries, err := ReadProjectLog(ctx, l.tx, l.project.ID, l.project.Key)
	if err != nil {
		return nil, err
	}
	if l.batch.Pushed && l.canRead {
		l.history = entries
	}
	out := make([]workspace.Op, 0, len(entries))
	l.kinds = make(map[string]string, len(entries)+len(l.batch.Ops))
	for _, op := range l.batch.Ops {
		l.kinds[op.ID] = op.Kind
	}
	for _, e := range entries {
		l.kinds[e.Op.ID] = e.Op.Kind
		// A verdict counts only as a system write.
		if e.Op.Kind == workspace.OpGateVerdict && !SystemWrite(e) {
			continue
		}
		out = append(out, e.Op)
	}
	return out, nil
}

// Put implements contextop.LogTx.
func (l *logTx) Put(ctx context.Context, a contextop.Admission) error {
	objects := l.batch.Objects
	if len(objects) == 0 {
		// A checkout reads no segment over workspace.MaxBlobSize, and an import of
		// terms can append very many operations.
		for ops := range slices.Chunk(a.Ops, workspace.SegmentOps) {
			data, err := workspace.EncodeSegment(ops)
			if err != nil {
				return err
			}
			objects = append(objects, platstore.ContextObject{Name: workspace.SegmentName(Writer, ops[0].ID), Data: data})
		}
	}
	if len(objects) > 0 {
		if err := l.tx.PutContextObjects(ctx, l.project.ID, l.pusher, objects); err != nil {
			return err
		}
	}
	var record []platstore.ContextObject
	// The verdict names the member who sent what it is about.
	if v := (workspace.Verdict{Demoted: a.Demoted, Review: l.review, Reinstated: a.Reinstated, Alone: l.alone, By: l.pusher.UserID}); !v.Empty() {
		seg, err := VerdictOf(l.project.Key, a.Latest, v)
		if err != nil {
			return err
		}
		record = append(record, seg)
	}
	if marked := append(slices.Clone(a.Admitted), a.Reinstated...); len(marked) > 0 {
		obj, err := JudgementObject(marked)
		if err != nil {
			return err
		}
		record = append(record, obj)
	}
	if len(record) == 0 {
		return nil
	}
	if err := l.tx.PutContextObjects(ctx, l.project.ID, platstore.ServerPusher(), record); err != nil {
		return fmt.Errorf("admission: record the judgement in project %s: %w", l.project.ID, err)
	}
	return nil
}

// reader is the log's blobs, for the decoders that read an operation's
// content (projector.LogReader). It selects nothing.
func (l *logTx) reader() projector.LogReader { return blobReader{l} }

type blobReader struct{ l *logTx }

func (blobReader) Select(context.Context, workspace.OpQuery) ([]workspace.Op, error) { return nil, nil }

func (b blobReader) Blob(ctx context.Context, digest string) ([]byte, error) {
	name := workspace.BlobObjectName(digest)
	for _, obj := range b.l.batch.Objects {
		if obj.Name == name {
			return obj.Data, nil
		}
	}
	obj, err := b.l.tx.GetContextObject(ctx, b.l.project.ID, name)
	if errors.Is(err, platstore.ErrNoContextObject) {
		return nil, fmt.Errorf("%w: %s", workspace.ErrNoBlob, digest)
	}
	if err != nil {
		return nil, err
	}
	return obj.Data, nil
}

// settingNames reads the setting names a settings write carries.
func (l *logTx) settingNames(ctx context.Context, op workspace.Op) ([]string, error) {
	return projector.SettingNames(ctx, l.reader(), op)
}

// base reads the governance write a governance write was written over, and
// refuses one the venue could not project (store.CheckGovernanceWrite). One
// that repeats the head counts as written over it (settleRepeat).
func (l *logTx) base(ctx context.Context, op workspace.Op) (string, error) {
	g, err := projector.GovernanceOf(ctx, l.reader(), op)
	if err != nil {
		return "", err
	}
	if err := platstore.CheckGovernanceWrite(g.Document, g.Settings); err != nil {
		return "", err
	}
	return cmp.Or(l.over[op.ID], g.Base), nil
}

// landing works out where an operation's effect lands. A workspace write
// lands in the workspace and every bound project. A terms write lands in
// this project and in every project each concept it puts applies in. A keep or
// a drop lands in every project whose log holds the suggestion too. For a
// principal with a limit the landing holds the points the write governs.
func (l *logTx) landing(ctx context.Context, op workspace.Op, rule contextop.KindRule, byID map[string]workspace.Op) (contextop.Landing, error) {
	logs, err := l.logs.read(ctx, l.project)
	if err != nil {
		return contextop.Landing{}, err
	}
	switch rule.Reach {
	case contextop.ReachWorkspace:
		if err := l.readable(ctx, op); err != nil {
			return contextop.Landing{}, err
		}
		bound, err := logs.reach.Bound(ctx)
		if err != nil {
			return contextop.Landing{}, err
		}
		points, err := l.points(ctx, op, byID)
		if err != nil {
			return contextop.Landing{}, err
		}
		return contextop.Landing{Workspace: true, Projects: bound, Points: points}, nil
	case contextop.ReachShared:
		out := contextop.Landing{Projects: []string{l.project.ID}}
		if op.Kind != projector.KindTerms {
			return contextop.Landing{}, fmt.Errorf("where a %s operation lands beyond its project cannot be read", op.Kind)
		}
		change, err := projector.TermsChangeOf(ctx, l.reader(), op)
		if err != nil {
			return contextop.Landing{}, err
		}
		// The server writes a pilot's copies through here under reserved ids.
		// A client names none.
		if l.batch.Pushed {
			if err := errors.Join(termsinput.Change(change), termsinput.Date(op.At)); err != nil {
				return contextop.Landing{}, err
			}
		}
		add := func(projects []string) {
			for _, p := range projects {
				if !slices.Contains(out.Projects, p) {
					out.Projects = append(out.Projects, p)
				}
			}
		}
		for _, t := range touchedBy(change) {
			if t.removal && t.concept == "" && t.relation == "" {
				return contextop.Landing{}, errors.New("a removal must name a concept or relation by id")
			}
			concepts := []string{t.concept}
			if t.relation != "" {
				joined, held, err := logs.reach.RelationConcepts(ctx, t.relation)
				if err != nil {
					return contextop.Landing{}, err
				}
				if put, ok := l.wrote.relations[t.relation]; ok {
					joined, held = append(slices.Clone(joined), put.joins...), true
					add(put.lands)
				}
				if !held && !t.mayCreate {
					if err := l.requireRemoval(ctx, t); err != nil {
						return contextop.Landing{}, err
					}
					continue
				}
				concepts = joined
			}
			for _, id := range concepts {
				projects, held, err := logs.reach.ConceptProjects(ctx, id)
				if err != nil {
					return contextop.Landing{}, err
				}
				if lands, ok := l.wrote.concepts[id]; ok {
					held = true
					add(lands)
				}
				if !held && !t.mayCreate {
					if err := l.requireRemoval(ctx, touch{concept: id, removal: t.removal && t.relation == ""}); err != nil {
						return contextop.Landing{}, err
					}
				}
				add(projects)
			}
		}
		if cause, ok := resolves(op); ok {
			if suggestion, ok := byID[cause]; ok {
				holding, err := logs.reach.Holding(ctx, suggestion)
				if err != nil {
					return contextop.Landing{}, err
				}
				add(holding)
			}
		}
		if out.Points, err = l.points(ctx, op, byID); err != nil {
			return contextop.Landing{}, err
		}
		l.wrote.record(change, out.Projects)
		return out, nil
	}
	return contextop.Landing{}, nil
}

// readable refuses a write of a voice, or of where rules apply, whose content
// neither the push nor the log holds, or that does not decode. In force it would
// stop every reader of the log, and as a suggestion nobody could say what it
// asks. A terms write is read for where it lands.
func (l *logTx) readable(ctx context.Context, op workspace.Op) error {
	var err error
	switch op.Kind {
	case projector.KindVoice:
		_, err = projector.VoiceChangeOf(ctx, l.reader(), op)
	case projector.KindRules:
		_, _, err = projector.RulesChangeOf(ctx, l.reader(), op)
	}
	return err
}

// points are the points a write of terms, of where terms apply, or of a voice
// governs, for a principal with a limit. A write of terms says itself what it
// changes, and an answer to a suggestion governs the points of the suggestion
// too. A write whose points cannot be told governs the whole project. So does a
// voice: it belongs to the workspace, and holds wherever a project binds it, now
// or later.
func (l *logTx) points(ctx context.Context, op workspace.Op, byID map[string]workspace.Op) ([]contextop.Point, error) {
	if !l.limited {
		return nil, nil
	}
	switch op.Kind {
	case projector.KindTerms, projector.KindRules:
	case projector.KindVoice:
		return []contextop.Point{{}}, nil
	default:
		return nil, nil
	}
	ops := []workspace.Op{op}
	if cause, ok := resolves(op); ok {
		if suggestion, ok := byID[cause]; ok {
			ops = append(ops, suggestion)
		}
	}
	logs, err := l.logs.read(ctx, l.project)
	if err != nil {
		return nil, err
	}
	var points []contextop.Point
	for _, op := range ops {
		change, whole, err := l.termsOf(ctx, op)
		if err != nil {
			return nil, err
		}
		if whole {
			points = append(points, contextop.Point{})
		}
		at, err := logs.pointsOf(ctx, change, l.wrote, l.project.ID)
		if err != nil {
			return nil, err
		}
		points = append(points, at...)
	}
	if len(points) == 0 {
		points = append(points, contextop.Point{})
	}
	return points, nil
}

// termsOf is the change of terms a write makes. A rules write changes the
// concepts it puts in force across the workspace, or takes back from it. whole
// reports one that also changes a rule of another kind, which holds in every
// place.
func (l *logTx) termsOf(ctx context.Context, op workspace.Op) (change projector.TermsChange, whole bool, err error) {
	if op.Kind == projector.KindTerms {
		change, err = projector.TermsChangeOf(ctx, l.reader(), op)
		return change, false, err
	}
	concepts, others, err := projector.WidenedConceptsOf(ctx, l.reader(), op)
	return projector.TermsChange{DeleteConcepts: concepts}, others, err
}

// WritePermission is what a principal needs to write to a project's log at
// all: any one of the permissions that change the project. A viewer holds
// none.
const WritePermission = platauth.PermEditSource | platauth.PermTranslate | platauth.PermReview |
	platauth.PermManageTerms | platauth.PermManageVoice | platauth.PermManageMemory | platauth.PermManageProject

// Principal is the principal p as admission judges it in projectID: the
// actor PersonDecides judges, and what it holds where an effect lands. A
// person or a tool with no member behind it is unattributed. The
// system principal holds nothing here: AdmitAnswer gives it authority only
// over a batch it checked against the closed set of system writes
// (checkSystemBatch).
func Principal(p principal.Principal, projectID string) contextop.AdmitPrincipal {
	actor := p.Actor()
	switch p.Kind {
	case principal.Person, principal.Tool:
		if p.UserID == "" {
			actor = optypes.Actor{}
		}
	case "":
		actor = optypes.Actor{}
	}
	return contextop.AdmitPrincipal{Actor: actor, Authority: authority{p: p, project: projectID}}
}

// authority is a principal's effective permissions (contextop.Authority).
type authority struct {
	p       principal.Principal
	project string
	// system is set only for the system principal's batch that
	// checkSystemBatch admitted: a settling that follows from the log.
	system bool
}

// SystemWrite implements contextop.SystemAuthority: a terms write that
// files the context scan's candidates, in a system batch checkSystemBatch
// admitted. A settling needs no vouching: contextop admits one that follows
// from the log on its own.
func (a authority) SystemWrite(_ context.Context, op workspace.Op) bool {
	return a.system && platstore.IsScanFilingIn(op, a.project)
}

// Writes implements contextop.Authority. A claim token writes only to the
// project it claims: it brings that project's content, and holds no
// permission, so what it would govern stands as a suggestion.
func (a authority) Writes() bool {
	if a.p.Kind == principal.System {
		return a.system
	}
	if a.p.Kind == principal.Claim {
		return a.p.ProjectID != "" && a.p.ProjectID == a.project
	}
	return a.p.At(a.project)&WritePermission != 0
}

// Holds implements contextop.Authority: the permission the need maps to,
// held in this project and in every place the landing names, the workspace
// included.
func (a authority) Holds(need contextop.Need, at contextop.Landing) bool {
	perm, ok := NeedPermission(need)
	if !ok {
		return false
	}
	if perm == 0 || a.system {
		return true
	}
	if a.p.Kind == principal.System {
		return false
	}
	have := a.p.At(a.project)
	for _, id := range at.Projects {
		have &= a.p.At(id)
	}
	if at.Workspace {
		have &= a.p.At("")
	}
	return have.Has(perm)
}

// Reaches implements contextop.Authority.
func (a authority) Reaches(points []map[string]string, at contextop.Landing) bool {
	for _, id := range append([]string{a.project}, at.Projects...) {
		reach := a.p.ReachIn(id)
		for _, point := range points {
			if !reach.Reaches(point) {
				return false
			}
		}
	}
	return true
}

// SuggestsVoices reports whether a change that p makes to a voice profile stands
// as a suggestion. The change lands in the workspace and in every project p was
// resolved for (principal.Principal.Elsewhere), so it takes effect for a person
// who manages voices in each of them with no limit to a region. The write of
// somebody who may not write at all is refused, and is no suggestion.
func SuggestsVoices(p principal.Principal) bool {
	if p.Project&WritePermission == 0 {
		return false
	}
	at := contextop.Landing{Workspace: true, Projects: slices.Collect(maps.Keys(p.Elsewhere))}
	a := authority{p: p, project: p.ProjectID}
	return p.Kind != principal.Person || !a.Holds(contextop.NeedVoice, at) || !a.Reaches([]map[string]string{nil}, at)
}

// NeedPermission is the server's permission for a need of the kind registry
// (contextop.Need). ok is false for a need no permission meets: a refused
// one, and NeedSubject and NeedSetting, which the caller resolves first.
// NeedNothing is met by every member.
func NeedPermission(n contextop.Need) (platauth.Permission, bool) {
	switch n {
	case contextop.NeedNothing:
		return 0, true
	case contextop.NeedTerms:
		return platauth.PermManageTerms, true
	case contextop.NeedVoice:
		return platauth.PermManageVoice, true
	case contextop.NeedMemory:
		return platauth.PermManageMemory, true
	case contextop.NeedProject:
		return platauth.PermManageProject, true
	}
	return 0, false
}
