package project

import (
	"context"
	"fmt"
	"path/filepath"

	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/host/venue/schema"
	"gopkg.in/yaml.v3"
)

// ─── Type aliases & re-exports for backward compatibility ─────────────
//
// The schema types and decoders live in host/venue/schema, which is
// the package the framework's project loader consults at validation time.
// We alias them back here so existing call sites in bowrain CLI commands,
// MCP tools, and the source connector keep compiling without churn.

// ServerSpec captures the optional bowrain-server connection details.
type ServerSpec = schema.ServerSpec

// AutomationSpec defines a single local automation rule.
type AutomationSpec = schema.AutomationSpec

// ActionConfig describes a single action in an automation rule.
type ActionConfig = schema.ActionConfig

// AssetsSpec controls project-wide media asset sync behavior.
type AssetsSpec = schema.AssetsSpec

// VoiceSpec holds voice profile bindings for a project.
type VoiceSpec = schema.VoiceSpec

// VoiceEntry is a per-scope voice binding.
type VoiceEntry = schema.VoiceEntry

// ProjectURLInfo holds the parts extracted from a compound project URL.
type ProjectURLInfo = schema.ProjectURLInfo

// Automation trigger names: the lifecycle points at which a local automation
// fires.
const (
	HookPrePush  = schema.HookPrePush
	HookPostPush = schema.HookPostPush
	HookPrePull  = schema.HookPrePull
	HookPostPull = schema.HookPostPull
)

// Automation action types.
const (
	ActionRunFlow = schema.ActionRunFlow
	ActionPull    = schema.ActionPull
	ActionPush    = schema.ActionPush
)

// Stream constants.
const (
	StreamAuto = schema.StreamAuto
	StreamMain = schema.StreamMain
)

// ParseProjectURL parses a compound project URL into its parts.
func ParseProjectURL(rawURL string) ProjectURLInfo { return schema.ParseProjectURL(rawURL) }

// FormatProjectURL constructs a compound project URL from its parts.
func FormatProjectURL(serverURL, workspace, projectID string) string {
	return schema.FormatProjectURL(serverURL, workspace, projectID)
}

// ─── Recipe ───────────────────────────────────────────────────────────

// Recipe is the bowrain view of a kapi project recipe.
//
// It embeds the framework's KapiProject so consumers can read framework
// fields directly (recipe.Defaults, recipe.Content, recipe.Plugins, ...)
// and adds bowrain-specific extension fields (Server, Automations, Assets,
// BrandVoice) at the same YAML top level.
//
// On disk, a Recipe is just a *.kapi file with extra top-level keys. The
// framework loader (coreproj.Load) sees those keys as unknowns and
// captures them in KapiProject.Extras; the bowrain loader (LoadRecipe)
// decodes them into typed fields on Recipe. This keeps the framework
// completely free of bowrain-specific knowledge while allowing both
// loaders to round-trip the same file.
type Recipe struct {
	coreproj.KapiProject `yaml:",inline"`

	Server      *ServerSpec      `yaml:"server,omitempty" json:"server,omitempty"`
	Automations []AutomationSpec `yaml:"automations,omitempty" json:"automations,omitempty"`
	Assets      *AssetsSpec      `yaml:"assets,omitempty" json:"assets,omitempty"`
	BrandVoice  *VoiceSpec       `yaml:"brand_voice,omitempty" json:"brand_voice,omitempty"`
}

// LoadRecipe reads a *.kapi file and decodes both framework and bowrain
// fields into a *Recipe. The recipe is read through its directory
// (coreproj.LoadDocument), so a link that leads out of the directory is
// refused, and its save is guarded as a loaded project's is: it writes only
// while the file still holds what this read.
func LoadRecipe(path string) (*Recipe, error) {
	var r Recipe
	data, err := coreproj.LoadDocument(path, &r)
	if err != nil {
		return nil, fmt.Errorf("load kapi.yaml: %w", err)
	}
	if err := coreproj.CheckRetiredKeys(path, data); err != nil {
		return nil, err
	}
	if err := checkRecipe(data, &r); err != nil {
		return nil, fmt.Errorf("invalid kapi.yaml: %w", err)
	}
	if err := r.LoadContextFilesAt(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("invalid context file: %w", err)
	}
	return &r, nil
}

// ParseRecipe decodes a recipe from data, such as the recipe at an earlier
// git commit, and checks it as LoadRecipe does, except that a key the framework
// has since retired is passed over: a commit made before the key was renamed
// still says what the recipe governed then. It is read from no file, so a save
// of it is refused.
func ParseRecipe(data []byte) (*Recipe, error) {
	var r Recipe
	if err := yaml.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("parse kapi.yaml: %w", coreproj.RecipeYAMLError(err))
	}
	if err := checkRecipe(data, &r); err != nil {
		return nil, fmt.Errorf("invalid kapi.yaml: %w", err)
	}
	return &r, nil
}

// EditRecipe reads the recipe at path, applies edit to it, checks the result
// as LoadRecipe checks a recipe, and writes it back, all under the lock every
// write of the file takes, so nothing changes the file between the read and
// the write (coreproj.EditDocument). It returns the recipe as written. A file
// that cannot be read, an edit that returns an error and a result that fails
// the checks write nothing.
func EditRecipe(ctx context.Context, path string, edit func(*Recipe) error) (*Recipe, error) {
	var r Recipe
	err := coreproj.EditDocument(ctx, path, coreproj.LoadOptions{}, &r, func(data []byte) error {
		if err := coreproj.CheckRetiredKeys(path, data); err != nil {
			return err
		}
		if err := edit(&r); err != nil {
			return err
		}
		if r.Version == "" {
			r.Version = coreproj.CurrentVersion
		}
		if err := checkRecipe(data, &r); err != nil {
			return fmt.Errorf("invalid kapi.yaml: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("edit kapi.yaml: %w", err)
	}
	return &r, nil
}

// checkRecipe checks r, decoded from data, as a recipe load checks it.
func checkRecipe(data []byte, r *Recipe) error {
	// Recipe embeds KapiProject inline, so a top-level key no field matches is
	// dropped rather than routed to Extras, and the registered decoder for a
	// retired key never runs. Refuse it here.
	if err := schema.CheckRetiredProjectKeys(data); err != nil {
		return err
	}
	return r.Validate()
}

// SaveRecipe writes the recipe to path, encoding both framework and
// bowrain fields, through the save every recipe write goes through
// (coreproj.SaveDocument). It writes under the file's lock, and only while
// the file still holds what LoadRecipe read; a recipe not read from path is
// written only where no file is. The file's comments and key order are kept,
// and the bytes are staged under a fresh name beside it and renamed into
// place. A recipe that is a link out of its directory is refused.
func SaveRecipe(path string, r *Recipe) error {
	return SaveRecipeContext(context.Background(), path, r)
}

// SaveRecipeContext is SaveRecipe, waiting for the file's lock only until ctx
// is done.
func SaveRecipeContext(ctx context.Context, path string, r *Recipe) error {
	if r.Version == "" {
		r.Version = coreproj.CurrentVersion
	}
	if err := coreproj.SaveDocument(ctx, path, r); err != nil {
		return fmt.Errorf("write kapi.yaml: %w", err)
	}
	return nil
}

// Save persists this recipe back to its source path. The caller is
// responsible for tracking the path; use SaveRecipe directly if you have
// the path already.
func (r *Recipe) Save(path string) error {
	return SaveRecipe(path, r)
}

// Validate runs the framework's KapiProject validation, then fans out to
// each typed bowrain extension block so callers that mutate a Recipe
// in-memory (where the schema decoders never see the YAML) still get the
// block-level checks. The fan-out is hand-coded; the drift-guard tests in
// recipe_extensions_test.go pin it to the extension set registered by
// host/venue/schema (see core/project.RegisteredExtensions), so a new
// schema block cannot be silently missed here.
func (r *Recipe) Validate() error {
	if err := r.KapiProject.Validate(); err != nil {
		return err
	}
	if err := r.Server.Validate(); err != nil {
		return fmt.Errorf("%s.%w", schema.VenueKey, err)
	}
	for i, auto := range r.Automations {
		if err := auto.Validate(); err != nil {
			if auto.Name != "" {
				return fmt.Errorf("automations[%d] (%q): %w", i, auto.Name, err)
			}
			return fmt.Errorf("automations[%d]: %w", i, err)
		}
	}
	if err := r.Assets.Validate(); err != nil {
		return fmt.Errorf("assets: %w", err)
	}
	if err := r.BrandVoice.Validate(); err != nil {
		return fmt.Errorf("brand_voice: %w", err)
	}
	return nil
}

// HasServer reports whether the recipe declares a bowrain-server
// connection.
func (r *Recipe) HasServer() bool {
	return r.Server != nil && r.Server.URL != ""
}

// AssetRules are what the recipe says about the media of one content item.
type AssetRules struct {
	off  bool
	spec *AssetsSpec
	max  int64
}

// AssetRulesFor reads the rules for a content item: `assets: false` and
// `asset_max_size` of the item, over the `assets:` block of the project. The item can
// only keep out more. A nil item has the rules of the project.
func (r *Recipe) AssetRulesFor(item *coreproj.ContentItem) (AssetRules, error) {
	rules := AssetRules{off: !r.AssetsEnabled(), spec: r.Assets}
	limits := []string{}
	if r.Assets != nil {
		limits = append(limits, r.Assets.MaxSize)
	}
	if item != nil {
		var view ContentItemView
		decodeBoolPtrExtra(item.Extras, "assets", &view.Assets)
		decodeStringExtra(item.Extras, "asset_max_size", &view.AssetMaxSize)
		rules.off = rules.off || view.Assets != nil && !*view.Assets
		limits = append(limits, view.AssetMaxSize)
	}
	for _, limit := range limits {
		if limit == "" {
			continue
		}
		size, err := schema.ParseAssetSize(limit)
		if err != nil {
			return AssetRules{}, fmt.Errorf("the size limit for assets in kapi.yaml: %w", err)
		}
		if rules.max == 0 || size < rules.max {
			rules.max = size
		}
	}
	return rules, nil
}

// Exclude reports whether a medium stays out, by any of its names (AssetsSpec.Excludes).
func (a AssetRules) Exclude(names ...string) bool { return a.off || a.spec.Excludes(names...) }

// TooLarge reports whether a medium of size bytes is over the limit.
func (a AssetRules) TooLarge(size int64) bool { return a.max > 0 && size > a.max }

// AssetsEnabled reports whether asset sync is enabled. Defaults to true
// when no Assets block is declared.
func (r *Recipe) AssetsEnabled() bool {
	return r.Assets.IsEnabled()
}

// DefaultCollection returns the recipe-level default server-side
// collection routing, decoded from defaults.collection (a bowrain
// extension stored under Defaults.Extras).
func (r *Recipe) DefaultCollection() string {
	if r.Defaults.Extras == nil {
		return ""
	}
	node, ok := r.Defaults.Extras["collection"]
	if !ok {
		return ""
	}
	var s string
	_ = node.Decode(&s)
	return s
}

// SetDefaultCollection writes the project-level default collection.
// Empty string clears the field.
func (r *Recipe) SetDefaultCollection(name string) error {
	if name == "" {
		delete(r.Defaults.Extras, "collection")
		return nil
	}
	if r.Defaults.Extras == nil {
		r.Defaults.Extras = map[string]yaml.Node{}
	}
	var node yaml.Node
	if err := node.Encode(name); err != nil {
		return err
	}
	r.Defaults.Extras["collection"] = node
	return nil
}

// ContentItemView pairs a framework ContentItem with bowrain-specific
// per-item extension fields decoded from the item's Extras map. Base is the
// embedded framework field; bowrain does not extend it.
type ContentItemView struct {
	coreproj.ContentItem

	Collection   string
	Assets       *bool
	AssetMaxSize string
}

// IteratedItem is the bowrain-aware variant of coreproj.IteratedItem,
// pairing the parent collection with a ContentItemView that carries the
// per-item bowrain extensions.
type IteratedItem struct {
	Collection *coreproj.Collection
	Item       ContentItemView
}

// IterateContent walks all content collections in the recipe and yields
// each item with its decoded bowrain-specific per-item fields.
func (r *Recipe) IterateContent() []IteratedItem {
	base := r.KapiProject.IterateContent()
	out := make([]IteratedItem, 0, len(base))
	for _, it := range base {
		view := ContentItemView{ContentItem: it.Item}
		decodeStringExtra(it.Item.Extras, "collection", &view.Collection)
		decodeBoolPtrExtra(it.Item.Extras, "assets", &view.Assets)
		decodeStringExtra(it.Item.Extras, "asset_max_size", &view.AssetMaxSize)
		out = append(out, IteratedItem{Collection: it.Collection, Item: view})
	}
	return out
}

// ResolvedCollection returns the routing collection for this item,
// falling back to the parent named collection and then to the recipe's
// DefaultCollection.
func (item *ContentItemView) ResolvedCollection(coll *coreproj.Collection, recipe *Recipe) string {
	if item.Collection != "" {
		return item.Collection
	}
	if coll != nil && coll.Name != "" && len(coll.Content) > 0 {
		return coll.Name
	}
	return recipe.DefaultCollection()
}

// AddContentItem appends a bare-entry collection to the recipe, applying any
// non-empty bowrain per-item fields via the entry's Extras map. Base is a
// framework field, so it is set directly. Used by `bowrain add`.
func (r *Recipe) AddContentItem(path string, format *coreproj.FormatSpec, target string, view ContentItemView) {
	entry := coreproj.Collection{
		Path:   path,
		Format: format,
		Target: target,
		Base:   view.Base,
	}
	if view.Collection != "" {
		setEntryExtra(&entry, "collection", view.Collection)
	}
	if view.Assets != nil {
		setEntryExtra(&entry, "assets", *view.Assets)
	}
	if view.AssetMaxSize != "" {
		setEntryExtra(&entry, "asset_max_size", view.AssetMaxSize)
	}
	r.Collections = append(r.Collections, entry)
}

// ─── extras helpers ─────────────────────────────────────────────────

func decodeStringExtra(extras map[string]yaml.Node, key string, target *string) {
	if extras == nil {
		return
	}
	if node, ok := extras[key]; ok {
		_ = node.Decode(target)
	}
}

func decodeBoolPtrExtra(extras map[string]yaml.Node, key string, target **bool) {
	if extras == nil {
		return
	}
	node, ok := extras[key]
	if !ok {
		return
	}
	var v bool
	if err := node.Decode(&v); err == nil {
		*target = &v
	}
}

func setEntryExtra(entry *coreproj.Collection, key string, value any) {
	if entry.Extras == nil {
		entry.Extras = map[string]yaml.Node{}
	}
	var node yaml.Node
	if err := node.Encode(value); err == nil {
		entry.Extras[key] = node
	}
}

// CollectionPreview decodes a named collection's `preview:` block, where its
// strings can be read in place. Nil when the collection declares none, which is
// how a reviewer decides to offer document reading only.
//
// A malformed block reads as none rather than failing here: the recipe loader
// already refused it at validation time through the registered extension, so
// reaching this with something undecodable means the caller is looking at a
// recipe nobody validated, and a preview is not the thing to fail them on.
func CollectionPreview(coll *coreproj.Collection) *schema.PreviewSpec {
	if coll == nil || coll.Extras == nil {
		return nil
	}
	node, ok := coll.Extras["preview"]
	if !ok {
		return nil
	}
	var spec schema.PreviewSpec
	if err := node.Decode(&spec); err != nil {
		return nil
	}
	if spec.Kind == "" || spec.URL == "" {
		return nil
	}
	return &spec
}
