package server

import (
	"context"
	"errors"
	"strings"

	"github.com/neokapi/neokapi/bowrain/auth"
	platauth "github.com/neokapi/neokapi/bowrain/core/auth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type grpcUserKey struct{}

// errTokenExpired ends a stream whose token expired while it was open.
var errTokenExpired = errors.New("the token expired")

// GRPCAuthUnaryInterceptor validates JWT tokens from gRPC metadata and injects
// the authenticated user claims into the context. A JWT exchanged for an API
// token is refused when that token no longer stands, as AuthMiddleware refuses
// it.
func GRPCAuthUnaryInterceptor(jwtSecret string, authStore auth.AuthStore) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		claims, err := grpcClaims(ctx, jwtSecret, authStore)
		if err != nil {
			return nil, err
		}
		ctx = context.WithValue(ctx, grpcUserKey{}, claims)
		return handler(ctx, req)
	}
}

// GRPCAuthStreamInterceptor validates JWT tokens for streaming RPCs. The
// stream ends with Unauthenticated when its token expires, so a client signs
// in again to keep receiving.
func GRPCAuthStreamInterceptor(jwtSecret string, authStore auth.AuthStore) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		claims, err := grpcClaims(ss.Context(), jwtSecret, authStore)
		if err != nil {
			return err
		}
		ctx := context.WithValue(ss.Context(), grpcUserKey{}, claims)
		if claims.ExpiresAt != nil {
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadlineCause(ctx, claims.ExpiresAt.Time, errTokenExpired)
			defer cancel()
		}
		err = handler(srv, &authServerStream{ServerStream: ss, ctx: ctx})
		if errors.Is(context.Cause(ctx), errTokenExpired) {
			return status.Error(codes.Unauthenticated, "the token expired")
		}
		return err
	}
}

// GRPCUserFromContext retrieves the authenticated user claims from a gRPC context.
func GRPCUserFromContext(ctx context.Context) (*platauth.Claims, bool) {
	claims, ok := ctx.Value(grpcUserKey{}).(*platauth.Claims)
	return claims, ok
}

// grpcClaims reads the call's claims and checks the API token behind them.
func grpcClaims(ctx context.Context, jwtSecret string, authStore auth.AuthStore) (*platauth.Claims, error) {
	claims, err := extractClaims(ctx, jwtSecret)
	if err != nil {
		return nil, err
	}
	err = verifyExchangedToken(ctx, claims, authStore)
	if errors.Is(err, errExchangedToken) || errors.Is(err, errUnreadableScopes) {
		return nil, status.Error(codes.Unauthenticated, "invalid token")
	}
	if err != nil {
		return nil, status.Error(codes.Unavailable, "the API token could not be read; try again")
	}
	return claims, nil
}

func extractClaims(ctx context.Context, jwtSecret string) (*platauth.Claims, error) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "missing metadata")
	}

	values := md.Get("authorization")
	if len(values) == 0 {
		return nil, status.Error(codes.Unauthenticated, "missing authorization header")
	}

	token := strings.TrimPrefix(values[0], "Bearer ")
	if token == values[0] {
		return nil, status.Error(codes.Unauthenticated, "invalid authorization header format")
	}

	claims, err := platauth.ValidateToken(token, jwtSecret)
	if err != nil {
		return nil, status.Errorf(codes.Unauthenticated, "invalid token: %v", err)
	}
	return claims, nil
}

// authServerStream wraps a grpc.ServerStream with an augmented context.
type authServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *authServerStream) Context() context.Context {
	return s.ctx
}
