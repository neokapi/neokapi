package mcp

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/neokapi/neokapi/bowrain/core/refusal"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/bowrain/voice"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// A voice profile's id is its name slug, unique only within a workspace, so
// every tool, prompt and resource that names a profile names its workspace
// too, and the caller must be a member of it.

// workspaceProfile judges the call on the workspace it names and reads one of
// that workspace's profiles.
func (s *MCPServer) workspaceProfile(ctx context.Context, c call, workspaceID, profileID string) (context.Context, *coreprofile.VoiceProfile, error) {
	if workspaceID == "" {
		return ctx, nil, refusal.Newf("voice profile %q: name its workspace (workspace_id)", profileID)
	}
	ctx, err := s.authorizeWorkspace(ctx, c, workspaceID)
	if err != nil {
		return ctx, nil, err
	}
	profile, err := voicescope.InWorkspace(s.voiceStore, workspaceID).GetProfile(ctx, profileID)
	if err != nil && !errors.Is(err, voice.ErrProfileNotFound) {
		return ctx, nil, fmt.Errorf("read voice profile %q: %w", profileID, err)
	}
	if err != nil || profile == nil {
		return ctx, nil, refusal.Newf("voice profile %q not found", profileID)
	}
	return ctx, profile, nil
}

// extraCaller is the authenticated user a request carries.
func extraCaller(extra *mcp.RequestExtra) string {
	if extra != nil && extra.TokenInfo != nil {
		return extra.TokenInfo.UserID
	}
	return ""
}

// profileURI reads the workspace and profile id of a
// brand://profiles/{workspace}/{id}{suffix} URI.
func profileURI(uri, suffix string) (workspaceID, profileID string) {
	rest, ok := strings.CutPrefix(uri, "brand://profiles/")
	if !ok {
		return "", ""
	}
	if suffix != "" {
		if rest, ok = strings.CutSuffix(rest, suffix); !ok {
			return "", ""
		}
	}
	ws, id, ok := strings.Cut(rest, "/")
	if !ok || ws == "" || id == "" || strings.ContainsAny(id, "/?") {
		return "", ""
	}
	return ws, id
}
