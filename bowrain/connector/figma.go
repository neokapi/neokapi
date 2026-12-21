package connector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	venueconn "github.com/neokapi/neokapi/core/venue/connector"

	platconn "github.com/neokapi/neokapi/bowrain/core/connector"
	"github.com/neokapi/neokapi/bowrain/safehttp"
	"github.com/neokapi/neokapi/core/model"
)

// FigmaConnector integrates with the Figma API to fetch text content.
type FigmaConnector struct {
	id       string
	connName string
	fileKey  string
	token    string
	client   *http.Client
	config   map[string]string
}

// figmaFile represents a Figma file response.
type figmaFile struct {
	Name     string    `json:"name"`
	Document figmaNode `json:"document"`
}

type figmaNode struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Type        string      `json:"type"`
	Characters  string      `json:"characters"`
	Children    []figmaNode `json:"children"`
	BoundingBox *figmaBBox  `json:"absoluteBoundingBox"`
}

type figmaBBox struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// NewFigmaConnector creates a new Figma connector.
func NewFigmaConnector(config map[string]string) (*FigmaConnector, error) {
	fileKey := config["file_key"]
	if fileKey == "" {
		return nil, errors.New("figma connector requires 'file_key' config")
	}
	token := config["token"]
	if token == "" {
		return nil, errors.New("figma connector requires 'token' config")
	}

	id := config["id"]
	if id == "" {
		id = "figma-" + fileKey
	}

	return &FigmaConnector{
		id:       id,
		connName: config["name"],
		fileKey:  fileKey,
		token:    token,
		client:   remoteClient("connector:figma"),
		config:   config,
	}, nil
}

func (c *FigmaConnector) ID() string                   { return c.id }
func (c *FigmaConnector) Name() string                 { return c.connName }
func (c *FigmaConnector) Category() venueconn.Category { return venueconn.CategoryDesign }

func (c *FigmaConnector) Configure(config map[string]string) error {
	maps.Copy(c.config, config)
	return nil
}

func (c *FigmaConnector) Close() error { return nil }

func (c *FigmaConnector) Fetch(ctx context.Context, opts platconn.FetchOptions) ([]*platconn.ContentItem, error) {
	file, err := c.fetchFile(ctx)
	if err != nil {
		return nil, err
	}

	var blocks []*model.Block
	c.extractTextNodes(&file.Document, nil, &blocks)

	return []*platconn.ContentItem{{
		ID:       c.fileKey,
		Name:     file.Name,
		Path:     c.fileKey,
		Format:   "figma",
		Blocks:   blocks,
		Metadata: map[string]string{"file_key": c.fileKey},
	}}, nil
}

func (c *FigmaConnector) Publish(ctx context.Context, items []*platconn.ContentItem, opts platconn.PublishOptions) error {
	// Figma is fetch-only: the public REST API can read a file's text but has no
	// endpoint to write text back into design nodes — that is only possible from
	// inside Figma via the Plugin/Variables API, which cannot be driven from a
	// server. This is a platform limitation, not an unfinished feature, so we
	// return a clear, stable error rather than silently no-op'ing a publish.
	return errors.New(
		"figma is a read-only source: the Figma REST API cannot write translations back into a design. " +
			"Apply them inside Figma (e.g. a Figma plugin using the Variables API)")
}

func (c *FigmaConnector) List(ctx context.Context) ([]*platconn.ContentItem, error) {
	return c.Fetch(ctx, platconn.FetchOptions{})
}

func (c *FigmaConnector) Status(ctx context.Context) (*venueconn.SyncStatus, error) {
	items, err := c.List(ctx)
	if err != nil {
		return nil, err
	}
	count := 0
	for _, item := range items {
		count += len(item.Blocks)
	}
	return &venueconn.SyncStatus{
		ConnectorID: c.id,
		LastSync:    time.Now(),
		ItemCount:   count,
	}, nil
}

func (c *FigmaConnector) fetchFile(ctx context.Context) (*figmaFile, error) {
	url := "https://api.figma.com/v1/files/" + c.fileKey
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Figma-Token", c.token)

	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch figma file: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		safehttp.Drain(resp.Body, errorBodyLimit)
		return nil, fmt.Errorf("figma API: HTTP %d", resp.StatusCode)
	}

	var file figmaFile
	if err := json.NewDecoder(resp.Body).Decode(&file); err != nil {
		return nil, fmt.Errorf("decode figma file: %w", err)
	}
	return &file, nil
}

// FigmaFrameProperty is the block property a Figma text records the frames it
// sits in under, outermost first and joined by `/` (`Settings/Account`). It is
// a format signal: a block entry of a context file places the text by it, such as
// `signals: {figma.frame: "Settings/*"}`.
const FigmaFrameProperty = "figma.frame"

// figmaContainers are the node types that name where a text is drawn, the
// ones a designer lays a screen or a component out in.
var figmaContainers = map[string]bool{
	"FRAME": true, "SECTION": true, "COMPONENT": true, "COMPONENT_SET": true, "INSTANCE": true,
}

// extractTextNodes collects the text nodes below node. frames are the names
// of the containers node sits in, outermost first.
func (c *FigmaConnector) extractTextNodes(node *figmaNode, frames []string, blocks *[]*model.Block) {
	if node.Type == "TEXT" && node.Characters != "" {
		b := model.NewBlock(node.ID, node.Characters)
		b.Name = node.Name
		b.Type = "text"
		if len(frames) > 0 {
			b.Properties[FigmaFrameProperty] = strings.Join(frames, "/")
		}

		if node.BoundingBox != nil {
			b.DisplayHint = &model.DisplayHint{
				Context:     fmt.Sprintf("Figma frame at (%.0f, %.0f)", node.BoundingBox.X, node.BoundingBox.Y),
				MaxLength:   int(node.BoundingBox.Width / 6), // rough char estimate
				ContentType: "text",
			}
		}

		*blocks = append(*blocks, b)
	}

	if figmaContainers[node.Type] {
		frames = append(slices.Clip(frames), node.Name)
	}
	for i := range node.Children {
		c.extractTextNodes(&node.Children[i], frames, blocks)
	}
}
