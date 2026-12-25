package termslog_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"github.com/neokapi/neokapi/bowrain/principal"
	"github.com/neokapi/neokapi/bowrain/termslog"
	"github.com/neokapi/neokapi/core/contextop"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/terms/termtypes"
)

// tokensUnread is an auth store that cannot read an API token.
type tokensUnread struct{ auth.AuthStore }

var errTokensUnread = errors.New("no answer")

func (tokensUnread) GetAPITokenByID(context.Context, string) (*platauth.APIToken, error) {
	return nil, errTokensUnread
}

// A push waits in the queue with the principal its request resolved. A project
// that got its log since is one the principal does not name, so what the
// pusher holds there is read when the push is applied. A token holds there what
// it still holds: nothing when it was limited to another project, was deleted
// or has expired.
func TestRecordTerms_AProjectBoundSinceThePushAsksTheToken(t *testing.T) {
	past := time.Now().Add(-time.Minute)
	for _, tt := range []struct {
		name  string
		scope string
		// gone and expired are what happens to the token while the push waits.
		gone, expired bool
		unread        bool
		inForce       bool
	}{
		{name: "a token for the workspace", scope: `["*"]`, inForce: true},
		{name: "a token for the workspace, deleted", scope: `["*"]`, gone: true},
		{name: "a token for the workspace, expired", scope: `["*"]`, expired: true},
		{name: "a token for the first project", scope: `["project:p-a:admin"]`},
		{name: "a token for the first project, deleted", scope: `["project:p-a:admin"]`, gone: true},
		{name: "a token that cannot be read", scope: `["project:p-a:admin"]`, unread: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cs, tb := fixture(t)
			require.NoError(t, tb.AddConcept(managerCtx(t), concept("c-pier", "pier")))
			changed, base, ok, err := tb.GetConceptAt(t.Context(), "c-pier")
			require.NoError(t, err)
			require.True(t, ok)

			as, err := auth.NewAuthStoreFromDB(cs.DB())
			require.NoError(t, err)
			require.NoError(t, as.CreateUser(t.Context(), &platauth.User{ID: "ann", Email: "ann@example.com", Name: "Ann"}))
			require.NoError(t, as.AddMember(t.Context(), "ws-harbour", "ann", platauth.RoleOwner))
			token := &platauth.APIToken{ID: "tok-queue", UserID: "ann", WorkspaceID: "ws-harbour", Name: "queue", Scopes: tt.scope}
			if tt.expired {
				token.ExpiresAt = &past
			}
			require.NoError(t, as.CreateAPIToken(t.Context(), token, "hash-queue"))
			pushed, err := (&principal.Resolver{Store: as}).Resolve(t.Context(), principal.Request{
				UserID: "ann", WorkspaceID: "ws-harbour", ProjectID: "p-a", TokenID: token.ID, Scopes: tt.scope, ScopesRead: true,
			})
			require.NoError(t, err)
			require.True(t, pushed.Project.Has(platauth.PermManageTerms))
			if tt.gone {
				require.NoError(t, as.DeleteAPIToken(t.Context(), token.ID))
			}
			var resolver principal.Resolver
			if resolver.Store = as; tt.unread {
				resolver.Store = tokensUnread{as}
			}
			worker := tb.WithRecorder(&termslog.Log{WorkspaceID: "ws-harbour", Content: cs, Principals: resolver.PusherPrincipals("ws-harbour")})

			changed.Terms = slices.Concat(changed.Terms, []termtypes.Term{{Text: "jetty", Locale: "en", Status: model.TermAdmitted}})
			_, err = worker.UpdateConcept(termslog.WithWriter(principal.WithContext(t.Context(), pushed), pushed.Pusher()), changed, "", base)
			switch {
			case tt.inForce:
				require.NoError(t, err)
			case tt.unread:
				require.ErrorIs(t, err, errTokensUnread)
			default:
				require.ErrorIs(t, err, contextop.ErrRefused, "the second project takes nothing from it")
			}
			now, _, err := tb.GetConcept(t.Context(), "c-pier")
			require.NoError(t, err)
			assert.Equal(t, tt.inForce, len(now.Terms) == 2)
		})
	}
}
