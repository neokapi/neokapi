package backend

import "github.com/neokapi/neokapi/bowrain/editorclient"

// WorkspaceInfo represents a server workspace as exposed to the Bowrain frontend.
type WorkspaceInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	Description string `json:"description"`
	LogoURL     string `json:"logo_url"`
	Role        string `json:"role"`
}

func editorWorkspaceToInfo(w editorclient.EditorWorkspace) WorkspaceInfo {
	return WorkspaceInfo{
		ID:          w.ID,
		Name:        w.Name,
		Slug:        w.Slug,
		Description: w.Description,
		LogoURL:     w.LogoURL,
		Role:        w.Role,
	}
}

func editorWorkspacesToInfos(ws []editorclient.EditorWorkspace) []WorkspaceInfo {
	out := make([]WorkspaceInfo, len(ws))
	for i, w := range ws {
		out[i] = editorWorkspaceToInfo(w)
	}
	return out
}
