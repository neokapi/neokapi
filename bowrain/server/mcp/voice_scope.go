package mcp

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// A voice profile's id is its name slug, unique only within a workspace, so
// every tool, prompt and resource that names a profile names its workspace
// too, and the caller must be a member of it.

// workspaceProfile reads a profile of a workspace the caller belongs to.
func (s *MCPServer) workspaceProfile(ctx context.Context, workspaceID, userID, profileID string) (*coreprofile.VoiceProfile, error) {
	if workspaceID == "" {
		return nil, fmt.Errorf("voice profile %q: name its workspace (workspace_id)", profileID)
	}
	if err := s.authorizeWorkspaceForUser(ctx, workspaceID, userID); err != nil {
		return nil, err
	}
	profile, err := voicescope.InWorkspace(s.voiceStore, workspaceID).GetProfile(ctx, profileID)
	if err != nil || profile == nil {
		return nil, fmt.Errorf("voice profile %q not found", profileID)
	}
	return profile, nil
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
