package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	"github.com/neokapi/neokapi/core/ref"
	"github.com/neokapi/neokapi/core/storage/compression"
	"github.com/neokapi/neokapi/core/venue"
)

// defaultHTTPClient is the http.Client used by package-level helper functions.
// Each of them carries a bearer token, so it follows no redirect off the
// server it was sent to (PinnedHTTPClient).
var defaultHTTPClient = PinnedHTTPClient(30 * time.Second)

// PinnedHTTPClient returns an http.Client for requests that carry a token. It
// refuses a redirect to another scheme or host than the request was first sent
// to, so the token never follows a redirect off that server. A zero timeout
// means none, for a long-lived stream that its context ends.
func PinnedHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: refuseRedirectsOffFirstHost}
}

// refuseRedirectsOffFirstHost is the CheckRedirect of PinnedHTTPClient.
func refuseRedirectsOffFirstHost(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	first := via[0].URL
	if req.URL.Scheme != first.Scheme || req.URL.Host != first.Host {
		return fmt.Errorf("stopped a redirect to %s://%s: requests go only to %s://%s", req.URL.Scheme, req.URL.Host, first.Scheme, first.Host)
	}
	return nil
}

// StreamHeader is an HTTP header name for the active stream. No request in
// this package sends or reads it: every sync and asset route carries the
// stream as the `:ref` path segment (see streamPrefix and assetPrefix).
const StreamHeader = "X-Bowrain-Stream"

// Client is a REST client for the venue server's sync API.
// It supports two auth modes:
//   - ClaimToken: unclaimed project, flat routes /api/v1/projects/:id/sync/*
//   - JWT + workspace: workspace project, routes /api/v1/:ws/:id/sync/:ref/*
//
// It is bound to one project for its whole life: the project id and workspace
// are constructor arguments, not per-call ones.
type Client struct {
	*Transport

	projectID string
	workspace string // workspace slug; empty for unclaimed (ClaimToken) projects
	stream    string // active stream name; empty or "main" means default

	compressor *compression.Pool // optional zstd compressor for chunk upload

	// trees keeps the trees this client fetched, or is nil (KeepTrees).
	trees *keptTrees

	// streamIdleBound overrides runStreamIdleBound for a run's event stream.
	// Zero means the default; a test sets it to keep its wait short.
	streamIdleBound time.Duration
}

// NewWorkspaceClient creates a client that uses workspace-scoped routes with auth.
func NewWorkspaceClient(serverURL, workspace, projectID, authToken string) *Client {
	return &Client{
		Transport: NewTransport(serverURL, authToken),
		projectID: projectID,
		workspace: workspace,
	}
}

// NewWorkspaceClientOn creates a client on workspace-scoped routes that sends
// its requests through t. Clients that share one sign-in share its transport,
// so they refresh an expired access token once between them.
func NewWorkspaceClientOn(t *Transport, workspace, projectID string) *Client {
	return &Client{Transport: t, projectID: projectID, workspace: workspace}
}

// NewClaimTokenClient creates a client that uses claim token auth for anonymous projects.
func NewClaimTokenClient(serverURL, projectID, claimToken string) *Client {
	t := NewTransport(serverURL, "")
	t.claimToken = claimToken
	return &Client{
		Transport: t,
		projectID: projectID,
	}
}

// NewProjectBearerClient creates a client that uses bearer auth (JWT or API token)
// with flat project routes (no workspace). This supports CI scenarios where the
// project has been claimed but the local config doesn't store the workspace slug.
func NewProjectBearerClient(serverURL, projectID, authToken string) *Client {
	return &Client{
		Transport: NewTransport(serverURL, authToken),
		projectID: projectID,
	}
}

// ProjectID is the id of the project the client acts for.
func (c *Client) ProjectID() string { return c.projectID }

// projectPrefix returns the URL prefix for project-scoped endpoints.
// Bowrain AD-011: workspace project uses bare slug /:ws/:pid, unclaimed uses /projects/:pid.
func (c *Client) projectPrefix() string {
	if c.workspace != "" {
		return fmt.Sprintf("%s/api/v1/%s/%s", c.baseURL, c.workspace, c.projectID)
	}
	return fmt.Sprintf("%s/api/v1/projects/%s", c.baseURL, c.projectID)
}

// ref returns the active stream/tag ref, defaulting to "main".
func (c *Client) ref() string {
	if c.stream != "" {
		return url.PathEscape(c.stream)
	}
	return "main"
}

// streamPrefix returns the URL prefix for sync-scoped endpoints.
// Bowrain AD-011: resource-first ref pattern: /:ws/:pid/sync/:ref
func (c *Client) streamPrefix() string {
	return c.projectPrefix() + "/sync/" + c.ref()
}

// assetPrefix returns the URL prefix for asset-scoped endpoints.
// Bowrain AD-011: resource-first ref pattern: /:ws/:pid/assets/:ref
func (c *Client) assetPrefix() string {
	return c.projectPrefix() + "/assets/" + c.ref()
}

// SetStream sets the active stream for all subsequent requests.
// Empty or "main" means the default stream.
func (c *Client) SetStream(stream string) {
	c.stream = stream
}

// EnableCompression enables zstd compression for chunk uploads.
// Call with nil dict for default compression, or pass a trained dictionary.
func (c *Client) EnableCompression(dict []byte) {
	c.compressor = compression.NewPool(dict)
}

// Stream returns the current active stream name.
func (c *Client) Stream() string {
	if c.stream == "" {
		return "main"
	}
	return c.stream
}

// SyncPushRequest is the request body for pushing blocks.
type SyncPushRequest struct {
	Blocks []BlockInput `json:"blocks"`
	Items  []ItemMeta   `json:"items,omitempty"`
}

// ItemMeta carries per-item editor metadata generated during push.
//
// The JSON tags are not free: on the sync path this struct is marshaled into
// the commit manifest and read back by the worker as a pb.SyncItemMeta, so a
// tag that does not match the generated one silently drops the field. That is
// what happened to BlockIndex, which travelled as "block_index" against the
// proto's "block_index_json" and never reached a stored item. Keep the tags
// aligned with core/proto/sync/v1.SyncItemMeta.
type ItemMeta struct {
	Name        string `json:"name"`                       // item name (relative file path)
	Format      string `json:"format"`                     // detected format
	BlockIndex  string `json:"block_index_json,omitempty"` // JSON-serialized BlockIndex
	PreviewHTML string `json:"preview_html,omitempty"`     // pre-rendered editor preview HTML

	// Collection names the recipe collection whose glob claims this item's
	// path: the linkage that gives the item a place in the project's declared
	// structure. Empty when no collection claims it: an ad-hoc file syncs
	// ungrouped, governed by the project's default point.
	Collection string `json:"collection,omitempty"`
}

// BlockInput represents a block in the API.
type BlockInput struct {
	ID         string `json:"id"`
	Text       string `json:"text"`
	Name       string `json:"name,omitempty"`
	Type       string `json:"type,omitempty"`
	ItemName   string `json:"item_name,omitempty"`
	Collection string `json:"collection,omitempty"`
}

// SyncPushResponse is the response from a push.
type SyncPushResponse struct {
	Stored    int    `json:"stored"`
	NewCursor int64  `json:"new_cursor"`
	PushID    string `json:"push_id,omitempty"`

	// UndeclaredCollections carries forward what the init negotiation reported:
	// recipe-owned collections the server holds that this push no longer
	// declares. Not a server field on the commit response. Push copies it here
	// so one return value carries the whole push's outcome.
	UndeclaredCollections []string `json:"-"`

	// BlocksUploaded and ChunkCount are what this push actually put on the
	// wire after diff negotiation, filled in by Push, not by the server.
	// Distinct from the caller's changed-block count: a push that carried 75k
	// candidate blocks and uploaded none is a bug the changed count hides.
	BlocksUploaded int `json:"-"`
	ChunkCount     int `json:"-"`

	// ServerRef is the freshness ref the init negotiation reported, carried
	// forward by Push like UndeclaredCollections. It is what a project pushing
	// before it has ever pulled learns about the governance it did NOT write:
	// the components this push put in force are its own to record, and this
	// fills in the rest without a second round trip.
	ServerRef *ref.Ref `json:"-"`

	// Governance is what the venue's review gate already knows it will not
	// accept: verdicts this push carries for a language the pusher holds no
	// review permission for. The venue checks the rest in the worker and
	// reports it on the status endpoint, so this is an early half of the
	// same answer, not a different one.
	Governance *venue.PushGovernance `json:"governance,omitempty"`
}

// ChangeEntry represents a single change log entry from the server.
type ChangeEntry struct {
	Seq         int64     `json:"seq"`
	BlockID     string    `json:"block_id"`
	ChangeType  string    `json:"change_type"`
	Locale      string    `json:"locale,omitempty"`
	ContentHash string    `json:"content_hash,omitempty"`
	LoggedAt    time.Time `json:"logged_at,omitzero"`
}

// SyncPullResponse is the response from a pull.
type SyncPullResponse struct {
	Changes   []ChangeEntry `json:"changes"`
	NewCursor int64         `json:"new_cursor"`
	HasMore   bool          `json:"has_more"`
}

// PushStatusResponse is the response from the push status endpoint.
type PushStatusResponse struct {
	PushID     string `json:"push_id"`
	Status     string `json:"status"` // "no_jobs", "in_progress", "completed", "failed"
	Total      int    `json:"total"`
	Completed  int    `json:"completed"`
	Failed     int    `json:"failed"`
	InProgress int    `json:"in_progress"`

	// Reason is why a failed job failed, as the server recorded it: the cause
	// and, for a refusal, what to do about it. Empty while nothing failed.
	Reason string `json:"reason,omitempty"`

	// Governance is what the venue's review gate refused: the approvals this
	// push carried that the pusher was not entitled to make.
	// The verdicts were not recorded and the rungs were not written; the
	// content landed regardless, at translated.
	Governance *venue.PushGovernance `json:"governance,omitempty"`

	// Terms and Ledger are what the push's terminology and context ledger
	// parts did, once its transaction committed. Nil for a part the push did
	// not carry, and for a push still being applied.
	Terms  *venue.PushTermsOutcome  `json:"terms,omitempty"`
	Ledger *venue.PushLedgerOutcome `json:"ledger,omitempty"`

	// VoiceLeft names the voice profiles the push carried that the venue
	// already holds, and left as it holds them (venue.PushParts.VoiceLeft).
	VoiceLeft []string `json:"voice_left,omitempty"`

	// Retired, Returned and Outside are venue.PushParts' own: the files the
	// push found gone, those it brought back, and what the venue holds that
	// the recipe does not mention.
	Retired  []string           `json:"retired,omitempty"`
	Returned []string           `json:"returned,omitempty"`
	Outside  *venue.PushOutside `json:"outside_recipe,omitempty"`
	// Translations is what the venue did with the translations of the
	// project's files (venue.PushParts.Translations).
	Translations *venue.PushTranslations `json:"translations,omitempty"`
	// Merges is what the push left of the originals that somebody changed on
	// the venue (venue.PushParts.Merges).
	Merges *venue.PushMerges `json:"merges,omitempty"`
}

// BlockContent represents a block with its translations from the server.
type BlockContent struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	ItemName string            `json:"item_name"`
	Source   string            `json:"source"`
	Targets  map[string]string `json:"targets"` // locale → plain text
}

// Pull fetches full blocks, terms, and media from the server since the given cursor.
// Returns a RichPullResponse with structured SyncBlock records. The response is
// automatically decompressed when the server returns zstd-compressed data.
func (c *Client) Pull(ctx context.Context, cursor int64, locales []string, limit int) (*RichPullResponse, error) {
	return c.pull(ctx, "", cursor, -1, locales, limit)
}

// PullSince fetches a page as Pull does, and asks for the decisions written
// since decisionsSince rather than the whole ledger: 0 asks for the whole
// ledger, and a position the previous page returned
// (RichPullResponse.DecisionsPosition) asks for what was written after it. A
// server that serves no part of the ledger answers with the whole of it and
// no position, as it answers Pull.
func (c *Client) PullSince(ctx context.Context, cursor, decisionsSince int64, locales []string, limit int) (*RichPullResponse, error) {
	if decisionsSince < 0 {
		decisionsSince = 0
	}
	return c.pull(ctx, "", cursor, decisionsSince, locales, limit)
}

// PullAt fetches a page of the translations the release tag at holds: the
// stream's translated blocks as they stood when the tag was made. cursor pages
// through the tag (0 for the first page) and is no position in the stream.
//
// It fails when the server does not answer for the tag, as a server too old to
// know the parameter does: it serves the live stream instead, and those
// translations are not the tag's.
func (c *Client) PullAt(ctx context.Context, at string, cursor int64, locales []string, limit int) (*RichPullResponse, error) {
	if at == "" {
		return nil, errors.New("pull at a tag: no tag named")
	}
	resp, err := c.pull(ctx, at, cursor, -1, locales, limit)
	if err != nil {
		return nil, err
	}
	if resp.At != at {
		return nil, fmt.Errorf("pull at %s: the server does not serve a pull at a tag; it needs a newer Bowrain server", at)
	}
	return resp, nil
}

// pull fetches one page. decisionsSince below 0 leaves the ledger position
// unsent, and the server answers with the whole ledger.
func (c *Client) pull(ctx context.Context, at string, cursor, decisionsSince int64, locales []string, limit int) (*RichPullResponse, error) {
	u, err := url.Parse(c.streamPrefix() + "/pull")
	if err != nil {
		return nil, fmt.Errorf("parse URL: %w", err)
	}

	q := u.Query()
	q.Set("cursor", strconv.FormatInt(cursor, 10))
	if decisionsSince >= 0 {
		q.Set("decisions_since", strconv.FormatInt(decisionsSince, 10))
	}
	if at != "" {
		q.Set("at", at)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if len(locales) > 0 {
		q.Set("locales", strings.Join(locales, ","))
	}
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Accept-Encoding", "zstd, gzip")

	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("pull request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("pull", resp.StatusCode, respBody)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read pull response: %w", err)
	}

	// Decompress zstd if the server compressed the response.
	if resp.Header.Get("Content-Encoding") == "zstd" {
		decompressor := compression.NewPool(nil)
		body, err = decompressor.Decompress(body)
		if err != nil {
			return nil, fmt.Errorf("decompress pull response: %w", err)
		}
	}

	var result RichPullResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("decode pull response: %w", err)
	}
	return &result, nil
}

// PushStatus checks the status of auto-triggered translation jobs for a push.
func (c *Client) PushStatus(ctx context.Context, pushID string) (*PushStatusResponse, error) {
	u, err := url.Parse(c.streamPrefix() + "/status")
	if err != nil {
		return nil, fmt.Errorf("parse URL: %w", err)
	}

	q := u.Query()
	q.Set("push_id", pushID)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("push status request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("push status", resp.StatusCode, respBody)
	}

	var result PushStatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode push status response: %w", err)
	}
	return &result, nil
}

// GetBlocks fetches blocks for a specific item (source file) with full structured
// content including segments, spans, annotations, and metadata.
func (c *Client) GetBlocks(ctx context.Context, itemName string) ([]SyncBlock, error) {
	u, err := url.Parse(c.streamPrefix() + "/blocks")
	if err != nil {
		return nil, fmt.Errorf("parse URL: %w", err)
	}
	q := u.Query()
	if itemName != "" {
		q.Set("item_name", itemName)
	}
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("get blocks request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("get blocks", resp.StatusCode, respBody)
	}

	var blocks []SyncBlock
	if err := json.NewDecoder(resp.Body).Decode(&blocks); err != nil {
		return nil, fmt.Errorf("decode blocks response: %w", err)
	}
	return blocks, nil
}

// ProjectMetadata contains server-side project metadata fetched during sync.
type ProjectMetadata struct {
	ID                    string   `json:"id"`
	Name                  string   `json:"name"`
	DefaultSourceLanguage string   `json:"default_source_language"`
	TargetLanguages       []string `json:"target_languages"`
	// Properties are the project's settings a person sets on the platform,
	// such as venue.PropertyRedraftOnContractChange.
	Properties map[string]string `json:"properties,omitempty"`
}

// GetProjectMetadata fetches project metadata from the server.
// This reuses the existing GET /projects/:id endpoint.
func (c *Client) GetProjectMetadata(ctx context.Context) (*ProjectMetadata, error) {
	u := c.projectPrefix()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("get project metadata: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("get project metadata", resp.StatusCode, respBody)
	}

	var meta ProjectMetadata
	if err := json.NewDecoder(resp.Body).Decode(&meta); err != nil {
		return nil, fmt.Errorf("decode project metadata: %w", err)
	}
	return &meta, nil
}

// NewProject is what a project tells a venue about itself when it connects.
type NewProject struct {
	// ID is the project's own id, the recipe's `id:`, when it has one. The
	// venue keeps it instead of minting another, so the project is named the
	// same way locally and on the venue, and a second clone connecting with
	// the same id is answered with the project the venue already holds. A
	// recipe with no id sends none and the venue mints one.
	ID string
	// ContextKey is the key the checkout records its context under
	// (KapiProject.Identity): the id, or the name of a recipe with no id.
	// The venue keys the project's context by it, so the checkout and the
	// venue continue one log. Empty lets the venue mint one, which the
	// checkout then adopts.
	ContextKey string
	// Name labels the project on the venue.
	Name string
	// SourceLocale is the project's default source language.
	SourceLocale string
	// TargetLocales may be empty, which the venue reads as dynamic.
	TargetLocales []string
}

// payload is the request body the create routes take.
func (p NewProject) payload() map[string]any {
	payload := map[string]any{
		"name":                    p.Name,
		"default_source_language": p.SourceLocale,
	}
	if p.ID != "" {
		payload["id"] = p.ID
	}
	if p.ContextKey != "" {
		payload["context_key"] = p.ContextKey
	}
	if len(p.TargetLocales) > 0 {
		payload["target_languages"] = p.TargetLocales
	}
	return payload
}

// CreatedProject is what a create route answers: the project, the workspace
// it is in, the claim token of an anonymous project, and the key its context
// is recorded under, which the checkout adopts as its recipe's id.
type CreatedProject struct {
	ID            string
	WorkspaceSlug string
	ClaimToken    string
	ContextKey    string
}

// createdOrRecognized reports whether a create route accepted the project:
// 201 for one it made, 200 for one it already held under the id sent.
func createdOrRecognized(status int) bool {
	return status == http.StatusCreated || status == http.StatusOK
}

// CreateAnonymousProject creates a new anonymous project on a Bowrain server.
// No authentication is required. Returns the project ID, its claim token and
// its context key. If email is non-empty, the server sends a claim email to
// that address.
func CreateAnonymousProject(ctx context.Context, serverURL string, p NewProject, email string) (CreatedProject, error) {
	payload := p.payload()
	if email != "" {
		payload["email"] = email
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return CreatedProject{}, fmt.Errorf("marshal request: %w", err)
	}

	u := strings.TrimRight(serverURL, "/") + "/api/v1/projects/anonymous"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return CreatedProject{}, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := defaultHTTPClient.Do(req)
	if err != nil {
		return CreatedProject{}, fmt.Errorf("create anonymous project: %w", err)
	}
	defer resp.Body.Close()

	if !createdOrRecognized(resp.StatusCode) {
		respBody, _ := io.ReadAll(resp.Body)
		return CreatedProject{}, NewStatusError("create anonymous project", resp.StatusCode, respBody)
	}

	var result struct {
		ProjectID  string `json:"project_id"`
		ClaimToken string `json:"claim_token"`
		ContextKey string `json:"context_key"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return CreatedProject{}, fmt.Errorf("decode response: %w", err)
	}

	return CreatedProject{ID: result.ProjectID, ClaimToken: result.ClaimToken, ContextKey: result.ContextKey}, nil
}

// CreateAuthenticatedProject creates a project on the server as an authenticated user.
// The project is created in the user's workspace. Returns the project ID,
// which is p.ID when one was sent and the venue accepted it, the workspace,
// and the project's context key.
func CreateAuthenticatedProject(ctx context.Context, serverURL, token string, p NewProject, workspace string) (CreatedProject, error) {
	// AD-011: authenticated projects are created under the workspace-scoped
	// collection (POST /api/v1/:ws/projects). There is no flat /api/v1/projects
	// create route, so resolve the caller's workspace when one isn't supplied
	// (single workspace → use it; otherwise the first; callers may pass an
	// explicit slug to target a specific one). With an API token the server
	// lists only the workspace the token was minted in, so the project is
	// created there.
	if workspace == "" {
		wss, werr := ListWorkspaces(ctx, serverURL, token)
		if werr != nil {
			return CreatedProject{}, fmt.Errorf("resolve workspace: %w", werr)
		}
		if len(wss) == 0 {
			return CreatedProject{}, errors.New("no workspace available for this account. Create one first (kapi workspace create)")
		}
		workspace = wss[0].Slug
	}

	body, err := json.Marshal(p.payload())
	if err != nil {
		return CreatedProject{}, fmt.Errorf("marshal request: %w", err)
	}

	u := strings.TrimRight(serverURL, "/") + "/api/v1/" + url.PathEscape(workspace) + "/projects"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return CreatedProject{}, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := defaultHTTPClient.Do(req)
	if err != nil {
		return CreatedProject{}, fmt.Errorf("create project: %w", err)
	}
	defer resp.Body.Close()

	if !createdOrRecognized(resp.StatusCode) {
		respBody, _ := io.ReadAll(resp.Body)
		return CreatedProject{}, NewStatusError("create project", resp.StatusCode, respBody)
	}

	var result struct {
		ID            string `json:"id"`
		WorkspaceSlug string `json:"workspace_slug"`
		ContextKey    string `json:"context_key"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return CreatedProject{}, fmt.Errorf("decode response: %w", err)
	}

	// The workspace-scoped create route may not echo the slug (it's in the URL);
	// fall back to the workspace we resolved/targeted.
	slug := result.WorkspaceSlug
	if slug == "" {
		slug = workspace
	}
	return CreatedProject{ID: result.ID, WorkspaceSlug: slug, ContextKey: result.ContextKey}, nil
}

// ProjectIdentity is where an existing project lives and the key its context
// is recorded under.
type ProjectIdentity struct {
	WorkspaceSlug string
	ContextKey    string
}

// ProjectContextKey reads the context key of an existing project, the
// identity a checkout connecting to it adopts. A workspace slug that is empty
// is found among the workspaces the token may read.
func ProjectContextKey(ctx context.Context, serverURL, token, workspace, projectID string) (ProjectIdentity, error) {
	if projectID == "" {
		return ProjectIdentity{}, errors.New("read a project's context key: no project named")
	}
	slugs := []string{workspace}
	if workspace == "" {
		wss, err := ListWorkspaces(ctx, serverURL, token)
		if err != nil {
			return ProjectIdentity{}, fmt.Errorf("resolve workspace: %w", err)
		}
		slugs = slugs[:0]
		for _, ws := range wss {
			slugs = append(slugs, ws.Slug)
		}
	}
	var last error
	for _, slug := range slugs {
		u := strings.TrimRight(serverURL, "/") + "/api/v1/" + url.PathEscape(slug) + "/" + url.PathEscape(projectID) + "?view=summary"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return ProjectIdentity{}, fmt.Errorf("create request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := send(defaultHTTPClient, req)
		if err != nil {
			return ProjectIdentity{}, fmt.Errorf("read project %s: %w", projectID, err)
		}
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			last = NewStatusError("read project", resp.StatusCode, body)
			continue
		}
		var result struct {
			ContextKey string `json:"context_key"`
		}
		err = json.NewDecoder(resp.Body).Decode(&result)
		_ = resp.Body.Close()
		if err != nil {
			return ProjectIdentity{}, fmt.Errorf("decode project %s: %w", projectID, err)
		}
		return ProjectIdentity{WorkspaceSlug: slug, ContextKey: result.ContextKey}, nil
	}
	if last == nil {
		last = fmt.Errorf("no workspace this account belongs to has project %s", projectID)
	}
	return ProjectIdentity{}, last
}

// WorkspaceInfo contains basic workspace metadata returned by ListWorkspaces.
type WorkspaceInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
	Type string `json:"type"`
}

// ListWorkspaces returns the workspaces accessible to the authenticated user.
func ListWorkspaces(ctx context.Context, serverURL, token string) ([]WorkspaceInfo, error) {
	u := strings.TrimRight(serverURL, "/") + "/api/v1/workspaces"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := defaultHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("list workspaces", resp.StatusCode, respBody)
	}

	var result []WorkspaceInfo
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	return result, nil
}

// ProjectInfo contains project metadata returned by GetProject.
type ProjectInfo struct {
	ID                    string   `json:"id"`
	Name                  string   `json:"name"`
	DefaultSourceLanguage string   `json:"default_source_language"`
	TargetLanguages       []string `json:"target_languages"`
	WorkspaceID           string   `json:"workspace_id"`
}

// GetProject retrieves a project by ID.
func GetProject(ctx context.Context, serverURL, token, projectID string) (*ProjectInfo, error) {
	u := fmt.Sprintf("%s/api/v1/projects/%s", strings.TrimRight(serverURL, "/"), projectID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := defaultHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("get project: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("get project", resp.StatusCode, respBody)
	}

	var result ProjectInfo
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &result, nil
}

// DeleteProject deletes a project by ID.
func DeleteProject(ctx context.Context, serverURL, token, projectID string) error {
	u := fmt.Sprintf("%s/api/v1/projects/%s", strings.TrimRight(serverURL, "/"), projectID)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := defaultHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("delete project: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		respBody, _ := io.ReadAll(resp.Body)
		return NewStatusError("delete project", resp.StatusCode, respBody)
	}
	return nil
}

// ClaimProjectResponse is returned after claiming an anonymous project.
type ClaimProjectResponse struct {
	ProjectID     string `json:"project_id"`
	WorkspaceSlug string `json:"workspace_slug"`
}

// ClaimProject moves an anonymous project into the user's workspace.
func ClaimProject(ctx context.Context, serverURL, token, claimToken string) (*ClaimProjectResponse, error) {
	payload := map[string]string{"claim_token": claimToken}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	u := strings.TrimRight(serverURL, "/") + "/api/v1/projects/claim"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := defaultHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("claim project: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("claim project", resp.StatusCode, respBody)
	}

	var result ClaimProjectResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &result, nil
}

// JoinWorkspace accepts a workspace invite code and joins the workspace.
func JoinWorkspace(ctx context.Context, serverURL, token, inviteCode string) error {
	u := fmt.Sprintf("%s/api/v1/join/%s", strings.TrimRight(serverURL, "/"), inviteCode)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := defaultHTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("join workspace: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		respBody, _ := io.ReadAll(resp.Body)
		return NewStatusError("join workspace", resp.StatusCode, respBody)
	}
	return nil
}

// CreateWorkspace creates a new team workspace on the server and returns it.
func CreateWorkspace(ctx context.Context, serverURL, token, name, slug string) (*WorkspaceInfo, error) {
	payload := map[string]string{
		"name": name,
		"slug": slug,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	u := strings.TrimRight(serverURL, "/") + "/api/v1/workspaces"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := defaultHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("create workspace: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("create workspace", resp.StatusCode, respBody)
	}

	var result WorkspaceInfo
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	return &result, nil
}

// ---------------------------------------------------------------------------
// Stream management
// ---------------------------------------------------------------------------

// StreamInfo represents a stream in the API.
type StreamInfo struct {
	Name        string `json:"name"`
	Parent      string `json:"parent"`
	BaseCursor  int64  `json:"base_cursor"`
	Archived    bool   `json:"archived"`
	Description string `json:"description"`
	CreatedAt   string `json:"created_at"`
	CreatedBy   string `json:"created_by"`
}

// CreateStreamRequest is the request body for creating a stream.
type CreateStreamRequest struct {
	Name        string `json:"name"`
	Parent      string `json:"parent,omitempty"`
	Description string `json:"description,omitempty"`
}

// MergeStreamResponse is the response from merging a stream.
type MergeStreamResponse struct {
	MergedBlocks   int `json:"merged_blocks"`
	AddedBlocks    int `json:"added_blocks"`
	ModifiedBlocks int `json:"modified_blocks"`
	RemovedBlocks  int `json:"removed_blocks"`
}

// StreamChange is a text or a translation that reads differently in a stream and
// its parent, or that only one of them has.
type StreamChange struct {
	// ChangeType is added for what only the stream has, removed for what only the
	// parent has, and modified.
	ChangeType string          `json:"change_type"`
	Place      passage.Address `json:"place"`
	// Locale is the language of a translation, empty for the text itself.
	Locale string      `json:"locale,omitempty"`
	Source []model.Run `json:"source"`
	Text   []model.Run `json:"text,omitempty"`
	// Was is what the parent says where the two differ.
	Was []model.Run `json:"was,omitempty"`
}

// StreamDiff is how a stream and its parent differ. The numbers count every change.
type StreamDiff struct {
	StreamName string         `json:"stream_name"`
	ParentName string         `json:"parent_name"`
	Added      int            `json:"added"`
	Modified   int            `json:"modified"`
	Removed    int            `json:"removed"`
	Changes    []StreamChange `json:"changes"`
}

// Total is how many changes there are.
func (d *StreamDiff) Total() int { return d.Added + d.Modified + d.Removed }

// ListStreams returns all streams for the current project.
func (c *Client) ListStreams(ctx context.Context, includeArchived bool) ([]StreamInfo, error) {
	u := c.projectPrefix() + "/streams"
	if includeArchived {
		u += "?include_archived=true"
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list streams: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("list streams", resp.StatusCode, respBody)
	}

	var streams []StreamInfo
	if err := json.NewDecoder(resp.Body).Decode(&streams); err != nil {
		return nil, fmt.Errorf("decode streams: %w", err)
	}
	return streams, nil
}

// CreateStream creates a new stream.
func (c *Client) CreateStream(ctx context.Context, csReq CreateStreamRequest) (*StreamInfo, error) {
	body, err := json.Marshal(csReq)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	u := c.projectPrefix() + "/streams"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("create stream: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("create stream", resp.StatusCode, respBody)
	}

	var stream StreamInfo
	if err := json.NewDecoder(resp.Body).Decode(&stream); err != nil {
		return nil, fmt.Errorf("decode stream: %w", err)
	}
	return &stream, nil
}

// StreamTag is a tag on a stream, as the server returns it.
type StreamTag struct {
	Name   string `json:"name"`
	Stream string `json:"stream"`
	Kind   string `json:"kind"`
	Cursor int64  `json:"cursor"`
	// Snapshot reports that the tag holds the stream's translations as they
	// stood when it was made, so `kapi pull --at` can read them.
	Snapshot  bool      `json:"snapshot"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

// TagRelease tags the active stream's current state as a release named name.
// The server keeps a copy of the stream's translations with the tag, which a
// pull at the tag (PullAt) reads.
func (c *Client) TagRelease(ctx context.Context, name string) (*StreamTag, error) {
	body, err := json.Marshal(map[string]string{"name": name, "stream": c.Stream(), "kind": "release"})
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.projectPrefix()+"/tags", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("tag release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("tag release", resp.StatusCode, respBody)
	}
	var tag StreamTag
	if err := json.NewDecoder(resp.Body).Decode(&tag); err != nil {
		return nil, fmt.Errorf("decode tag: %w", err)
	}
	if !tag.Snapshot {
		return &tag, fmt.Errorf("tag release %s: the server made the tag but kept no copy of the translations; it needs a newer Bowrain server", name)
	}
	return &tag, nil
}

// MergeStream merges a stream into its parent.
func (c *Client) MergeStream(ctx context.Context, streamName string, dryRun bool) (*MergeStreamResponse, error) {
	payload := map[string]bool{"dry_run": dryRun}
	body, _ := json.Marshal(payload)

	u := c.projectPrefix() + "/streams/" + url.PathEscape(streamName) + "/merge"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("merge stream: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("merge stream", resp.StatusCode, respBody)
	}

	var mergeResult MergeStreamResponse
	if err := json.NewDecoder(resp.Body).Decode(&mergeResult); err != nil {
		return nil, fmt.Errorf("decode merge result: %w", err)
	}
	return &mergeResult, nil
}

// DiffStream compares a stream with its parent. The answer lists the first
// changes, and all of them when whole is set.
func (c *Client) DiffStream(ctx context.Context, streamName string, whole bool) (*StreamDiff, error) {
	diff, err := c.diffStreamFrom(ctx, streamName, 0)
	for err == nil && whole && len(diff.Changes) < diff.Total() {
		var next *StreamDiff
		if next, err = c.diffStreamFrom(ctx, streamName, len(diff.Changes)); err != nil || len(next.Changes) == 0 {
			break
		}
		diff.Added, diff.Modified, diff.Removed = next.Added, next.Modified, next.Removed
		diff.Changes = append(diff.Changes, next.Changes...)
	}
	if err != nil {
		return nil, err
	}
	return diff, nil
}

func (c *Client) diffStreamFrom(ctx context.Context, streamName string, offset int) (*StreamDiff, error) {
	u := c.projectPrefix() + "/streams/" + url.PathEscape(streamName) + "/diff?offset=" + strconv.Itoa(offset)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("diff stream: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("diff stream", resp.StatusCode, respBody)
	}

	var diff StreamDiff
	if err := json.NewDecoder(resp.Body).Decode(&diff); err != nil {
		return nil, fmt.Errorf("decode diff: %w", err)
	}
	return &diff, nil
}

// ArchiveStream archives a stream. The server answers DELETE on the stream
// itself (HandleArchiveStream) and keeps the stream's history.
func (c *Client) ArchiveStream(ctx context.Context, streamName string) error {
	u := c.projectPrefix() + "/streams/" + url.PathEscape(streamName)

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u, nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}

	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("archive stream: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		respBody, _ := io.ReadAll(resp.Body)
		return NewStatusError("archive stream", resp.StatusCode, respBody)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Asset sync (Bowrain AD-007)
// ---------------------------------------------------------------------------

// AssetInput represents an asset to push to the server.
type AssetInput struct {
	BlobKey        string            `json:"blob_key"`
	ItemName       string            `json:"item_name"`
	SourceID       string            `json:"source_id"`
	MimeType       string            `json:"mime_type"`
	Filename       string            `json:"filename"`
	SizeBytes      int64             `json:"size_bytes"`
	AltText        string            `json:"alt_text,omitempty"`
	Properties     map[string]string `json:"properties,omitempty"`
	ProcessingHint string            `json:"processing_hint,omitempty"`
}

// AssetUploadURLResponse is the response from the upload-url endpoint.
type AssetUploadURLResponse struct {
	UploadURL string `json:"upload_url,omitempty"`
	// UploadHeaders must be sent with the upload when present: the URL is
	// signed with them.
	UploadHeaders map[string]string `json:"upload_headers,omitempty"`
	Exists        bool              `json:"exists"`
}

// AssetResponse is the API response for an asset.
type AssetResponse struct {
	ID               string            `json:"id"`
	ProjectID        string            `json:"project_id"`
	ItemName         string            `json:"item_name"`
	SourceID         string            `json:"source_id"`
	BlobKey          string            `json:"blob_key"`
	MimeType         string            `json:"mime_type"`
	Filename         string            `json:"filename"`
	SizeBytes        int64             `json:"size_bytes"`
	AltText          string            `json:"alt_text"`
	Properties       map[string]string `json:"properties,omitempty"`
	ProcessingStatus string            `json:"processing_status"`
	DownloadURL      string            `json:"download_url,omitempty"`
	CreatedAt        string            `json:"created_at"`
	UpdatedAt        string            `json:"updated_at"`
}

// AssetListResponse wraps a list of assets.
type AssetListResponse struct {
	Assets []AssetResponse `json:"assets"`
}

// GetAssetUploadURL requests a pre-signed upload URL for a blob.
func (c *Client) GetAssetUploadURL(ctx context.Context, blobKey, contentType string, size int64) (*AssetUploadURLResponse, error) {
	payload := map[string]any{
		"blob_key":     blobKey,
		"content_type": contentType,
		"size":         size,
		// The upload sends the checksum headers the URL comes with, so the
		// store takes only the bytes blobKey names.
		"checksum": "sha256",
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal upload-url request: %w", err)
	}

	u := c.assetPrefix() + "/upload-url"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	// The request signs a URL and stores nothing.
	resp, err := c.Do(sameEffect(req))
	if err != nil {
		return nil, fmt.Errorf("upload-url request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("upload-url", resp.StatusCode, respBody)
	}

	var result AssetUploadURLResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode upload-url response: %w", err)
	}
	return &result, nil
}

// PushAsset registers asset metadata on the server (after blob upload).
func (c *Client) PushAsset(ctx context.Context, asset AssetInput) (*AssetResponse, error) {
	body, err := json.Marshal(asset)
	if err != nil {
		return nil, fmt.Errorf("marshal asset: %w", err)
	}

	u := c.assetPrefix()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	// Main has one record for each blob, which a second request writes again.
	// On another stream it would add a second record.
	if c.ref() == "main" {
		req = sameEffect(req)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("push asset request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("push asset", resp.StatusCode, respBody)
	}

	var result AssetResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode asset response: %w", err)
	}
	return &result, nil
}

// ListAssets fetches assets for a project, optionally filtered by item name.
func (c *Client) ListAssets(ctx context.Context, itemName string) ([]AssetResponse, error) {
	u, err := url.Parse(c.assetPrefix())
	if err != nil {
		return nil, fmt.Errorf("parse URL: %w", err)
	}
	if itemName != "" {
		q := u.Query()
		q.Set("item_name", itemName)
		u.RawQuery = q.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list assets request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("list assets", resp.StatusCode, respBody)
	}

	var result AssetListResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode assets response: %w", err)
	}
	return result.Assets, nil
}

// AssetVariantResponse is the API response for a locale variant.
type AssetVariantResponse struct {
	AssetID     string `json:"asset_id"`
	Locale      string `json:"locale"`
	BlobKey     string `json:"blob_key"`
	Status      string `json:"status"`
	MimeType    string `json:"mime_type"`
	SizeBytes   int64  `json:"size_bytes"`
	DownloadURL string `json:"download_url,omitempty"`
}

// AssetVariantListResponse wraps a list of variants.
type AssetVariantListResponse struct {
	Variants []AssetVariantResponse `json:"variants"`
}

// ListAssetVariants fetches locale variants for an asset.
func (c *Client) ListAssetVariants(ctx context.Context, assetID string) ([]AssetVariantResponse, error) {
	u := c.assetPrefix() + "/" + assetID + "/variants"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list variants request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, NewStatusError("list variants", resp.StatusCode, respBody)
	}

	var result AssetVariantListResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode variants response: %w", err)
	}
	return result.Variants, nil
}

// DownloadBlob downloads binary content from a URL (SAS URL or server proxy).
// ownAPIPath reports whether a URL addresses this client's own server, and the
// request path when it does. A root-relative URL is ours by construction; an
// absolute one is ours only if it starts at our base.
func (c *Client) ownAPIPath(downloadURL string) (string, bool) {
	if strings.HasPrefix(downloadURL, "/") {
		return downloadURL, true
	}
	if base := c.BaseURL(); base != "" && strings.HasPrefix(downloadURL, base+"/") {
		return strings.TrimPrefix(downloadURL, base), true
	}
	return "", false
}

func (c *Client) DownloadBlob(ctx context.Context, downloadURL string) ([]byte, error) {
	// A URL on our own API gets our credential; a URL anywhere else does not.
	//
	// The two are genuinely different things. A pre-signed object-storage URL
	// IS the grant, and attaching an Authorization header to it tells the
	// object store something it has no business seeing, and some backends reject
	// the request outright. Our own streaming route, which a store that cannot
	// pre-sign falls back to, is an ordinary authorized API call.
	if path, ours := c.ownAPIPath(downloadURL); ours {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL()+path, nil)
		if err != nil {
			return nil, fmt.Errorf("create download request: %w", err)
		}
		resp, err := c.Do(req)
		if err != nil {
			return nil, fmt.Errorf("download blob: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			return nil, NewStatusError("download", resp.StatusCode, body)
		}
		return io.ReadAll(resp.Body)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return nil, fmt.Errorf("create download request: %w", err)
	}
	resp, err := send(c.httpClient, req)
	if err != nil {
		return nil, fmt.Errorf("download blob: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, NewStatusError("download", resp.StatusCode, body)
	}
	return io.ReadAll(resp.Body)
}
