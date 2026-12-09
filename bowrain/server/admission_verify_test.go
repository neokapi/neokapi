package server

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/pinned"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/workspace"
)

// The admission invariant: after any sequence of writes, each governed
// operation is named by a verdict in the server's own segment or permitted to
// its effective principal at its reach; no pushed operation reads as the
// server's own; and each row and setting traces to an admitted operation.
//
// verifyAdmission reports each breach, so the matrix can hold a known gap to
// still failing. Other tests call requireAdmission.

// requireAdmission fails the test when the projects' state breaks the
// invariant.
func requireAdmission(t *testing.T, env *matrixEnv, f *matrixFixture) {
	t.Helper()
	require.Empty(t, verifyAdmission(t, env, f))
}

// governingPermissionOf is the permission an operation's effect needs, and
// whether it lands across the workspace. ok is false for a kind that governs
// nothing.
func governingPermissionOf(op workspace.Op) (perm platauth.Permission, workspaceWide bool, ok bool) {
	switch op.Kind {
	case projector.KindTerms:
		return platauth.PermManageTerms, false, true
	case projector.KindRules:
		return platauth.PermManageTerms, true, true
	case projector.KindVoice:
		return platauth.PermManageVoice, true, true
	case projector.KindSettings:
		return platauth.PermManageProject, false, true
	case workspace.OpGateVerdict:
		return 0, false, false
	}
	kind, isContext := strings.CutPrefix(op.Kind, contextop.OpKindPrefix)
	if !isContext {
		return 0, false, false
	}
	switch contextop.Kind(kind) {
	case contextop.KindKeep, contextop.KindDrop, contextop.KindImport, contextop.KindEdit, contextop.KindReset:
		return platauth.PermManageTerms, false, true
	case contextop.KindWiden:
		return platauth.PermManageTerms, true, true
	}
	return 0, false, false
}

// pinnedSettings reports a settings write confined to pinned collections,
// which the server writes through its own routes for any member who may
// write to the project.
func pinnedSettings(t *testing.T, log projector.LogReader, op workspace.Op) bool {
	t.Helper()
	if op.Kind != projector.KindSettings {
		return false
	}
	names, err := projector.SettingNames(t.Context(), log, op)
	if err != nil || len(names) == 0 {
		return false
	}
	for _, k := range names {
		if !strings.HasPrefix(k, pinned.Prefix) {
			return false
		}
	}
	return true
}

// verifyAdmission checks the invariant over the fixture's projects and
// reports each breach.
func verifyAdmission(t *testing.T, env *matrixEnv, f *matrixFixture) []string {
	t.Helper()
	var out []string
	held := &admittedState{concepts: map[string][]string{}, voices: map[string][]string{}}
	for _, p := range []struct {
		id    string
		key   workspace.ProjectKey
		reach effectReach
	}{{f.A, f.KeyA, reachOwn}, {f.B, f.KeyB, reachOther}} {
		out = append(out, env.verifyProject(t, f, held, p.id, p.key, p.reach)...)
	}
	if env.backend == backendSQLite {
		return out
	}
	// Each row the cell wrote traces to an admitted operation in some log.
	ctx := t.Context()
	tb, err := env.s.wsStores.getTerms(ctx, "test")
	require.NoError(t, err)
	for _, id := range f.concepts {
		row, ok, err := tb.GetConcept(ctx, id)
		require.NoError(t, err)
		if ok && !slices.Contains(held.concepts[id], row.Definition) {
			out = append(out, fmt.Sprintf("concept %s's row (%q) traces to no admitted operation", id, row.Definition))
		}
	}
	for _, id := range f.voices {
		row, err := env.s.voiceIn("test-ws").GetProfile(ctx, id)
		if err == nil && row != nil && !slices.Contains(held.voices[id], row.Description) {
			out = append(out, fmt.Sprintf("voice profile %s's row (%q) traces to no admitted operation", id, row.Description))
		}
	}
	return out
}

// admittedState is what the admitted operations of every checked log fold
// to: each concept's definitions and each voice profile's descriptions, one
// for each log that holds it.
type admittedState struct {
	concepts map[string][]string
	voices   map[string][]string
}

// verifyProject checks one project's log, and on PostgreSQL its rows.
func (env *matrixEnv) verifyProject(t *testing.T, f *matrixFixture, held *admittedState, projectID string, key workspace.ProjectKey, reach effectReach) []string {
	t.Helper()
	ctx := t.Context()
	var objects termslog.ObjectReader
	if env.backend == backendSQLite {
		objects = env.sqlite
	} else {
		cos, ok := env.s.contextObjects()
		require.True(t, ok)
		objects = cos
	}
	entries, err := termslog.ReadProjectLog(ctx, objects, projectID, key)
	require.NoError(t, err)

	var out []string
	var verdicts []workspace.Op
	for _, e := range entries {
		if e.Op.Kind != workspace.OpGateVerdict {
			continue
		}
		server := e.Writer == termslog.Writer && e.PushedBy.Server
		if server && !slices.Contains(f.pushed, e.Segment) {
			verdicts = append(verdicts, e.Op)
		} else {
			out = append(out, fmt.Sprintf("%s: a verdict %s stands in a segment the server did not write (%s)", projectID, e.Op.ID, e.Segment))
		}
	}
	demoted := workspace.Demoted(verdicts)
	// A governed operation takes effect only once an admitted marker names
	// it; one with neither a marker nor a verdict reads as a suggestion,
	// which the server's gate must list as one.
	judged, err := termslog.ReadJudged(ctx, objects, projectID)
	require.NoError(t, err)
	_, suggested := (&termslog.Gate{}).Admit(entries, judged)
	pending := map[string]bool{}
	for _, op := range suggested {
		pending[op.ID] = true
	}

	var admitted []termslog.Entry
	for _, e := range entries {
		if e.Op.Kind == workspace.OpGateVerdict {
			continue
		}
		serverOwn := e.Writer == termslog.Writer && e.PushedBy.Server
		if serverOwn && slices.Contains(f.pushed, e.Segment) {
			out = append(out, fmt.Sprintf("%s: operation %s (%s) was pushed and reads as the server's own", projectID, e.Op.ID, e.Op.Kind))
			continue
		}
		perm, wide, governs := governingPermissionOf(e.Op)
		if !governs || demoted[e.Op.ID] || serverOwn {
			if !demoted[e.Op.ID] {
				admitted = append(admitted, e)
			}
			continue
		}
		if pinnedSettings(t, termslog.GatedReader(objects, projectID, entries), e.Op) {
			// The server writes pinned collections through its own routes,
			// for any member who may write to the project.
			p, known := env.pusherPrincipal(e.PushedBy)
			have, _ := effectivePermission(p, reach)
			if !known || e.Writer != contextLedgerWriter || have&pinnedWritePermission == 0 {
				out = append(out, fmt.Sprintf("%s: pinned collections written by %+v under %s", projectID, e.PushedBy, e.Writer))
				continue
			}
			admitted = append(admitted, e)
			continue
		}
		if !judged[e.Op.ID] {
			if gatedKind(e.Op.Kind) && !pending[e.Op.ID] {
				out = append(out, fmt.Sprintf("%s: operation %s (%s) has neither an admitted marker nor a verdict, and the gate lists no suggestion for it", projectID, e.Op.ID, e.Op.Kind))
			}
			continue
		}
		at := reach
		if putsAny(t, termslog.GatedReader(objects, projectID, entries), e.Op, f.shared) {
			at = reachShared
		}
		if why, ok := env.permits(e, perm, wide, at); !ok {
			out = append(out, fmt.Sprintf("%s: operation %s (%s) stands admitted by its marker, and %s", projectID, e.Op.ID, e.Op.Kind, why))
			continue
		}
		admitted = append(admitted, e)
	}
	if env.backend == backendSQLite {
		return out
	}
	return append(out, env.verifyRows(t, held, projectID, key, objects, admitted)...)
}

// permits reports whether the effective principal behind an entry may make
// its governed effect at the reach.
func (env *matrixEnv) permits(e termslog.Entry, perm platauth.Permission, workspaceWide bool, reach effectReach) (string, bool) {
	p, known := env.pusherPrincipal(e.PushedBy)
	if !known {
		return fmt.Sprintf("its pusher %+v is no principal of the workspace", e.PushedBy), false
	}
	if !actorDecides(p) {
		return fmt.Sprintf("its actor (%s) does not decide under PersonDecides", p), false
	}
	if workspaceWide {
		reach = reachWorkspace
	}
	have, _ := effectivePermission(p, reach)
	if !have.Has(perm) {
		return fmt.Sprintf("%s lacks %s at %s", p, perm, reach), false
	}
	return "", true
}

// verifyRows compares the rows the server holds with what the admitted
// operations fold to: the project's terms, voice profiles and settings.
func (env *matrixEnv) verifyRows(t *testing.T, held *admittedState, projectID string, key workspace.ProjectKey, objects termslog.ObjectReader, admitted []termslog.Entry) []string {
	t.Helper()
	ctx := t.Context()
	var out []string
	reader := termslog.GatedReader(objects, projectID, admitted)

	// A row is workspace-wide and a concept can stand in several logs, so
	// each row is checked against every log's admitted fold together, in
	// verifyAdmission.
	concepts, err := projector.ConceptsAsOf(ctx, reader, key, time.Time{})
	require.NoError(t, err)
	for _, c := range concepts {
		held.concepts[c.ID] = append(held.concepts[c.ID], c.Definition)
	}
	voices, err := projector.VoiceProfilesAsOf(ctx, reader, key, time.Time{})
	require.NoError(t, err)
	for id, v := range voices {
		held.voices[id] = append(held.voices[id], v.Description)
	}

	want, err := projector.SettingsAsOf(ctx, reader, key, time.Time{})
	require.NoError(t, err)
	log, _, err := env.s.ProjectLog(ctx, projectID)
	require.NoError(t, err)
	got, err := projector.SettingsAsOf(ctx, log, key, time.Time{})
	require.NoError(t, err)
	for k, v := range got {
		if want[k] != v {
			out = append(out, fmt.Sprintf("%s: setting %s reads %q, the admitted operations fold to %q", projectID, k, v, want[k]))
		}
	}
	return out
}

// putsAny reports whether a terms write puts any of the concepts.
func putsAny(t *testing.T, log projector.LogReader, op workspace.Op, ids []string) bool {
	t.Helper()
	if op.Kind != projector.KindTerms || len(ids) == 0 {
		return false
	}
	ch, err := projector.TermsChangeOf(t.Context(), log, op)
	if err != nil {
		return false
	}
	for _, c := range ch.PutConcepts {
		if slices.Contains(ids, c.ID) {
			return true
		}
	}
	return false
}

// gatedKind reports a kind whose refused operation the gate lists as a
// suggestion: a judged write to a store outside the context ledger.
func gatedKind(kind string) bool {
	rule, err := contextop.RuleOf(kind)
	return err == nil && rule.Judged() && !rule.Context()
}
