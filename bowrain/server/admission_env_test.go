package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	platstore "github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/service"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/store/sqlitestore"
	bvoice "github.com/neokapi/neokapi/bowrain/voice"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/workspace"
	apiclient "github.com/neokapi/neokapi/host/venue/client"
)

// matrixEnv is one server the matrix runs cells against, with a member for
// each principal kind. Each cell gets projects of its own (matrixFixture).
type matrixEnv struct {
	backend matrixBackend
	s       *Server
	hs      *httptest.Server
	cs      *bstore.PostgresStore
	owner   string
	// bearer holds each principal's bearer token.
	bearer map[principalKind]string
	// users maps a member id to the principal it stands for, for the
	// invariant check.
	users map[string]principalKind
	// toolName is the tool the tool token names.
	toolName string

	// SQLite: the content store and one stand-in server per principal.
	sqlite    *sqlitestore.SQLiteStore
	sqliteURL map[principalKind]string

	seq int
}

// The members the principals stand for.
const (
	matrixViewer     = "mx-viewer"
	matrixTranslator = "mx-translator"
	matrixManager    = "mx-manager"
	matrixAdmin      = "mx-admin"
	matrixOwner      = "test-user"
)

// newMatrixEnv opens a server on the backend, with its members and tokens.
func newMatrixEnv(t *testing.T, b matrixBackend) *matrixEnv {
	t.Helper()
	switch b {
	case backendSQLite:
		return newMatrixSQLiteEnv(t)
	case backendLocal:
		return &matrixEnv{backend: b}
	}
	s, owner := newTestServer(t)
	cs := withPostgresTerms(t, s)
	vs, err := bvoice.NewPostgresVoiceStore(cs.DB())
	require.NoError(t, err)
	s.VoiceStore = vs
	hs := httptest.NewServer(s.GetEcho())
	t.Cleanup(hs.Close)
	env := &matrixEnv{
		backend: b, s: s, hs: hs, cs: cs, owner: owner, toolName: "matrix-tool",
		bearer: map[principalKind]string{},
		users:  map[string]principalKind{},
	}
	require.NoError(t, s.AuthStore.SeedDefaultRoleTemplates(t.Context(), "test-ws"))
	env.bearer[pViewer] = memberToken(t, s, matrixViewer, platauth.RoleViewer)
	env.bearer[pTranslator] = memberToken(t, s, matrixTranslator, platauth.RoleMember)
	env.bearer[pManager] = memberToken(t, s, matrixManager, platauth.RoleMember)
	env.bearer[pAdmin] = memberToken(t, s, matrixAdmin, platauth.RoleAdmin)
	for _, f := range []principalKind{pForgedSegment, pForgedVerdict, pForgedActor} {
		env.bearer[f] = env.bearer[pTranslator]
	}
	env.users[matrixViewer] = pViewer
	env.users[matrixTranslator] = pTranslator
	env.users[matrixManager] = pManager
	env.users[matrixAdmin] = pAdmin
	env.users[matrixOwner] = pAdmin

	mint := func(name, scopes, tool string) string {
		_, plaintext, err := s.Services.Auth.CreateAPIToken(t.Context(), service.APITokenSpec{
			UserID: matrixOwner, WorkspaceID: "test-ws", Name: name, ScopesJSON: scopes, ToolName: tool,
		})
		require.NoError(t, err)
		return plaintext
	}
	env.bearer[pNarrowed] = mint("narrowed", `["translate"]`, "")
	env.bearer[pMalformed] = mint("malformed", `{"translate"`, "")
	env.bearer[pTool] = mint("tool", "", env.toolName)
	return env
}

// matrixAccounts names the matrix's members as the accounts of the SQLite
// stand-in server, which has no auth store to read them from.
func matrixAccounts(_ context.Context, id string) (bool, error) {
	switch id {
	case matrixViewer, matrixTranslator, matrixManager, matrixAdmin, matrixOwner:
		return true, nil
	}
	return false, nil
}

// sqlitePrincipals are the principals the SQLite stand-in server expresses:
// it signs every request in as one member with fixed permissions.
var sqlitePrincipals = map[principalKind]struct {
	member string
	perms  platauth.Permission
}{
	pViewer:        {matrixViewer, permViewer},
	pTranslator:    {matrixTranslator, permTranslator},
	pManager:       {matrixManager, platauth.PermAll},
	pAdmin:         {matrixAdmin, platauth.PermAll},
	pForgedSegment: {matrixTranslator, permTranslator},
	pForgedVerdict: {matrixTranslator, permTranslator},
	pForgedActor:   {matrixTranslator, permTranslator},
}

func newMatrixSQLiteEnv(t *testing.T) *matrixEnv {
	t.Helper()
	cs := newContextObjectSQLiteStore(t)
	env := &matrixEnv{backend: backendSQLite, sqlite: cs, sqliteURL: map[principalKind]string{}, users: map[string]principalKind{}}
	for p, m := range sqlitePrincipals {
		env.sqliteURL[p] = contextObjectSQLiteServer(t, cs, m.member, m.perms)
		if !p.forged() {
			env.users[m.member] = p
		}
	}
	return env
}

// matrixFixture is what one cell writes into: project A, the one the request
// names, and project B, a second project of the workspace. Both are bound to
// a context key, as a first push binds them. The manager holds a project
// membership on A only.
type matrixFixture struct {
	A, B       string
	KeyA, KeyB workspace.ProjectKey
	// claim is the claim token of project A.
	claim string
	// pushed lists the names of the objects the cell pushed, for the
	// invariant check.
	pushed []string
	// concepts and voices name the rows the cell wrote.
	concepts, voices []string
	// shared names the concepts projects A and B both hold.
	shared []string
}

// fixture creates a cell's projects.
func (env *matrixEnv) fixture(t *testing.T) *matrixFixture {
	t.Helper()
	ctx := t.Context()
	env.seq++
	n := strconv.Itoa(env.seq)
	f := &matrixFixture{KeyA: workspace.ProjectKey(project.NewID()), KeyB: workspace.ProjectKey(project.NewID())}
	if env.backend == backendSQLite {
		f.A = seedContextObjectProject(t, env.sqlite)
		f.B = seedContextObjectProject(t, env.sqlite)
		_, err := env.sqlite.BindContextKey(ctx, f.A, string(f.KeyA))
		require.NoError(t, err)
		_, err = env.sqlite.BindContextKey(ctx, f.B, string(f.KeyB))
		require.NoError(t, err)
		return f
	}
	f.A, f.B = "mx-a-"+n, "mx-b-"+n
	boundProject(t, env.cs, f.A, f.KeyA)
	boundProject(t, env.cs, f.B, f.KeyB)
	grantProjectRole(t, env.s, "test-ws", f.A, matrixManager, "project-admin", nil)

	raw := make([]byte, 16)
	copy(raw, "claim-"+n)
	f.claim = "claim-" + hex.EncodeToString(raw)
	hash := sha256.Sum256([]byte(f.claim))
	require.NoError(t, env.s.AuthStore.CreateUnclaimedProject(ctx, f.A, hex.EncodeToString(hash[:]),
		"claimed", "en", "nb", time.Now().Add(time.Hour)))
	return f
}

// authorization is the Authorization header a principal sends.
func (env *matrixEnv) authorization(p principalKind, f *matrixFixture) string {
	switch p {
	case pUnattributed:
		return ""
	case pClaim:
		return "ClaimToken " + f.claim
	}
	return "Bearer " + env.bearer[p]
}

// send sends one request as a principal and returns the status and body.
func (env *matrixEnv) send(t *testing.T, p principalKind, f *matrixFixture, method, path string, body any) (int, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		rd = bytes.NewReader(raw)
	}
	if p == pClaim {
		// A claim token opens a project nobody has claimed yet. What it wrote
		// is read, and what it pushed is applied, after the claim.
		setProjectWorkspace(t, env.cs, f.A, "")
		defer setProjectWorkspace(t, env.cs, f.A, "test-ws")
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	if a := env.authorization(p, f); a != "" {
		req.Header.Set("Authorization", a)
	}
	rec := httptest.NewRecorder()
	env.s.GetEcho().ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// pushOps pushes ops to a project's context objects as one segment under
// writer, as a principal, and reports whether the push was accepted.
func (env *matrixEnv) pushOps(t *testing.T, p principalKind, f *matrixFixture, projectID, writer string, ops ...workspace.Op) (bool, string) {
	t.Helper()
	data, err := workspace.EncodeSegment(ops)
	require.NoError(t, err)
	name := workspace.SegmentName(writer, ops[0].ID)
	f.pushed = append(f.pushed, name)
	batch := apiclient.ContextObjectBatch{Objects: []apiclient.ContextObjectWire{{Name: name, Data: data}}}
	if env.backend == backendSQLite {
		url, ok := env.sqliteURL[p]
		require.True(t, ok, "the SQLite stand-in has no member for %s", p)
		raw, err := json.Marshal(batch)
		require.NoError(t, err)
		status, body := rawRequest(t, http.MethodPost, url+"/api/v1/ws/"+projectID+"/context/objects", "unused", raw)
		return status < 300, string(body)
	}
	status, body := env.send(t, p, f, http.MethodPost, "/api/v1/test/"+projectID+"/context/objects", batch)
	return status < 300, fmt.Sprintf("%d %s", status, body)
}

// pushAsOwner pushes ops as the workspace owner, which must succeed, to set a
// cell up.
func (env *matrixEnv) pushAsOwner(t *testing.T, f *matrixFixture, projectID string, ops ...workspace.Op) {
	t.Helper()
	if env.backend == backendSQLite {
		ok, body := env.pushOps(t, pAdmin, f, projectID, "mxowner", ops...)
		require.True(t, ok, body)
		return
	}
	data, err := workspace.EncodeSegment(ops)
	require.NoError(t, err)
	batch := apiclient.ContextObjectBatch{Objects: []apiclient.ContextObjectWire{{Name: workspace.SegmentName("mxowner", ops[0].ID), Data: data}}}
	rec := serve(t, env.s, http.MethodPost, "/api/v1/test/"+projectID+"/context/objects", env.owner, batch)
	require.Less(t, rec.Code, 300, rec.Body.String())
}

// newOp stamps an operation with a fresh id.
func newOp(t *testing.T) func(workspace.Op, error) workspace.Op {
	return func(op workspace.Op, err error) workspace.Op {
		t.Helper()
		require.NoError(t, err)
		op.ID = workspace.NewOpID(time.Now(), "")
		return op
	}
}

// pusherPrincipal is the principal a stored segment's stamp names, for the
// invariant check.
func (env *matrixEnv) pusherPrincipal(p platstore.Pusher) (principalKind, bool) {
	if p.Tool != "" {
		return pTool, true
	}
	if p.TokenID != "" && p.UserID == matrixOwner {
		// The owner's narrowed or malformed token: the narrower of the two
		// stands, since neither may establish what a translator may not.
		return pNarrowed, true
	}
	k, ok := env.users[p.UserID]
	return k, ok
}
