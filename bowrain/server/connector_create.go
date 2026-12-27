package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/bowrain/forge"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/core/id"
)

// createConnector adds a connector to a workspace. It builds the connector,
// saves its config so that it survives a restart, and makes it active, in that
// order, so a refusal changes nothing. It has answered the request when it
// returns an error.
//
// It never replaces a connector. An id the config names must be free, and so
// must the place, see requirePlaceFree. A config without an id gets one that is
// unique in every workspace, because a forge webhook names a connector by its
// id alone.
func (s *Server) createConnector(c *echo.Context, wsID, connType string, config map[string]string) (connector.IntegrationConnector, error) {
	existing, err := s.workspaceConnectors(c.Request().Context(), wsID)
	if err != nil {
		return nil, serverErr(c, err)
	}
	config = namedConfig(connType, config)
	if slices.ContainsFunc(existing, func(cfg bstore.ConnectorConfig) bool { return cfg.ID == config["id"] }) {
		return nil, connectorIDTaken(c)
	}
	if err := s.requirePlaceFree(c, existing, &bstore.ConnectorConfig{WorkspaceID: wsID, Type: connType, Config: config}); err != nil {
		return nil, err
	}
	if config["id"] == "" {
		config["id"] = connType + "-" + id.New()
	}

	conn, err := s.Services.Connector.NewConnector(wsID, connType, config)
	if err != nil {
		_ = apiErr(c, http.StatusBadRequest, err.Error())
		return nil, errAccessDenied
	}
	if s.ConnectorConfigStore != nil {
		_, err := s.ConnectorConfigStore.Create(c.Request().Context(), &bstore.ConnectorConfig{
			ID:          conn.ID(),
			WorkspaceID: wsID,
			Type:        connType,
			Name:        conn.Name(),
			Config:      config,
		})
		if errors.Is(err, bstore.ErrConnectorConfigExists) {
			return nil, connectorIDTaken(c)
		}
		if err != nil {
			return nil, serverErr(c, err)
		}
	}
	s.Services.Connector.Activate(wsID, conn, config["project_id"])
	return conn, nil
}

// updateConnector gives a saved connector a new config. It builds the
// connector, saves the config and replaces the live instance, in that order, so
// a refusal changes nothing. It returns the config redacted, and has answered
// the request when it returns an error.
func (s *Server) updateConnector(c *echo.Context, update *bstore.ConnectorConfig) (bstore.ConnectorConfig, error) {
	ctx := c.Request().Context()
	existing, err := s.workspaceConnectors(ctx, update.WorkspaceID)
	if err != nil {
		return bstore.ConnectorConfig{}, serverErr(c, err)
	}
	if err := s.requirePlaceFree(c, existing, update); err != nil {
		return bstore.ConnectorConfig{}, err
	}
	update.Config = namedConfig(update.Type, update.Config)
	update.Name = update.Config["name"]
	config, err := s.ConnectorConfigStore.Resolve(ctx, update)
	if err != nil {
		return bstore.ConnectorConfig{}, connectorConfigErr(c, err)
	}
	config["id"] = update.ID // keep the live instance addressable by the same id
	conn, err := s.Services.Connector.NewConnector(update.WorkspaceID, update.Type, config)
	if err != nil {
		_ = apiErr(c, http.StatusBadRequest, err.Error())
		return bstore.ConnectorConfig{}, errAccessDenied
	}
	saved, err := s.ConnectorConfigStore.Upsert(ctx, update)
	if err != nil {
		return bstore.ConnectorConfig{}, connectorConfigErr(c, err)
	}
	_ = s.Services.Connector.RemoveConnector(update.WorkspaceID, update.ID)
	s.Services.Connector.Activate(update.WorkspaceID, conn, config["project_id"])
	return saved, nil
}

// namedConfig is a copy of config in which a connector without a name is called
// by its place. A screen shows the id of one without a name, and the id says
// nothing to a person.
func namedConfig(connType string, config map[string]string) map[string]string {
	named := map[string]string{}
	maps.Copy(named, config)
	if named["name"] == "" {
		named["name"] = connectorPlace(connType, config)
	}
	return named
}

// placeUse is what a connector takes up: a place for a project, and with app
// the pushes the GitHub App gets from it.
type placeUse struct {
	connType, place, project string
	app                      bool
}

func connectorPlaceUse(cfg *bstore.ConnectorConfig) placeUse {
	return placeUse{
		connType: cfg.Type,
		place:    connectorPlace(cfg.Type, cfg.Config),
		project:  cfg.Config["project_id"],
		app:      cfg.Type == "forge" && cfg.Config["auth"] == "app",
	}
}

// requirePlaceFree refuses a new or changed connector when another one connects
// the same project to the same place. It also refuses one that acts as the
// GitHub App on a repository another connector tracks: a push reaches the App
// once, and goes to one connector. A connector that keeps its own place passes,
// so one of two that share a place since before can still be changed.
func (s *Server) requirePlaceFree(c *echo.Context, existing []bstore.ConnectorConfig, cfg *bstore.ConnectorConfig) error {
	use := connectorPlaceUse(cfg)
	if use.place == "" {
		return nil
	}
	if i := slices.IndexFunc(existing, func(e bstore.ConnectorConfig) bool { return e.ID == cfg.ID }); i >= 0 && connectorPlaceUse(&existing[i]) == use {
		return nil
	}
	for i := range existing {
		other := connectorPlaceUse(&existing[i])
		if existing[i].ID == cfg.ID || other.connType != use.connType || other.place != use.place {
			continue
		}
		if other.project == use.project {
			return alreadyConnected(c, existing[i])
		}
		if use.app {
			return s.connectedElsewhere(c, cfg.WorkspaceID, existing[i])
		}
	}
	return nil
}

// connectorConfigErr answers a config the store did not take: a 400 that lists
// the secrets to give again, or a server error.
func connectorConfigErr(c *echo.Context, err error) error {
	if needed, ok := errors.AsType[*bstore.SecretNeededError](err); ok {
		_ = apiErr(c, http.StatusBadRequest, needed.Error())
		return errAccessDenied
	}
	if unreadable, ok := errors.AsType[*bstore.UnreadableSecretError](err); ok {
		_ = apiErr(c, http.StatusBadRequest, unreadable.Error())
		return errAccessDenied
	}
	return serverErr(c, err)
}

// connectorIDTaken answers an id that is in use. The text is the same whether
// or not the caller may see that connector.
func connectorIDTaken(c *echo.Context) error {
	_ = apiErr(c, http.StatusConflict, "a connector with this id exists already. Leave the id out, or change or remove that connector")
	return errAccessDenied
}

// alreadyConnected answers a second connector for the same project to the same
// place. The caller may manage connectors on that project, so it is named.
func alreadyConnected(c *echo.Context, existing bstore.ConnectorConfig) error {
	place, to := connectorPlace(existing.Type, existing.Config), "this workspace"
	if existing.Config["project_id"] != "" {
		to = "this project"
	}
	msg := fmt.Sprintf("%s is already connected to %s", place, to)
	if existing.Name != "" && existing.Name != place {
		msg += fmt.Sprintf(" as %q", existing.Name)
	}
	_ = apiErr(c, http.StatusConflict, msg+". To connect it with other settings, remove that connector first")
	return errAccessDenied
}

// connectedElsewhere answers a repository that feeds another project of the
// workspace. It names that project to a caller who may manage its connectors.
func (s *Server) connectedElsewhere(c *echo.Context, wsID string, existing bstore.ConnectorConfig) error {
	ctx, project := c.Request().Context(), "another project of this workspace"
	if existing.Config["project_id"] == "" {
		project = "this workspace without a project"
	} else if s.ContentStore != nil && s.connectorRemoval(ctx, wsID, existing.ID) == nil {
		if p, err := s.ContentStore.GetProject(ctx, existing.Config["project_id"]); err == nil && p != nil {
			project = fmt.Sprintf("the project %q", p.Name)
		}
	}
	_ = apiErr(c, http.StatusConflict, fmt.Sprintf(
		"%s is connected to %s, and the GitHub App feeds one project from a repository. Remove that connector first, then connect the repository here",
		connectorPlace(existing.Type, existing.Config), project))
	return errAccessDenied
}

// workspaceConnectors lists the connectors of a workspace with their secrets
// redacted. A server without a config store names its live ones.
func (s *Server) workspaceConnectors(ctx context.Context, wsID string) ([]bstore.ConnectorConfig, error) {
	if s.ConnectorConfigStore != nil {
		return s.ConnectorConfigStore.List(ctx, wsID)
	}
	var live []bstore.ConnectorConfig
	for _, conn := range s.Services.Connector.ListActive(wsID) {
		live = append(live, bstore.ConnectorConfig{ID: conn.ID, WorkspaceID: wsID, Name: conn.Name})
	}
	return live, nil
}

// repoConnector is the forge connector that the GitHub setup changes when it
// binds a repository to a project: the one that binds the two already, or one
// that feeds no project, because it names none or its project is gone. It is
// nil when there is none. Whoever manages connectors in the workspace may
// change one that feeds no project.
func (s *Server) repoConnector(ctx context.Context, wsID, repoURL, projectID string) (*bstore.ConnectorConfig, error) {
	existing, err := s.workspaceConnectors(ctx, wsID)
	if err != nil {
		return nil, err
	}
	var idle *bstore.ConnectorConfig
	place := connectorPlace("forge", map[string]string{"repo": repoURL})
	for i, cfg := range existing {
		if cfg.Type != "forge" || connectorPlace("forge", cfg.Config) != place {
			continue
		}
		if cfg.Config["project_id"] == projectID {
			return &existing[i], nil
		}
		if s.ContentStore == nil {
			continue
		}
		if _, err := s.ContentStore.GetProject(ctx, cfg.Config["project_id"]); errors.Is(err, sql.ErrNoRows) {
			idle = &existing[i]
		} else if err != nil {
			return nil, fmt.Errorf("read the connector's project: %w", err)
		}
	}
	return idle, nil
}

// connectorPlace names what a connector connects, written one way: a
// repository or a site by its host and path, a Figma file by its key. HubSpot
// has one place. It is empty for a type or an address it cannot name.
func connectorPlace(connType string, config map[string]string) string {
	switch connType {
	case "forge":
		if repo, err := forge.ParseRepo(config["repo"]); err == nil {
			return strings.ToLower(repo.Host + "/" + repo.Path)
		}
	case "wordpress":
		if u, err := url.Parse(config["url"]); err == nil && u.Host != "" {
			host := strings.ToLower(u.Host)
			if port := u.Port(); port == "80" || port == "443" {
				host = strings.TrimSuffix(host, ":"+port)
			}
			return host + strings.TrimRight(u.Path, "/")
		}
	case "figma":
		return config["file_key"]
	case "hubspot":
		return "HubSpot"
	}
	return ""
}
