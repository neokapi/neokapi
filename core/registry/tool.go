package registry

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/schema"
	"github.com/neokapi/neokapi/core/tool"
)

// ToolFactory creates a new Tool instance with default configuration.
type ToolFactory func() tool.Tool

// ToolConfigFactory creates a Tool from a config map and target language.
// Used for project flows where step config overrides tool defaults.
type ToolConfigFactory func(config map[string]any, targetLang string) (tool.Tool, error)

// ConfigPreprocessor transforms a tool's config map before it is passed to
// the tool's ConfigFactory. Used by CLI/desktop to inject credentials or
// resolve references before tool creation. The toolName identifies the tool
// being created; requires lists its runtime requirements (e.g. "credentials").
type ConfigPreprocessor func(toolName string, requires []string, config map[string]any) (map[string]any, error)

// ToolInfo holds metadata about a registered tool.
type ToolInfo struct {
	Name        ToolID `json:"name"`
	DisplayName string `json:"display_name,omitempty"`
	// Description is markdown (inline emphasis/code/links). UIs render it
	// through the shared Markdown primitive, see
	// web/docs/contribute/implementation/repo/markdown-in-ui.md.
	Description string   `json:"description,omitempty"`
	Category    string   `json:"category,omitempty"`
	Source      string   `json:"source,omitempty"` // "built-in", plugin name
	HasSchema   bool     `json:"hasSchema"`
	Tags        []string `json:"tags,omitempty"`     // freeform labels: "ai-powered","regex","batch"
	Requires    []string `json:"requires,omitempty"` // runtime requirements: "target-language","credentials","memory","terms"

	// IO contract fields (Framework AD-006): port Consumes/Produces (IOPort).
	Cardinality   schema.LocaleCardinality `json:"cardinality,omitempty"`
	DefaultLocale model.LocaleID           `json:"default_locale,omitempty"`
	Consumes      []schema.IOPort          `json:"consumes,omitempty"`
	Produces      []schema.IOPort          `json:"produces,omitempty"`
	SideEffects   []schema.SideEffect      `json:"side_effects,omitempty"`

	// IsSourceTransform reports whether the tool can rewrite source
	// (tool.CapTransform), a transformer in AD-006 terms; the placement pass
	// validates where such a tool sits among the ordered steps. Derived from
	// the tool's handler at registration.
	IsSourceTransform bool `json:"is_source_transform,omitempty"`

	// Recoverable marks a transformer that vaults originals for later restore
	// (redaction); the placement pass holds it to the remote-egress rule.
	Recoverable bool `json:"recoverable,omitempty"`

	// WithholdsNothing marks a recoverable transformer whose config gives it
	// nothing to look for: a redact step with neither rules nor entity
	// detection. Only a contract resolved for a config sets it, and the
	// redaction coverage check counts such a step as absent.
	WithholdsNothing bool `json:"-"`

	// CLI metadata
	WritesOutput          bool     `json:"writes_output,omitempty"`
	DefaultParallelBlocks int      `json:"default_parallel_blocks,omitempty"`
	Aliases               []string `json:"aliases,omitempty"`

	// Internal withholds the tool from the CLI/MCP surface even though it has a
	// schema and a config factory, see schema.ToolMeta.Internal. It says
	// nothing about configurability: an internal tool's step config is applied
	// like any other tool's.
	Internal bool `json:"internal,omitempty"`

	// Bridge step metadata (only for Okapi bridge step tools).
	StepMeta *schema.StepMeta `json:"step_meta,omitempty"`

	// Group is set when this tool is a ToolGroup, a tool whose behaviour is
	// provided by one of several self-describing members selected by a
	// discriminator field. Flat consumers (CLI flags, docs, MCP) read the
	// composed Schema as before; group-aware consumers (the config UI) use this
	// to render master-detail (pick a member, configure only that member).
	Group *ToolGroupInfo `json:"group,omitempty"`
}

// ToolGroupInfo describes a tool group's members for group-aware consumers.
type ToolGroupInfo struct {
	// Discriminator is the config key that selects the active member.
	Discriminator string `json:"discriminator"`
	// Default is the member selected when the discriminator is unset.
	Default string `json:"default,omitempty"`
	// Members are the selectable backends, in selector order.
	Members []ToolGroupMemberInfo `json:"members"`
}

// ToolGroupMemberInfo is one member in a ToolGroupInfo.
type ToolGroupMemberInfo struct {
	Name        string `json:"name"`
	Label       string `json:"label,omitempty"`
	Description string `json:"description,omitempty"`
	HasSchema   bool   `json:"hasSchema"`
}

// probeTool default-constructs a tool from factory and reports whether it is
// source-transform-capable (tool.CapTransform). It is the DRY source of
// truth, capability comes from the tool's handler, not a hand-maintained flag.
// It also enforces the exactly-one-capability-handler contract at registration:
// a tool whose default construction sets more than one typed handler panics
// here (init-time programmer error, matching the registry's other invariants)
// instead of silently losing a handler to precedence dispatch.
// Guarded: a factory that panics on default construction yields false.
func probeTool(name ToolID, factory ToolFactory) bool {
	t := safeConstruct(factory)
	if t == nil {
		return false
	}
	if v, ok := t.(interface{ ValidateHandlers() error }); ok {
		if err := v.ValidateHandlers(); err != nil {
			panic(fmt.Sprintf("registry: register tool %q: %v", name, err))
		}
	}
	if c, ok := t.(tool.Capable); ok {
		return c.Capability() == tool.CapTransform
	}
	return false
}

// safeConstruct invokes factory, converting a construction panic into a nil
// tool so registration-time probes degrade gracefully.
func safeConstruct(factory ToolFactory) (t tool.Tool) {
	if factory == nil {
		return nil
	}
	defer func() { _ = recover() }()
	return factory()
}

// copyToolMeta copies all ToolMeta fields into a ToolInfo.
func copyToolMeta(info *ToolInfo, m *schema.ToolMeta) {
	info.Category = m.Category
	info.Tags = m.Tags
	info.Requires = m.Requires
	info.Cardinality = m.Cardinality
	info.DefaultLocale = m.DefaultLocale
	info.Consumes = m.Consumes
	info.Produces = m.Produces
	info.SideEffects = m.SideEffects
	info.Recoverable = m.Recoverable
	info.WritesOutput = m.WritesOutput
	info.DefaultParallelBlocks = m.DefaultParallelBlocks
	info.Aliases = m.Aliases
	info.Internal = m.Internal
}

// ToolRegistration bundles a factory with optional schema and metadata.
type ToolRegistration struct {
	Factory       ToolFactory
	ConfigFactory ToolConfigFactory // optional: creates tool from step config

	// DefersCredentials marks a tool that may be built without its
	// credentials. A step can have no units for the provider (a translate
	// step after recycle filled every target), and such a step must not need
	// a key. When the preprocessor's credential resolution fails, the factory
	// still runs, with the failure under DeferredCredentialErrorKey; the tool
	// returns it on its first provider call.
	DefersCredentials bool
	Schema            *schema.ComponentSchema
	Info              ToolInfo
	// ContractResolver, when set, refines the static IO contract (Consumes/
	// Produces/Requires) for a specific node config, e.g. a port that is
	// required only when an option is enabled (redact's entity overlay when
	// entity detection is on). It must not mutate base in place; return a copy
	// with the adjusted fields. nil means the static contract always applies.
	ContractResolver func(config map[string]any, base ToolInfo) ToolInfo

	// MemberSchemas holds each group member's own parameter schema, keyed by
	// member name, for tools registered via RegisterGroup. Empty for ordinary
	// tools. The composed (flat) schema lives in Schema; these are the per-member
	// schemas the UI renders master-detail.
	MemberSchemas map[string]*schema.ComponentSchema

	// GroupDef retains the source definition for tools registered via
	// RegisterGroup, so AddGroupMember can append a member and recompose. nil for
	// ordinary tools.
	GroupDef *ToolGroupDef
}

// ToolRegistry manages tool registrations. It invokes factories, contract
// resolvers and configuration preprocessors outside the registry lock.
type ToolRegistry struct {
	mu           sync.RWMutex
	tools        map[ToolID]*ToolRegistration
	preprocessor ConfigPreprocessor // optional: runs before ConfigFactory
}

// NewToolRegistry creates a new ToolRegistry.
func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{tools: make(map[ToolID]*ToolRegistration)}
}

// Register registers a Tool factory (backward compatible).
func (r *ToolRegistry) Register(name ToolID, factory ToolFactory) {
	r.RegisterWithSchema(name, factory, nil)
}

// RegisterWithSchema registers a tool factory and its optional parameter schema.
func (r *ToolRegistry) RegisterWithSchema(name ToolID, factory ToolFactory, s *schema.ComponentSchema) {
	info := toolInfoFromSchema(name, s, SourceBuiltIn)
	info.IsSourceTransform = probeTool(name, factory)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools[name] = &ToolRegistration{Factory: factory, Schema: s, Info: info}
}

// RegisterMetadata records the schema of a tool that runs through a plugin.
func (r *ToolRegistry) RegisterMetadata(name ToolID, s *schema.ComponentSchema, source string) {
	info := toolInfoFromSchema(name, s, source)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools[name] = &ToolRegistration{Schema: s, Info: info}
}

func toolInfoFromSchema(name ToolID, s *schema.ComponentSchema, source string) ToolInfo {
	info := ToolInfo{Name: name, Source: source, HasSchema: s != nil}
	if s != nil {
		info.DisplayName = s.Title
		info.Description = s.Description
		if s.ToolMeta != nil {
			copyToolMeta(&info, s.ToolMeta)
		}
		info.StepMeta = s.StepMeta
	}
	return info
}

// SetConfigFactory registers a config-based factory for an already-registered tool.
// This is used by CLI/desktop to attach NewToolFromConfig functions to tools
// that were registered via RegisterAll with zero-arg factories.
func (r *ToolRegistry) SetConfigFactory(name ToolID, factory ToolConfigFactory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if reg, ok := r.tools[name]; ok {
		reg.ConfigFactory = factory
	}
}

// DeferredCredentialErrorKey is where NewToolWithConfig puts a credential
// failure for a tool that DefersCredentials. The value is an error.
const DeferredCredentialErrorKey = "__deferred_credential_error"

// SetDefersCredentials marks a registered tool as one built without its
// credentials when they do not resolve (ToolRegistration.DefersCredentials).
func (r *ToolRegistry) SetDefersCredentials(name ToolID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if reg, ok := r.tools[name]; ok {
		reg.DefersCredentials = true
	}
}

// DefersCredentials reports whether a tool is built without its credentials
// when they do not resolve, and asks for them only on a provider call.
func (r *ToolRegistry) DefersCredentials(name ToolID) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	reg, ok := r.tools[name]
	return ok && reg.DefersCredentials
}

// HasConfigFactory reports whether a tool can be built from a step's config
// map. Without one, ToolRegistry.NewToolWithConfig falls back to the zero-arg
// factory and throws the step's `config:` block away without a word, so this is
// the difference between a configurable tool and one whose configuration is
// silently ignored (#1476). Exported so the registration invariants can be
// asserted over the populated registry, the field itself is package-private.
func (r *ToolRegistry) HasConfigFactory(name ToolID) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	reg, ok := r.tools[name]
	return ok && reg.ConfigFactory != nil
}

// SetContractResolver registers a contract resolver for an already-registered
// tool (see ToolRegistration.ContractResolver). The resolver refines the tool's
// IO contract from a node's config, used by data-flow validation so a port that
// is required only under certain options (e.g. redact's entity overlay when
// entity detection is enabled) is enforced exactly when it applies.
func (r *ToolRegistry) SetContractResolver(name ToolID, fn func(config map[string]any, base ToolInfo) ToolInfo) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if reg, ok := r.tools[name]; ok {
		reg.ContractResolver = fn
	}
}

// lookup captures the registration and preprocessor together. A callback may
// update the registry while a tool is being built.
func (r *ToolRegistry) lookup(name ToolID) (ToolRegistration, ConfigPreprocessor, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	reg, ok := r.tools[name]
	if !ok {
		return ToolRegistration{}, nil, false
	}
	return *reg, r.preprocessor, true
}

// ResolveToolInfo returns the tool's metadata with its IO contract refined for
// the given node config via the registered ContractResolver. Without a resolver
// it equals ToolInfo. Returns nil if the tool is unknown.
func (r *ToolRegistry) ResolveToolInfo(name ToolID, config map[string]any) *ToolInfo {
	reg, _, ok := r.lookup(name)
	if !ok {
		return nil
	}
	info := reg.Info
	if reg.ContractResolver != nil {
		info = reg.ContractResolver(config, info)
	}
	return &info
}

// SetConfigPreprocessor registers a function that transforms tool config maps
// before they are passed to the tool's ConfigFactory. This enables credential
// resolution, environment variable expansion, and similar config enrichment
// without tools needing to know about these concerns.
func (r *ToolRegistry) SetConfigPreprocessor(fn ConfigPreprocessor) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.preprocessor = fn
}

// NewTool creates a new Tool instance for the given name with default config.
func (r *ToolRegistry) NewTool(name ToolID) (tool.Tool, error) {
	reg, _, ok := r.lookup(name)
	if !ok {
		return nil, UnknownToolError(name)
	}
	if reg.Factory == nil {
		return nil, fmt.Errorf("tool %s is a plugin tool and cannot be instantiated locally", name)
	}
	t := reg.Factory()
	if t == nil {
		return nil, fmt.Errorf("tool %s could not be instantiated", name)
	}
	return t, nil
}

// ToolInfo returns the metadata for a named tool, or nil if not found.
func (r *ToolRegistry) ToolInfo(name ToolID) *ToolInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	reg, ok := r.tools[name]
	if !ok {
		return nil
	}
	info := reg.Info
	return &info
}

// NewToolWithConfig creates a Tool from a step config map and target language.
// If a ConfigPreprocessor is set, it runs first to enrich the config (e.g.
// credential resolution). Falls back to the zero-arg Factory if no
// ConfigFactory is registered.
func (r *ToolRegistry) NewToolWithConfig(name ToolID, config map[string]any, targetLang string) (tool.Tool, error) {
	reg, preprocess, ok := r.lookup(name)
	if !ok {
		return nil, UnknownToolError(name)
	}

	// A camelCase spelling of one of the tool's snake_case config keys is
	// refused with the key to write, at any depth the schema describes.
	if reg.Schema != nil {
		if err := schema.RenamedKeyError(reg.Schema.Properties, config, fmt.Sprintf("tool %s config", name)); err != nil {
			return nil, err
		}
	}

	// Run preprocessor if set (e.g. credential resolution). The requirements
	// are config-resolved: a tool whose contract drops a requirement under a
	// given config (entity-extract with engine "ner" needs no credentials)
	// must not have the preprocessor demand it anyway.
	if preprocess != nil && reg.ConfigFactory != nil {
		requires := reg.Info.Requires
		if reg.ContractResolver != nil {
			requires = reg.ContractResolver(config, reg.Info).Requires
		}
		resolved, err := preprocess(string(name), requires, config)
		switch {
		case err == nil:
			config = resolved
		case reg.DefersCredentials:
			deferred := make(map[string]any, len(config)+1)
			maps.Copy(deferred, config)
			deferred[DeferredCredentialErrorKey] = fmt.Errorf("tool %s config: %w", name, err)
			config = deferred
		default:
			return nil, fmt.Errorf("tool %s config: %w", name, err)
		}
	}

	if reg.ConfigFactory != nil {
		t, err := reg.ConfigFactory(config, targetLang)
		if err != nil {
			return nil, err
		}
		// Config-built tools bypass the registration-time probe, so enforce
		// the exactly-one-capability-handler contract here (natural error
		// path); Process would reject the tool anyway, but this fails at
		// construction with the tool's name attached.
		if v, ok := t.(interface{ ValidateHandlers() error }); ok {
			if err := v.ValidateHandlers(); err != nil {
				return nil, fmt.Errorf("tool %s: %w", name, err)
			}
		}
		return t, nil
	}
	if reg.Factory != nil {
		return reg.Factory(), nil
	}
	return nil, fmt.Errorf("tool %s has no factory", name)
}

// Schema returns the schema for a tool, or nil if none is registered.
func (r *ToolRegistry) Schema(name ToolID) *schema.ComponentSchema {
	r.mu.RLock()
	defer r.mu.RUnlock()
	reg, ok := r.tools[name]
	if !ok {
		return nil
	}
	return reg.Schema
}

// Names returns the names of all registered tools.
func (r *ToolRegistry) Names() []ToolID {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]ToolID, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	return names
}

// Has returns true if a tool is registered for the given name.
func (r *ToolRegistry) Has(name ToolID) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.tools[name]
	return ok
}

// ListWithSchemas returns info about all registered tools, including schema status.
func (r *ToolRegistry) ListWithSchemas() []ToolInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	infos := make([]ToolInfo, 0, len(r.tools))
	for _, reg := range r.tools {
		infos = append(infos, reg.Info)
	}
	return infos
}

// CLIToolEntry holds the information needed to generate a CLI command for a tool.
type CLIToolEntry struct {
	Info   ToolInfo
	Schema *schema.ComponentSchema
}

// CLITools returns tools that should be exposed as CLI commands.
// A tool is CLI-visible if it has a schema and a ConfigFactory (built-in tools
// with NewToolFromConfig) or is a plugin tool with a Factory and schema, and is
// not declared Internal.
//
// Internal is declared in a tool's ToolMeta and never inferred from a
// missing ConfigFactory, which would leave a tool unreachable with its step
// config discarded (#1476).
//
// The entries are in tool-name order, so every listing built from them is the
// same on every run.
func (r *ToolRegistry) CLITools() []CLIToolEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	entries := make([]CLIToolEntry, 0, len(r.tools))
	for _, reg := range r.tools {
		if reg.Schema == nil {
			continue
		}
		if reg.Info.Internal {
			continue
		}
		// Built-in tools need ConfigFactory to be CLI-visible.
		// Plugin tools (bridge step tools) have Factory from RegisterWithSchema.
		if reg.ConfigFactory == nil && reg.Info.Source == SourceBuiltIn {
			continue
		}
		if reg.ConfigFactory == nil && reg.Factory == nil {
			continue
		}
		entries = append(entries, CLIToolEntry{
			Info:   reg.Info,
			Schema: reg.Schema,
		})
	}
	slices.SortFunc(entries, func(x, y CLIToolEntry) int { return strings.Compare(string(x.Info.Name), string(y.Info.Name)) })
	return entries
}
