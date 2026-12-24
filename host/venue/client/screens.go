package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/neokapi/neokapi/core/change"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/host/screens/screentypes"
)

// The project screens a Bowrain server draws: the Overview, the Reader, the
// questions Decide asks and the rules in force, each at the client's stream.
// The server answers each with the host/screens DTO the desktop draws the
// same screen from.

// screenPath is the path of one screen route under the server base URL,
// /api/v1/<ws>/<project>/<route>.
func (c *Client) screenPath(route string) string {
	return strings.TrimPrefix(c.projectPrefix(), c.baseURL) + "/" + route
}

// OverviewSummary reads the project's Overview: GET /:ws/:id/map/:ref.
func (c *Client) OverviewSummary(ctx context.Context) (*screentypes.OverviewSummaryDTO, error) {
	var out screentypes.OverviewSummaryDTO
	if err := c.DoJSON(ctx, http.MethodGet, c.screenPath("map/"+c.ref()), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ReaderFile reads one item of the project in the Reader:
// GET /:ws/:id/reader/:ref?item=<name>.
func (c *Client) ReaderFile(ctx context.Context, item string) (*screentypes.ReaderFileDTO, error) {
	var out screentypes.ReaderFileDTO
	q := url.Values{"item": {item}}
	if err := c.DoJSON(ctx, http.MethodGet, c.screenPath("reader/"+c.ref()), q, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RulesDecideView reads the questions waiting for a decision:
// GET /:ws/:id/rules/:ref/decide.
func (c *Client) RulesDecideView(ctx context.Context) (*screentypes.RulesDecideViewDTO, error) {
	var out screentypes.RulesDecideViewDTO
	if err := c.DoJSON(ctx, http.MethodGet, c.screenPath("rules/"+c.ref()+"/decide"), nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// KeptRules reads the rules in force and who kept each:
// GET /:ws/:id/rules/:ref/kept.
func (c *Client) KeptRules(ctx context.Context) ([]screentypes.KeptRuleDTO, error) {
	out := []screentypes.KeptRuleDTO{}
	if err := c.DoJSON(ctx, http.MethodGet, c.screenPath("rules/"+c.ref()+"/kept"), nil, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ReadPassage reads a place in a document of the project:
// POST /:ws/projects/:id/streams/:stream/passages/read. A place that is not
// there is a *change.Error, as it is for a passage of a checkout.
func (c *Client) ReadPassage(ctx context.Context, q passage.Request) (*passage.Passage, error) {
	path := "/api/v1/" + c.workspace + "/projects/" + url.PathEscape(c.projectID) + "/streams/" + c.ref() + "/passages/read"
	var out passage.Passage
	err := c.DoJSON(ctx, http.MethodPost, path, nil, q, &out)
	if se, ok := errors.AsType[*StatusError](err); ok {
		var body struct {
			Refusal *change.Error `json:"refusal"`
		}
		if json.Unmarshal([]byte(se.Body), &body) == nil && body.Refusal != nil {
			return nil, body.Refusal
		}
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}
