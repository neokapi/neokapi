package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/knowledge"
	"github.com/neokapi/neokapi/bowrain/mailer"
)

func TestMailOrigin(t *testing.T) {
	c := echo.New().NewContext(httptest.NewRequest(http.MethodGet, "http://request.test/", nil), httptest.NewRecorder())
	for _, tc := range []struct {
		name    string
		own     string
		devMode bool
		want    string
	}{
		{"its own address", "https://bowrain.test", false, "https://bowrain.test/acme"},
		{"its own address with a slash", "https://bowrain.test/", false, "https://bowrain.test/acme"},
		{"its own address in development", "https://bowrain.test", true, "https://bowrain.test/acme"},
		{"no address", "", false, ""},
		{"no address in development", "", true, "http://request.test/acme"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{Config: Config{AppPublicURL: tc.own, DevMode: tc.devMode}}
			assert.Equal(t, tc.want, s.mailOrigin(c).link("/acme"))
			if !tc.devMode {
				assert.Equal(t, tc.want, s.ownOrigin().link("/acme"))
			}
		})
	}
}

// mailStore answers what the emails read about people, and takes the request
// to change an address.
type mailStore struct {
	auth.AuthStore
}

func (mailStore) GetUser(context.Context, string) (*platauth.User, error) {
	return &platauth.User{ID: "ada", Name: "Ada", Email: "ada@fernwell.test"}, nil
}

func (mailStore) GetUserByEmail(context.Context, string) (*platauth.User, error) {
	return nil, errors.New("no such user")
}

func (mailStore) GetWorkspace(context.Context, string) (*platauth.Workspace, error) {
	return &platauth.Workspace{ID: "ws-1", Slug: "fernwell", Name: "Fernwell"}, nil
}

func (mailStore) CreateEmailChangeRequest(context.Context, *platauth.EmailChangeRequest, string) error {
	return nil
}

func (mailStore) DeleteEmailChangeRequestsForUser(context.Context, string) error { return nil }

type identityAdminStub struct{ auth.IdentityAdmin }

// Every email that is sent from a request links the server's own address, and
// is not sent when the server does not know it.
func TestEmailsLinkTheServersOwnAddress(t *testing.T) {
	const own = "https://bowrain.test"
	emails := map[string]struct {
		send func(*Server, *echo.Context)
		link string
	}{
		"claim": {
			send: func(s *Server, c *echo.Context) {
				s.sendClaimEmail(t.Context(), "ada@fernwell.test", "proj-1", "t0ken", s.mailOrigin(c))
			},
			link: "/claim/t0ken",
		},
		"invite": {
			send: func(s *Server, c *echo.Context) {
				s.sendInviteEmail(t.Context(), &platauth.Invite{ID: "inv-1", Code: "t0ken", Email: "ada@fernwell.test"}, s.mailOrigin(c), "Fernwell")
			},
			link: "/join/t0ken",
		},
		"welcome": {
			send: func(s *Server, c *echo.Context) {
				s.sendWelcomeEmail(t.Context(), "ada", &platauth.Workspace{Slug: "fernwell", Name: "Fernwell"}, s.mailOrigin(c))
			},
			link: "/fernwell",
		},
		"review request": {
			send: func(s *Server, c *echo.Context) {
				s.mailChangeSetReviewers(t.Context(), []string{"ada"}, &knowledge.ChangeSet{ID: "cs-1", Name: "Sign in"}, "fernwell", 1, s.mailOrigin(c))
			},
			link: "/fernwell/review?item=change%3Acs-1",
		},
		"address confirmation": {
			send: func(s *Server, c *echo.Context) {
				_ = s.sendEmailLink(c, &platauth.User{ID: "ada"}, "ada@new.test")
			},
			link: "/account/confirm-email?token=ec_",
		},
	}
	for name, email := range emails {
		for _, known := range []bool{true, false} {
			t.Run(name+map[bool]string{true: "", false: " with no address set"}[known], func(t *testing.T) {
				var logs bytes.Buffer
				prev := slog.Default()
				slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
				t.Cleanup(func() { slog.SetDefault(prev) })

				sends := &recordingSender{}
				m, err := mailer.New(sends)
				require.NoError(t, err)
				s := &Server{Mailer: m, EmailSender: sends, AuthStore: mailStore{}, IdentityAdmin: identityAdminStub{}}
				if known {
					s.Config.AppPublicURL = own
				}
				req := httptest.NewRequest(http.MethodPost, "http://request.test/", strings.NewReader(`{"new_email":"ada@new.test"}`))
				req.Header.Set("Content-Type", echo.MIMEApplicationJSON)
				rec := httptest.NewRecorder()
				c := echo.New().NewContext(req, rec)
				c.Set("user_id", "ada")

				email.send(s, c)

				if !known {
					assert.Empty(t, sends.messages())
					assert.Contains(t, logs.String(), "BOWRAIN_APP_PUBLIC_URL")
					assert.NotContains(t, logs.String(), "t0ken")
					assert.NotContains(t, logs.String(), "ec_")
					return
				}
				require.Len(t, sends.messages(), 1)
				body := sends.messages()[0].body
				assert.Contains(t, body, `href="`+own+email.link)
				assert.NotContains(t, body, "request.test")
			})
		}
	}
}

// An address change cannot go on without its email, so it does not start.
func TestAddressChangeWithNoAddressSetIsRefused(t *testing.T) {
	sends := &recordingSender{}
	m, err := mailer.New(sends)
	require.NoError(t, err)
	s := &Server{Mailer: m, AuthStore: mailStore{}, IdentityAdmin: identityAdminStub{}}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"new_email":"ada@new.test"}`))
	req.Header.Set("Content-Type", echo.MIMEApplicationJSON)
	rec := httptest.NewRecorder()
	c := echo.New().NewContext(req, rec)
	c.Set("user_id", "ada")

	require.NoError(t, s.HandleRequestEmailChange(c))

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Contains(t, rec.Body.String(), emailChangeOffMessage)
}

// answersFromTheRequest are the functions that build an address from the
// request's host, with what each is for. All of them answer the client that
// made the request, or send it through a sign-in whose provider holds a list of
// the addresses it returns to. The links of an email start with mailOrigin, so
// a function that writes one never belongs here.
var answersFromTheRequest = map[string]string{
	"HandleAuthLogin":               "sign-in callback",
	"HandleDesktopLogin":            "sign-in callback",
	"HandleDeviceAuthStart":         "the page where the client's user enters its code",
	"HandleSecurityElevateCallback": "sign-in callback",
	"buildEndSessionURL":            "the page after signing out",
	"confirmSignIn":                 "sign-in callback",
	"handleDeviceVerificationOIDC":  "sign-in callback",
	"mailOrigin":                    "development only",
	"startElevation":                "sign-in callback, in the address that the person's own browser opens",
}

func TestOnlyAnswersUseTheRequestsAddress(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	fset := token.NewFileSet()
	callers := map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok && id.Name == "requestBaseURL" && id != fn.Name {
					callers[fn.Name.Name] = true
				}
				return true
			})
		}
	}
	assert.Equal(t, slices.Sorted(maps.Keys(answersFromTheRequest)), slices.Sorted(maps.Keys(callers)),
		"an email takes the start of its links from Server.mailOrigin; list a function here only when it answers the client itself")
}

// The app reads here whether an invitation goes out by email or is a link to
// copy. Emails need a sender and the server's own address.
func TestInfoSaysWhetherTheServerSendsEmails(t *testing.T) {
	m, err := mailer.New(&recordingSender{})
	require.NoError(t, err)
	for name, tt := range map[string]struct {
		mailer  *mailer.Mailer
		address string
		want    bool
	}{
		"a sender and an address": {m, "https://bowrain.test", true},
		"no sender":               {nil, "https://bowrain.test", false},
		"no address":              {m, "", false},
	} {
		srv := shutdownOnCleanup(t, NewServer(DefaultConfig()))
		srv.Mailer, srv.Config.AppPublicURL = tt.mailer, tt.address
		rec := httptest.NewRecorder()
		srv.GetEcho().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/info", nil))
		var info InfoResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &info), name)
		assert.Equal(t, tt.want, info.Features["email"], name)
	}
}
