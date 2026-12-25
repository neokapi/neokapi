package server

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/labstack/echo/v5"

	"github.com/neokapi/neokapi/bowrain/billing"
	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/bowrain/credentials"
	"github.com/neokapi/neokapi/bowrain/jobs"
	sqlmemory "github.com/neokapi/neokapi/bowrain/memory"
	"github.com/neokapi/neokapi/bowrain/resilience/aiguard"
	"github.com/neokapi/neokapi/bowrain/storage"
	bstore "github.com/neokapi/neokapi/bowrain/store"
	"github.com/neokapi/neokapi/bowrain/storekey"
	sqlterms "github.com/neokapi/neokapi/bowrain/terms"
	"github.com/neokapi/neokapi/bowrain/termscope"
	"github.com/neokapi/neokapi/core/ai/tools"
	"github.com/neokapi/neokapi/core/edit"
	"github.com/neokapi/neokapi/core/editor"
	"github.com/neokapi/neokapi/core/id"
	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
	"github.com/neokapi/neokapi/core/passage"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	coreproj "github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/registry"
	"github.com/neokapi/neokapi/core/tool"
	libtools "github.com/neokapi/neokapi/core/tools"
	"github.com/neokapi/neokapi/core/venue"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/memory/leverage"
	aiprovider "github.com/neokapi/neokapi/providers/ai"
	"github.com/neokapi/neokapi/terms"
)

var (
	errNoPgDB = errors.New("PostgreSQL database not configured")
)

// ---------------------------------------------------------------------------
// Workspace content memory / terms management (persistent, PostgreSQL-backed)
// ---------------------------------------------------------------------------

// workspaceMemoryTerms holds one workspace's content memory and terms stores.
//
// Both are opened lazily, on the first request that needs them, and the entry
// then caches them for the process's lifetime. mu guards that opening: it is
// held across the nil check and the assignment. So two concurrent requests for
// the same workspace open one store between them, rather than each opening its
// own and racing to publish it.
//
// The lock is per entry rather than the map's own lock, because opening a
// PostgreSQL-backed store runs migrations. Holding workspaceStores.mu for that
// would stall every other workspace's lookup behind one workspace's first use.
type workspaceMemoryTerms struct {
	mu     sync.Mutex
	memory memory.Store
	terms  sqlterms.Store
}

// workspaceStores manages per-workspace content memory and terms stores.
//
// memoryOf and termsOf open a workspace's stores by its id; getMemory, getTerms
// and getProjectTerms take its address and look the id up on every call, so an
// address that changed on another server reaches the same stores here.
type workspaceStores struct {
	// mu guards stores, the key → entry map, and keys. It is released before
	// the entry itself is filled; see workspaceMemoryTerms.
	mu     sync.RWMutex
	stores map[storekey.Key]*workspaceMemoryTerms
	keys   map[string]storekey.Key // by workspace id; the key of an id never changes
	pgDB   *storage.PgDB           // PostgreSQL database (required in production)

	// workspaceAt returns the id of the workspace at an address (slug). It is
	// installed during setup. A set of stores without it takes the address as
	// the id.
	workspaceAt func(ctx context.Context, slug string) (string, error)

	// memoryFactory and termsFactory are optional factory functions for
	// creating content memory / terms stores without the pgDB path. Used by
	// tests to inject stores. They are installed during setup, before the
	// server serves, and never written afterwards.
	memoryFactory func(key storekey.Key) memory.Store
	termsFactory  func() terms.Store

	// termsRecorder returns the recorder of the PostgreSQL terms store of the
	// workspace with the id, which records every write in the operation log of
	// the projects it reaches (termslog). It is installed with pgDB.
	termsRecorder func(ctx context.Context, workspaceID string) (sqlterms.Recorder, error)
}

func newWorkspaceStores() *workspaceStores {
	return &workspaceStores{
		stores: make(map[storekey.Key]*workspaceMemoryTerms),
		keys:   make(map[string]storekey.Key),
	}
}

// StoredName implements storekey.Names for stores with no database: a
// workspace's entry is held under its id.
func (ws *workspaceStores) StoredName(ctx context.Context, workspaceID string) (string, error) {
	if ws.pgDB == nil {
		return workspaceID, nil
	}
	return storekey.In(ws.pgDB).StoredName(ctx, workspaceID)
}

// keyOf returns the key of the workspace with the id, read once.
func (ws *workspaceStores) keyOf(ctx context.Context, workspaceID string) (storekey.Key, error) {
	ws.mu.RLock()
	key, ok := ws.keys[workspaceID]
	ws.mu.RUnlock()
	if ok {
		return key, nil
	}
	key, err := storekey.Of(ctx, ws, workspaceID)
	if err != nil {
		return key, err
	}
	ws.mu.Lock()
	defer ws.mu.Unlock()
	ws.keys[workspaceID] = key
	return key, nil
}

// idAt returns the id of the workspace at an address.
func (ws *workspaceStores) idAt(ctx context.Context, slug string) (string, error) {
	if ws.workspaceAt == nil {
		return slug, nil
	}
	return ws.workspaceAt(ctx, slug)
}

func (ws *workspaceStores) getOrCreate(key storekey.Key) *workspaceMemoryTerms {
	ws.mu.RLock()
	w, ok := ws.stores[key]
	ws.mu.RUnlock()
	if ok {
		return w
	}

	ws.mu.Lock()
	defer ws.mu.Unlock()
	// Another caller may have created the entry between the two locks; the
	// entry has to be unique per key or the caching below is per-caller.
	if w, ok := ws.stores[key]; ok {
		return w
	}
	w = &workspaceMemoryTerms{}
	ws.stores[key] = w
	return w
}

// getMemory is memoryOf for the workspace at an address.
func (ws *workspaceStores) getMemory(ctx context.Context, slug string) (memory.Store, error) {
	workspaceID, err := ws.idAt(ctx, slug)
	if err != nil {
		return nil, err
	}
	return ws.memoryOf(ctx, workspaceID)
}

// memoryOf returns the content memory of the workspace with the id, opened on
// first use. An empty id is the one that projects nobody has claimed share. The
// store is cached and outlives the call that opened it. The server migrated
// the schema when it started, and first use compares it with the code once
// more; ctx bounds that, and the next caller retries what the context cancels.
func (ws *workspaceStores) memoryOf(ctx context.Context, workspaceID string) (memory.Store, error) {
	key, err := ws.keyOf(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	w := ws.getOrCreate(key)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.memory != nil {
		return w.memory, nil
	}

	if ws.pgDB == nil {
		if ws.memoryFactory != nil {
			w.memory = ws.memoryFactory(key)
			return w.memory, nil
		}
		return nil, errNoPgDB
	}

	opened, err := sqlmemory.NewPostgresStoreFromDBContext(ctx, ws.pgDB, key)
	if err != nil {
		return nil, err
	}
	w.memory = opened
	return opened, nil
}

// getTerms is termsOf for the workspace at an address.
func (ws *workspaceStores) getTerms(ctx context.Context, slug string) (sqlterms.Store, error) {
	workspaceID, err := ws.idAt(ctx, slug)
	if err != nil {
		return nil, err
	}
	return ws.termsOf(ctx, workspaceID)
}

// termsOf returns the terms store of the workspace with the id, opened on first
// use, under the same contract as memoryOf.
func (ws *workspaceStores) termsOf(ctx context.Context, workspaceID string) (sqlterms.Store, error) {
	key, err := ws.keyOf(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	w := ws.getOrCreate(key)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.terms != nil {
		return w.terms, nil
	}

	if ws.pgDB == nil {
		if ws.termsFactory != nil {
			// The same write rules as the PostgreSQL store: a factory's
			// store that keeps no revisions gets them, so no test path is
			// kinder than the server.
			made := ws.termsFactory()
			if st, ok := made.(sqlterms.Store); ok {
				w.terms = st
			} else {
				w.terms = sqlterms.WithRevisions(made)
			}
			return w.terms, nil
		}
		return nil, errNoPgDB
	}

	opened, err := sqlterms.NewPostgresStoreFromDBContext(ctx, ws.pgDB, key)
	if err != nil {
		return nil, err
	}
	if ws.termsRecorder == nil {
		w.terms = opened
		return opened, nil
	}
	rec, err := ws.termsRecorder(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	w.terms = opened.WithRecorder(rec)
	return w.terms, nil
}

// workspaceAt returns the id of the workspace at an address. Work that began
// before the address changed still names the old one, which stays reserved for
// the workspace: it finds the same workspace. Projects nobody has claimed have
// an empty id.
func (s *Server) workspaceAt(ctx context.Context, slug string) (string, error) {
	if slug == unclaimedSlug {
		return "", nil
	}
	if s.AuthStore == nil {
		return slug, nil
	}
	w, err := s.AuthStore.GetWorkspaceBySlug(ctx, slug)
	if err == nil && w != nil {
		return w.ID, nil
	}
	if err != nil && !noSuch(err) {
		return "", fmt.Errorf("read the workspace at %q: %w", slug, err)
	}
	workspaceID, _, reserved, err := s.AuthStore.IsSlugReserved(ctx, slug)
	if err != nil {
		return "", err
	}
	if !reserved {
		return "", fmt.Errorf("no workspace at %q: %w", slug, storekey.ErrNoWorkspace)
	}
	return workspaceID, nil
}

// unclaimedSlug stands for the address of a project nobody has claimed.
const unclaimedSlug = "_anon"

// ---------------------------------------------------------------------------
// API response/request types
// ---------------------------------------------------------------------------

// ProjectInfoResponse is the API response for a translation project.
type ProjectInfoResponse struct {
	ID                    string            `json:"id"`
	Name                  string            `json:"name"`
	DefaultSourceLanguage string            `json:"default_source_language"`
	TargetLanguages       []string          `json:"target_languages"`
	TargetLanguageMode    string            `json:"target_language_mode"`
	DefaultStream         string            `json:"default_stream,omitempty"`
	DashboardVisibility   string            `json:"dashboard_visibility,omitempty"`
	Properties            map[string]string `json:"properties,omitempty"`
	// ConvergePolicy is what new content starts: "on-push" a run that drafts
	// it, "manual" nothing until somebody starts one.
	ConvergePolicy string `json:"converge_policy"`
	// SettingsOwner says who holds the project's target languages and its
	// converge policy (projectSettingsOwner): "recipe" or "workspace". Filled
	// on the project-detail read, empty in the list.
	SettingsOwner string `json:"settings_owner,omitempty"`
	// ContextKey is the key the project's context is recorded under, which a
	// checkout connecting to the project adopts as its recipe's id.
	ContextKey   string                `json:"context_key,omitempty"`
	Items        []ProjectItemResponse `json:"items"`
	Collections  []CollectionResponse  `json:"collections,omitempty"`
	Streams      []store.Stream        `json:"streams,omitempty"`
	ActiveStream string                `json:"active_stream,omitempty"`
	// NotTaken lists the translations an upload carried and the project kept
	// its approved translation for (store.ImportGate).
	NotTaken []store.KeptTranslation `json:"not_taken,omitempty"`
	// Type is the project-type rollup over its collections' origins plus the
	// project-level source-connector signal: "connected" (all connector-sourced,
	// read-only source), "managed" (UI-native, editable), or "hybrid" (a
	// mix). Editable is the derived project-level gate. Both are filled by
	// annotateProjectOrigin on the project-detail read; the summary list view
	// leaves them empty.
	Type     string `json:"type,omitempty"`
	Editable bool   `json:"editable"`
	// Precomputed aggregates so list consumers (dashboard cards, stats bar)
	// never need the embedded arrays: total items, total blocks, translatable
	// source words, and stream count. The workspace project list serves these
	// in its (default) summary view with Items left empty; the single-project
	// response carries them alongside the full arrays.
	ItemCount   int `json:"item_count"`
	BlockCount  int `json:"block_count"`
	WordCount   int `json:"word_count"`
	StreamCount int `json:"stream_count"`
	// Skipped lists uploaded files that were NOT imported and why (unsupported
	// extension, no reader, parse failure). Only set on the upload responses;
	// absent/empty means every file imported.
	Skipped    []SkippedFileResponse `json:"skipped,omitempty"`
	CreatedAt  string                `json:"created_at"`
	ModifiedAt string                `json:"modified_at"`
}

// SkippedFileResponse names one uploaded file that was not imported and the
// reason it was skipped.
type SkippedFileResponse struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// ProjectItemResponse describes an item within a project.
type ProjectItemResponse struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Format string `json:"format"`
	// SourcePath is the file this item's content was lifted out of, when the
	// item is a generated catalog rather than the source itself. What a list
	// SHOWS; Name stays what everything ADDRESSES. Empty for an item that is
	// its own source, which is most of them.
	SourcePath   string `json:"source_path,omitempty"`
	Type         string `json:"type"`
	CollectionID string `json:"collection_id,omitempty"`
	Size         int64  `json:"size"`
	BlockCount   int    `json:"block_count"`
	WordCount    int    `json:"word_count"`
}

// BlockInfoResponse is a serializable representation of a translatable block.
// Inline markup travels as RFC 0001 Run sequences (source_runs / targets_runs),
// the same content model the gRPC editor uses; there is no coded-text form.
//
// Targets carries, per locale, the committed target's plain text AND its
// per-locale review status (model.Edition.Status, the ladder the convergence /
// coverage engine consumes), so the editor reads status as
// block.targets[locale].status. Blocks written before per-locale status carry
// only the legacy block-global Properties["translation-status"], which readers
// use as a fallback when targets[locale].status is empty.
type BlockInfoResponse struct {
	ID string `json:"id"`
	// SourceID is the block's durable key inside its item
	// (convergence.BlockKey), the key each <kat-block> marker in the item's
	// preview carries (editor.BuildPreview). ID is the row id the store
	// mints, so a surface addressing the preview names the block by SourceID.
	// Empty for a block stored without an item.
	SourceID string `json:"source_id,omitempty"`
	// Name is the name the format reader gave this block, which for a catalog
	// format is the unit's key path: "errors.network.timeout" for JSON and
	// YAML, the entry key for properties. A reading surface shows the key
	// beside the value; without it a reviewer sees a column of strings with
	// nothing to say which unit each one is.
	Name string `json:"name,omitempty"`
	// Role is how the block reads in its document (heading, paragraph,
	// list_item, code, cell, caption, button, label, link or text), and Level
	// a heading's level, 1 to 6. A surface drawing the document in order lays
	// each block out by them.
	Role  string `json:"role,omitempty"`
	Level int    `json:"level,omitempty"`
	// Markup is "markdown" when the block's text is written in Markdown
	// (passage.MarkupOf), empty for plain text.
	Markup string `json:"markup,omitempty"`
	// Appearance is how the block looks as a whole, Looks how the parts of its
	// source look, and CellBackground the colour of its table cell, each where
	// it differs from the document's default.
	Appearance     *passage.Appearance `json:"appearance,omitempty"`
	Looks          []model.TextLook    `json:"looks,omitempty"`
	CellBackground model.Color         `json:"cell_background,omitzero"`
	// Repeats is the name of the text the block shows again
	// (model.Block.RepeatedText). In the list of a document such a block has the
	// words of that text in every language, and no status, because nobody decides
	// on them there. Others is how many cells show the text of this one again.
	// Hidden marks a block the document does not show, and Outside one that is on
	// no page of it.
	Repeats        string                     `json:"repeats,omitempty"`
	Others         int                        `json:"others,omitempty"`
	Hidden         bool                       `json:"hidden,omitempty"`
	Outside        bool                       `json:"outside,omitempty"`
	Source         string                     `json:"source"`
	SourceRuns     []model.Run                `json:"source_runs,omitempty"`
	Targets        map[string]BlockTargetInfo `json:"targets"`
	TargetsRuns    map[string][]model.Run     `json:"targets_runs,omitempty"`
	Translatable   bool                       `json:"translatable"`
	HasInlineCodes bool                       `json:"has_inline_codes"`
	Properties     map[string]string          `json:"properties"`
	Entities       []EntityInfoResponse       `json:"entities,omitempty"`
	// TargetRevisions names each served locale's target revision: the value a
	// save or a review decision sends back as base_revision.
	TargetRevisions map[string]string `json:"target_revisions,omitempty"`
	// SourceRevision is the revision of the source a translation is read
	// beside: the basis a review decision sends.
	SourceRevision string `json:"source_revision,omitempty"`
}

// BlockTargetInfo is one locale's committed target in the blocks payload:
// plain text plus the target's lifecycle status ("" | draft | translated |
// established, model.TargetStatus).
type BlockTargetInfo struct {
	Text   string `json:"text"`
	Status string `json:"status,omitempty"`
}

// EntityInfoResponse represents an entity annotation on a block.
type EntityInfoResponse struct {
	Key    string `json:"key"` // annotation key (e.g. "entity:0")
	Text   string `json:"text"`
	Type   string `json:"type"`
	Start  int    `json:"start"`
	End    int    `json:"end"`
	DNT    bool   `json:"dnt"`
	Source string `json:"source,omitempty"` // "llm", "ner", "manual"
	Locale string `json:"locale,omitempty"`
}

// TermCandidateInfoResponse represents a term candidate annotation on a block.
type TermCandidateInfoResponse struct {
	Key             string  `json:"key"` // annotation key (e.g. "term-candidate:0")
	Text            string  `json:"text"`
	Definition      string  `json:"definition"`
	Category        string  `json:"category"`
	Translatability string  `json:"translatability"`
	Confidence      float64 `json:"confidence"`
	Start           int     `json:"start"`
	End             int     `json:"end"`
	Source          string  `json:"source,omitempty"`
	Status          string  `json:"status,omitempty"`
}

// TranslateRequest holds parameters for translation operations.
type TranslateRequest struct {
	TargetLocale     string `json:"target_locale"`
	Provider         string `json:"provider,omitempty"`
	APIKey           string `json:"api_key,omitempty"`
	Model            string `json:"model,omitempty"`
	ProviderConfigID string `json:"provider_config_id,omitempty"`
	BatchSize        int    `json:"batch_size,omitempty"`
	Concurrency      int    `json:"concurrency,omitempty"`
}

// TranslationStatsResponse holds statistics about a translation operation.
type TranslationStatsResponse struct {
	TotalBlocks      int `json:"total_blocks"`
	TranslatedBlocks int `json:"translated_blocks"`
	WordCount        int `json:"word_count"`
}

// WordCountResponse holds word and character counts.
type WordCountResponse struct {
	SourceWords int            `json:"source_words"`
	SourceChars int            `json:"source_chars"`
	TargetWords map[string]int `json:"target_words"`
	TargetChars map[string]int `json:"target_chars"`
}

// MemoryMatchInfoResponse is a content-memory match result.
type MemoryMatchInfoResponse struct {
	Source string `json:"source"`
	Target string `json:"target"`
	// TargetRuns is the match's target as runs when it holds an inline code or
	// a plural, which Target, plain text, leaves out: an editor that applies
	// the match saves these, so the codes stay.
	TargetRuns []model.Run `json:"target_runs,omitempty"`
	Score      float64     `json:"score"`
	MatchType  string      `json:"match_type"`
	ProjectID  string      `json:"project_id,omitempty"` // which project this match came from
}

// BlockTermMatchResponse is a term match for a block.
type BlockTermMatchResponse struct {
	ConceptID   string   `json:"concept_id"`
	SourceTerm  string   `json:"source_term"`
	TargetTerms []string `json:"target_terms"`
	Domain      string   `json:"domain"`
	Status      string   `json:"status"`
	Start       int      `json:"start"`
	End         int      `json:"end"`
	ProjectID   string   `json:"project_id,omitempty"` // scope info
	// DoNotTranslate marks a name, which stays as it is in every language.
	DoNotTranslate bool `json:"do_not_translate,omitempty"`
}

// --- content memory types ---

// MemoryEntryInfoResponse is the API response for a content-memory entry.
type MemoryEntryInfoResponse struct {
	ID             string `json:"id"`
	Source         string `json:"source"`
	Target         string `json:"target"`
	SourceLanguage string `json:"source_language"`
	TargetLanguage string `json:"target_language"`
	ProjectID      string `json:"project_id,omitempty"`
	UpdatedAt      string `json:"updated_at"`
	// Revision is replaced on every write of the entry's text. An edit names
	// the revision it was based on.
	Revision string `json:"revision,omitempty"`
}

// MemorySearchResponse holds a page of content-memory search results.
type MemorySearchResponse struct {
	Entries    []MemoryEntryInfoResponse `json:"entries"`
	TotalCount int                       `json:"total_count"`
}

// MemoryAddRequest holds parameters for adding a content-memory entry.
type MemoryAddRequest struct {
	// ID is the id the client gave the entry when it made it offline, so the
	// entry it holds and the one the server stores are one entry, and sending
	// the same add twice stores it once. Empty for the server to choose.
	ID           string `json:"id,omitempty"`
	Source       string `json:"source"`
	Target       string `json:"target"`
	SourceLocale string `json:"source_locale"`
	TargetLocale string `json:"target_locale"`
	ProjectID    string `json:"project_id"` // which project to associate with
}

// MemoryUpdateRequest holds parameters for updating a content-memory entry.
// BaseRevision is the revision of the entry the edit was made on.
type MemoryUpdateRequest struct {
	Source       string `json:"source"`
	Target       string `json:"target"`
	SourceLocale string `json:"source_locale"`
	TargetLocale string `json:"target_locale"`
	BaseRevision string `json:"base_revision,omitempty"`
}

// --- Terminology types ---

// TermInfoResponse holds the editable fields of a term in a concept request.
type TermInfoResponse = venue.TermEdit

// ConceptInfoResponse carries a concept and its project scope.
type ConceptInfoResponse = venue.ConceptInfo

// TermSearchResponse holds a page of term search results.
type TermSearchResponse struct {
	Concepts   []ConceptInfoResponse `json:"concepts"`
	TotalCount int                   `json:"total_count"`
}

// AddConceptRequest holds parameters for adding a concept.
type AddConceptRequest struct {
	ProjectID  string `json:"project_id"` // empty = workspace-scoped
	Domain     string `json:"domain"`
	Definition string `json:"definition"`
	// DoNotTranslate is refused when set: creating a concept with the flag is
	// governed and travels through a change-set.
	DoNotTranslate bool               `json:"do_not_translate,omitempty"`
	Terms          []TermInfoResponse `json:"terms"`
}

// ImportCSVRequest holds parameters for CSV term import.
type ImportCSVRequest struct {
	CSVContent   string `json:"csv_content"`
	SourceLocale string `json:"source_locale"`
	TargetLocale string `json:"target_locale"`
	Domain       string `json:"domain"`
	HasHeader    bool   `json:"has_header"`
	// Source is the file's name, shown beside the import when a later one
	// lists it. It decides nothing.
	Source string `json:"source,omitempty"`
	// UpdateOf names an earlier import (GET concepts/imports) whose concepts
	// this file updates. Without it the import changes no concept an earlier
	// one wrote.
	UpdateOf string `json:"update_of,omitempty"`
}

// ImportJSONRequest holds parameters for JSON term import.
type ImportJSONRequest struct {
	JSONContent string `json:"json_content"`
	// Source is the file's name (ImportCSVRequest.Source); without it the
	// name the JSON file declares is shown.
	Source string `json:"source,omitempty"`
	// UpdateOf names an earlier import this file updates
	// (ImportCSVRequest.UpdateOf).
	UpdateOf string `json:"update_of,omitempty"`
}

// ExportJSONRequest holds parameters for JSON term export.
type ExportJSONRequest struct {
	Name string `json:"name"`
}

// --- Provider types ---

// ProviderConfigResponse is the API response for a provider config (no API key).
type ProviderConfigResponse struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	ProviderType string `json:"provider_type"`
	Model        string `json:"model"`
	BaseURL      string `json:"base_url"`
}

// SaveProviderConfigRequest is used to create/update a provider with optional API key.
type SaveProviderConfigRequest struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	ProviderType string `json:"provider_type"`
	Model        string `json:"model"`
	BaseURL      string `json:"base_url"`
	APIKey       string `json:"api_key"`
}

// streamParam extracts the active stream from the request.
// It checks the URL path param first (stream-scoped routes), then falls back
// to a query param, then defaults to "main".
// refParam extracts the ref (stream or tag) from the request.
// Bowrain AD-011: resource-first ref pattern, ref comes from :ref path param.
// Falls back to :stream (legacy) and ?stream= query param for backward compat.
//
// Path params are unescaped here because Echo hands them over as they appear
// in the URL. A ref with a slash, every `$auto` stream named after a
// git branch like fix/thing, MUST arrive percent-encoded to route at all, and
// taking it raw stored "fix%2Fthing" as a stream name.
func refParam(c *echo.Context) string {
	if s := unescapeParam(c.Param("ref")); s != "" {
		return s
	}
	if s := unescapeParam(c.Param("stream")); s != "" {
		return s
	}
	if s := c.QueryParam("stream"); s != "" {
		return s
	}
	return "main"
}

// unescapeParam decodes a percent-encoded path parameter, returning the raw
// value when it is not valid percent-encoding (a literal "%" in a name must
// not make the request unroutable).
func unescapeParam(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}

// streamParam is an alias for refParam (backward compatibility).
func streamParam(c *echo.Context) string {
	return refParam(c)
}

// refParamWithProject extracts the ref from the request,
// falling back to the project's configured default stream before "main".
func refParamWithProject(c *echo.Context, p *store.Project) string {
	if s := unescapeParam(c.Param("ref")); s != "" {
		return s
	}
	if s := unescapeParam(c.Param("stream")); s != "" {
		return s
	}
	if s := c.QueryParam("stream"); s != "" {
		return s
	}
	if p != nil && p.DefaultStream != "" {
		return p.DefaultStream
	}
	return "main"
}

// streamParamWithProject is an alias for refParamWithProject (backward compatibility).
func streamParamWithProject(c *echo.Context, p *store.Project) string {
	return refParamWithProject(c, p)
}

// projectParam extracts the project ID from either :id or :pid path parameter.
// Bowrain AD-011 uses :id, and some handlers' routes name it :pid.
func projectParam(c *echo.Context) string {
	if id := c.Param("id"); id != "" {
		return id
	}
	return c.Param("pid")
}

// ---------------------------------------------------------------------------
// ContentStore-backed editor operations
// ---------------------------------------------------------------------------

// maxItemNameLen bounds an item name. Real names are repository-relative paths;
// anything approaching this is not one.
const maxItemNameLen = 1024

// safeItemName reports whether name may be stored as an item name.
//
// An item name is a repository-relative path that the delivery side joins onto
// a checkout root to decide which file to write. It therefore has to be a path
// that stays inside the tree it is relative to. Nested names are ordinary and
// stay allowed ("locales/en/messages.json" is the common case, so
// filepath.Base would be wrong), and the name must be relative, canonical, and
// free of parent references.
//
// The rule is expressed in slash terms rather than the host's, because an item
// name means the same thing on every platform: it is stored on one OS and may
// be delivered on another. Requiring path.Clean to be a fixed point is what
// rejects "..", ".", doubled separators and trailing slashes in one test.
func safeItemName(name string) bool {
	if name == "" || len(name) > maxItemNameLen {
		return false
	}
	if strings.ContainsRune(name, 0) {
		return false
	}
	// A backslash is a separator on Windows and an ordinary character
	// elsewhere; refusing it keeps one stored name from meaning two things.
	if strings.ContainsRune(name, '\\') {
		return false
	}
	if path.IsAbs(name) || filepath.IsAbs(name) || filepath.VolumeName(name) != "" {
		return false
	}
	// Canonical form only: this is what rejects "./x", "a//b" and "a/b/".
	if path.Clean(name) != name {
		return false
	}
	// Clean keeps a leading ".." on a relative path, "../x" is already
	// canonical, so the escape has to be rejected on its own.
	return name != "." && name != ".." && !strings.HasPrefix(name, "../")
}

// editorAddFiles parses uploaded files, stores items and blocks in ContentStore.
// Files that cannot be imported (unknown extension, no reader, parse failure,
// or a name that is not a contained relative path) are reported per-file in the
// response's Skipped list rather than silently dropped or failing the whole
// batch; the importable files still land.
//
// changed names, sorted, the files whose texts the upload changed
// (store.Replaced): none for a file the project already holds as it is. A
// failure returns the ones stored before it beside the error. Uploading again
// finds those unchanged, so the caller acts on the names in both cases.
func editorAddFiles(ctx context.Context, cs store.ContentStore, formatReg *registry.FormatRegistry, projectID, stream string, files map[string][]byte) (info *ProjectInfoResponse, changed []string, err error) {
	return editorAddFilesInternal(ctx, cs, formatReg, projectID, stream, "", files)
}

// editorAddFilesToCollection parses uploaded files and stores them in a specific
// collection. It answers like editorAddFiles.
func editorAddFilesToCollection(ctx context.Context, cs store.ContentStore, formatReg *registry.FormatRegistry, projectID, stream, collectionID string, files map[string][]byte) (info *ProjectInfoResponse, changed []string, err error) {
	return editorAddFilesInternal(ctx, cs, formatReg, projectID, stream, collectionID, files)
}

// editorAddFilesInternal is the shared upload path: it parses each file,
// stores the item (tagged with collectionID when non-empty), replaces the
// item's block set with the blocks the file now reads to and stores its
// preview (store.StoreReadItem), collects per-file skip reasons, and returns the
// project info with Skipped set, and the changed files (editorAddFiles).
// Uploading an unchanged file again leaves the item's blocks as they were. A
// storage error fails the whole upload, because it reports the store's state
// rather than a problem with one file.
func editorAddFilesInternal(ctx context.Context, cs store.ContentStore, formatReg *registry.FormatRegistry, projectID, stream, collectionID string, files map[string][]byte) (info *ProjectInfoResponse, changed []string, err error) {
	proj, err := cs.GetProject(ctx, projectID)
	if err != nil {
		return nil, nil, fmt.Errorf("get project: %w", err)
	}

	var skipped []SkippedFileResponse
	skip := func(name, reason string) {
		skipped = append(skipped, SkippedFileResponse{Name: name, Reason: reason})
	}

	// In the order of their names, so the response and changed are the same
	// for the same upload.
	for _, itemName := range slices.Sorted(maps.Keys(files)) {
		data := files[itemName]
		if !safeItemName(itemName) {
			skip(itemName, "invalid file name")
			continue
		}

		ext := filepath.Ext(itemName)
		// The resolver kapi push uses: by extension, and by the file's head
		// when several formats claim it (an Android strings.xml, not XML).
		fmtID, err := formatReg.Detect(itemName, registry.DetectOptions{
			Content: func() (io.ReadSeeker, error) { return bytes.NewReader(data), nil },
		})
		if err != nil {
			skip(itemName, fmt.Sprintf("unsupported file type %q: %s", ext, err))
			continue
		}
		fmtName := string(fmtID)

		reader, err := formatReg.NewReader(fmtID)
		if err != nil {
			skip(itemName, fmt.Sprintf("no reader for format %q: %s", fmtName, err))
			continue
		}
		// kapi push and the check read with the skeleton a write would wire,
		// so an uploaded file holds the blocks a pushed one does.
		coreproj.WireReadSkeleton(formatReg, fmtName, reader)

		doc := &model.RawDocument{
			URI:          itemName,
			SourceLocale: proj.DefaultSourceLanguage,
			Encoding:     "UTF-8",
			Reader:       io.NopCloser(bytes.NewReader(data)),
		}

		result, err := editor.ParseItem(ctx, reader, doc, string(proj.DefaultSourceLanguage), fmtName, itemName)
		if err != nil {
			skip(itemName, fmt.Sprintf("parse as %s failed: %s", fmtName, err))
			continue
		}

		item := &store.Item{
			Name:         itemName,
			Format:       fmtName,
			ItemType:     "file",
			CollectionID: collectionID,
			BlockIndex:   result.BlockIndexJSON,
			Properties:   map[string]string{},

			NamesBlocksByKey: formatReg.NamesBlocksByKey(fmtID),
		}
		replaced, err := store.StoreReadItem(ctx, cs, projectID, stream, item, result)
		if replaced.Changed {
			changed = append(changed, itemName)
		}
		if err != nil {
			return nil, changed, err
		}
	}

	info, err = editorBuildProjectInfo(ctx, cs, proj, stream)
	if err != nil {
		return nil, changed, err
	}
	info.Skipped = skipped
	return info, changed, nil
}

// editorRemoveFile removes an item and its blocks from ContentStore.
func editorRemoveFile(ctx context.Context, cs store.ContentStore, projectID, stream, fileName string) (*ProjectInfoResponse, error) {
	proj, err := cs.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}

	if err := cs.DeleteItem(ctx, projectID, stream, fileName); err != nil {
		return nil, err
	}

	return editorBuildProjectInfo(ctx, cs, proj, stream)
}

// editorGetBlocks returns blocks for a specific item, formatted for the API.
func editorGetBlocks(ctx context.Context, cs store.ContentStore, projectID, stream, itemName string, targetLocales []string, limit, offset int) ([]BlockInfoResponse, error) {
	return editorQueryBlocks(ctx, cs, store.BlockQuery{
		ProjectID: projectID,
		Stream:    stream,
		ItemName:  itemName,
		Limit:     limit,
		Offset:    offset,
	}, targetLocales, false)
}

// editorQueryBlocks runs an arbitrary block query and formats the page for the
// API, the filtered form of editorGetBlocks, used by the surfaces that narrow
// by status, locale or search text. keyed is for a document whose format names
// its blocks by key (passage.RoleIn).
func editorQueryBlocks(ctx context.Context, cs store.ContentStore, query store.BlockQuery, targetLocales []string, keyed bool) ([]BlockInfoResponse, error) {
	storedBlocks, err := cs.GetBlocks(ctx, query)
	if err != nil {
		return nil, err
	}

	var repeated map[string]*model.Block
	if query.ItemName != "" {
		if repeated, err = repeatedTexts(ctx, cs, query.ProjectID, query.Stream, query.ItemName, storedBlocks); err != nil {
			return nil, err
		}
	}

	blocks := make([]BlockInfoResponse, 0, len(storedBlocks))
	for _, sb := range storedBlocks {
		bi := storedBlockToInfoResponse(sb, targetLocales)
		if text := repeated[bi.Repeats]; text != nil {
			shown := *sb
			shown.Block = sb.Block.Showing(text)
			bi = storedBlockToInfoResponse(&shown, targetLocales)
			bi.TargetRevisions = nil
			for locale, target := range bi.Targets {
				bi.Targets[locale] = BlockTargetInfo{Text: target.Text}
			}
		}
		role, level := passage.RoleIn(sb.Block, keyed)
		bi.Role, bi.Level = string(role), level
		blocks = append(blocks, bi)
	}
	return blocks, nil
}

// editorPseudoTranslate pseudo-translates all blocks for an item and commits
// the drafts through commit.
func editorPseudoTranslate(ctx context.Context, cs store.ContentStore, commit commitDrafts, projectID, stream, itemName, targetLocale string) (*TranslationStatsResponse, error) {
	proj, err := cs.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	storedBlocks, err := cs.GetBlocks(ctx, store.BlockQuery{
		ProjectID: projectID,
		Stream:    stream,
		ItemName:  itemName,
	})
	if err != nil {
		return nil, err
	}

	// The state each block was read in, before the tool changes it in place.
	pass := beginToolPass(storedBlocks, proj.DefaultSourceLanguage)
	parts := storedBlocksToParts(storedBlocks)

	pseudoTool := libtools.NewPseudoTranslateTool(&libtools.PseudoConfig{
		TargetLocale: model.LocaleID(targetLocale),
	})

	outParts, err := tool.RunOnParts(ctx, pseudoTool, parts)
	if err != nil {
		return nil, fmt.Errorf("pseudo-translate: %w", err)
	}

	if _, err := pass.commit(ctx, commit, "pseudo-translate", partsToBlocks(outParts)); err != nil {
		return nil, fmt.Errorf("store blocks: %w", err)
	}

	return editorComputeStats(outParts, targetLocale), nil
}

// editorVoiceContext bundles the optional stores the synchronous editor
// translate and check paths use to bind the project's standing context, the
// voice profile, the term rules and the content memory, mirroring the
// worker's WorkerDeps context fields (jobs/voice_context.go). Every field is
// optional: a zero value translates bare, exactly as before.
type editorVoiceContext struct {
	// Voice reads voice profiles. Nil translates without voice.
	Voice coreprofile.Store
	// WorkspaceDefault resolves the workspace-level default voice
	// profile, the base rung of the voicescope resolution ladder. Nil skips
	// the workspace rung.
	WorkspaceDefault voicescope.WorkspaceDefault
	// Stores yields the per-workspace terms and content memory. Nil
	// translates without terminology and without a block's history.
	Stores *workspaceStores
}

// editorVoiceContext binds the server's own stores, the same instances the
// voice and terminology surfaces use. Everything in it is optional: a missing
// store means a bare translation or an ungoverned check, never an error.
func (s *Server) editorVoiceContext() editorVoiceContext {
	ctx := editorVoiceContext{Voice: s.VoiceStore, Stores: s.wsStores}
	if s.AuthStore != nil {
		ctx.WorkspaceDefault = &mcpWorkspaceDefaultAdapter{auth: s.AuthStore}
	}
	return ctx
}

// editorTranslateConfig builds the AI translate tool config for the
// interactive editor path.
//
// The governing context is assembled by jobs.BuildTranslateConfig, the one
// assembly the worker's jobs also use, so a translation a person starts from
// the editor carries exactly what a queued one does. That is the voice profile
// resolved through the voicescope ladder, the per-locale term rules from the
// workspace terms and the project's do-not-translate terms. It is also the
// workspace content memory, the surrounding blocks, the point the item sits
// at, and the reviewers' feedback on each rejected unit among blocks. What is not
// there leaves its field unset. A voice, terms or a place that could not be read
// is an error (jobs.ContextUnreadError), and nothing is translated.
func editorTranslateConfig(
	ctx context.Context,
	cs store.ContentStore,
	voiceCtx editorVoiceContext,
	proj *store.Project,
	projectID, stream, itemName, workspaceID, workspaceSlug string,
	req TranslateRequest,
	blocks []*venue.StoredBlock,
) (tools.AITranslateConfig, error) {
	b := jobs.TranslateBinding{
		Store:            cs,
		Voice:            voiceCtx.Voice,
		WorkspaceDefault: voiceCtx.WorkspaceDefault,
		Project:          proj,
		WorkspaceID:      workspaceID,
		ProjectID:        projectID,
		Stream:           stream,
		ItemName:         itemName,
		TargetLocale:     model.LocaleID(req.TargetLocale),
		BatchSize:        req.BatchSize,
		BatchConcurrency: req.Concurrency,
		Blocks:           blocks,
	}
	b.Memory = editorMemory(ctx, voiceCtx, workspaceSlug)
	tb, err := editorTerms(ctx, voiceCtx, workspaceSlug, projectID)
	if err != nil {
		return tools.AITranslateConfig{}, b.TermsUnread(ctx, err)
	}
	b.Terms = tb
	g, err := b.Resolve(ctx)
	if err != nil {
		return tools.AITranslateConfig{}, err
	}
	return jobs.BuildTranslateConfig(ctx, b, g), nil
}

// editorTerms returns the terms an editor translation in a project derives its
// terminology from, or nil when the server keeps none.
func editorTerms(ctx context.Context, voiceCtx editorVoiceContext, workspaceSlug, projectID string) (terms.Terminology, error) {
	if voiceCtx.Stores == nil || workspaceSlug == "" {
		return nil, nil
	}
	tb, err := voiceCtx.Stores.getProjectTerms(ctx, workspaceSlug, projectID)
	if errors.Is(err, errNoPgDB) {
		return nil, nil
	}
	if err != nil || tb == nil {
		return nil, err
	}
	return tb, nil
}

// editorMemory returns the workspace content memory an editor translation
// reads a block's history from, or nil (and logs) when it cannot be opened: the
// content memory answers what a block said before, and a translation that
// cannot ask still translates.
func editorMemory(ctx context.Context, voiceCtx editorVoiceContext, workspaceSlug string) memory.ContentMemory {
	if voiceCtx.Stores == nil || workspaceSlug == "" {
		return nil
	}
	tm, err := voiceCtx.Stores.getMemory(ctx, workspaceSlug)
	if err != nil {
		slog.WarnContext(ctx, "content memory unavailable; translating without prior versions",
			"workspace", workspaceSlug, "error", err)
		return nil
	}
	if tm == nil {
		return nil
	}
	return tm
}

// editorAITranslate translates blocks using an AI provider.
//
// Provider resolution mirrors the worker (Epic 004): a saved provider_config_id
// resolves from the per-workspace Postgres ProviderStore, scoped to the caller's
// durable workspace id (never the keychain, which is empty in a headless
// container); an inline api_key/provider builds a one-off provider. Both the
// platform path and any bring-your-own path RECORD ai_usage (the monthly abuse
// cap must see all traffic), while only the platform path DEDUCTS credits.
//
// The translate config carries the project's standing context via
// editorTranslateConfig, so an interactive translation gets the guidance an
// async worker job does: the voice profile, the term rules, the protected
// terms, the content memory, the surrounding blocks and the point. The tool is
// handed the item's blocks in document order, which is the neighbourhood the
// context window is measured over.
func editorAITranslate(
	ctx context.Context,
	cs store.ContentStore,
	commit commitDrafts,
	providerStore *bstore.ProviderConfigStore,
	quotaStore jobs.QuotaStore,
	projectID, stream, itemName string,
	req TranslateRequest,
	billingHooks *billing.UsageHooks,
	workspaceID, workspaceSlug string,
	platform jobs.PlatformProviderConfig,
	voiceCtx editorVoiceContext,
	pseudoAI jobs.PseudoAIAccess,
) (*TranslationStatsResponse, error) {
	proj, err := cs.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}

	storedBlocks, err := cs.GetBlocks(ctx, store.BlockQuery{
		ProjectID: projectID,
		Stream:    stream,
		ItemName:  itemName,
	})
	if err != nil {
		return nil, err
	}

	// The state each block was read in, before the tool changes it in place.
	pass := beginToolPass(storedBlocks, proj.DefaultSourceLanguage)
	parts := storedBlocksToParts(storedBlocks)

	// A saved provider_config_id is a bring-your-own key; an inline api_key is
	// too. Everything else is the platform path (metered in credits).
	byoSaved := req.ProviderConfigID != "" && req.ProviderConfigID != "platform"
	byo := byoSaved || req.APIKey != ""

	var prov aiprovider.LLMProvider
	if byoSaved {
		if providerStore == nil {
			return nil, errors.New("resolve provider config: provider store not configured")
		}
		cfg, cerr := providerStore.Resolve(ctx, workspaceID, req.ProviderConfigID)
		if cerr != nil {
			return nil, fmt.Errorf("resolve provider config: %w", cerr)
		}
		if err := pseudoAI.CheckProvider(cfg.Type, workspaceID); err != nil {
			return nil, err
		}
		m := cfg.Model
		if m == "" {
			m = req.Model
		}
		prov, err = aiguard.NewProvider(aiprovider.ProviderID(cfg.Type), aiprovider.Config{
			APIKey:  cfg.APIKey,
			Model:   m,
			BaseURL: cfg.BaseURL,
		})
		if err != nil {
			return nil, fmt.Errorf("build provider %q: %w", cfg.Type, err)
		}
	} else if req.APIKey != "" {
		// Inline bring-your-own key.
		if err := pseudoAI.CheckProvider(req.Provider, workspaceID); err != nil {
			return nil, err
		}
		if prov, err = editorCreateProvider(req.Provider, req.APIKey, req.Model); err != nil {
			return nil, err
		}
	} else if platform.Provider != "" {
		// Platform path: the server chooses the AI backend (the hosted cloud's
		// Bedrock provider via the task role, no API key), ignoring any
		// client-named provider/model, the platform default wins, exactly as it
		// does for async jobs. Usage is metered in credits below.
		prov, _, err = platform.Build(req.Model)
		if err != nil {
			return nil, fmt.Errorf("build platform provider: %w", err)
		}
	} else {
		// No platform provider configured (self-hosted with no platform key):
		// use the client-named provider, which may be a keyless local backend
		// (Ollama) or carry no key at all (demo). A request that names none,
		// or one the server does not have, is refused.
		if prov, err = editorCreateProvider(req.Provider, req.APIKey, req.Model); err != nil {
			return nil, err
		}
	}

	cfg, err := editorTranslateConfig(ctx, cs, voiceCtx, proj, projectID, stream, itemName, workspaceID, workspaceSlug, req, storedBlocks)
	if err != nil {
		return nil, err
	}
	translateTool := tools.NewAITranslateTool(prov, cfg)

	outParts, err := tool.RunOnParts(ctx, translateTool, parts)
	if err != nil {
		return nil, fmt.Errorf("AI translate: %w", err)
	}

	usage := translateTool.TotalUsage()

	// Record ai_usage for BOTH platform and BYO (mirror the worker): the monthly
	// DefaultMonthlyQuota abuse cap must see every AI call, including BYO ones
	// that burn no credits. Without this, the synchronous editor path was a blind
	// spot in the cap.
	if quotaStore != nil && usage.TotalTokens() > 0 {
		_ = quotaStore.RecordUsage(ctx, jobs.AIUsageRecord{
			WorkspaceID:  workspaceID,
			ProjectID:    projectID,
			Model:        req.Model,
			Operation:    "translate",
			PromptTokens: usage.InputTokens,
			OutputTokens: usage.OutputTokens,
			TotalTokens:  usage.TotalTokens(),
		})
	}

	// Deduct billing credits based on actual token usage from the provider, but
	// only for the platform-held key. A workspace bring-your-own key (an inline
	// api_key or a saved provider_config_id) burns NO credits (Epic 004): it is
	// capped via ai_usage above, not charged here. The reference id is unique per
	// deduction (project+item+locale+nonce) so distinct editor translations never
	// collapse into one Stripe meter event.
	if usage.TotalTokens() > 0 && !byo {
		refID := fmt.Sprintf("%s:%s:%s:%s", projectID, itemName, req.TargetLocale, id.New())
		billingHooks.DeductTokens(ctx, workspaceID, usage.TotalTokens(), "ai_translation", refID)
	}

	if _, err := pass.commit(ctx, commit, "ai-translate", partsToBlocks(outParts)); err != nil {
		return nil, fmt.Errorf("store blocks: %w", err)
	}

	return editorComputeStats(outParts, req.TargetLocale), nil
}

// editorMemoryTranslate leverages content memory to translate blocks and
// commits the drafts through commit.
func editorMemoryTranslate(ctx context.Context, cs store.ContentStore, commit commitDrafts, wsStores *workspaceStores, ws, projectID, stream, itemName, targetLocale string) (*TranslationStatsResponse, error) {
	proj, err := cs.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}

	storedBlocks, err := cs.GetBlocks(ctx, store.BlockQuery{
		ProjectID: projectID,
		Stream:    stream,
		ItemName:  itemName,
	})
	if err != nil {
		return nil, err
	}

	tm, err := wsStores.getMemory(ctx, ws)
	if err != nil {
		return nil, fmt.Errorf("init content memory: %w", err)
	}

	// The state each block was read in, before the tool changes it in place.
	pass := beginToolPass(storedBlocks, proj.DefaultSourceLanguage)
	parts := storedBlocksToParts(storedBlocks)

	// The rules a translate job recycles under, so a match that breaks one is
	// left untranslated here as it is there. Terms that could not be read stop
	// the pass, since a match would then be filled whatever they say.
	tb, err := editorTerms(ctx, editorVoiceContext{Stores: wsStores}, ws, projectID)
	if err != nil {
		return nil, jobs.TranslateBinding{Project: proj, ProjectID: projectID}.TermsUnread(ctx, err)
	}
	rules, err := jobs.RecycleTermRules(ctx, tb, proj, proj.DefaultSourceLanguage, model.LocaleID(targetLocale))
	if err != nil {
		return nil, err
	}

	//nolint:contextcheck // the recycle tool threads its operation context through the tool VariantView, not this constructor
	memoryTool := leverage.NewTool(tm, proj.DefaultSourceLanguage, model.LocaleID(targetLocale), rules)

	outParts, err := tool.RunOnParts(ctx, memoryTool, parts)
	if err != nil {
		return nil, fmt.Errorf("content memory translate: %w", err)
	}

	if _, err := pass.commit(ctx, commit, "memory-translate", partsToBlocks(outParts)); err != nil {
		return nil, fmt.Errorf("store blocks: %w", err)
	}

	return editorComputeStats(outParts, targetLocale), nil
}

// TermEnforceResultResponse represents a terminology violation in a block,
// the API shape for POST /:ws/:id/actions/:ref/term-enforce. The server owns
// the check by running the framework terms.TermEnforceTool, so the desktop
// no longer hand-reimplements the matching logic.
type TermEnforceResultResponse struct {
	BlockID      string   `json:"block_id"`
	SourceTerm   string   `json:"source_term"`
	ConceptID    string   `json:"concept_id"`
	Expected     []string `json:"expected"`
	SourceText   string   `json:"source_text"`
	TargetText   string   `json:"target_text"`
	SourceLocale string   `json:"source_locale"`
	TargetLocale string   `json:"target_locale"`
}

// editorTermEnforce runs terminology enforcement over an item's blocks using
// the framework term-enforce tool and returns the violations found. It is a
// read-only check: blocks are annotated in memory but not persisted.
func editorTermEnforce(ctx context.Context, cs store.ContentStore, wsStores *workspaceStores, ws, projectID, stream, itemName, targetLocale string) ([]TermEnforceResultResponse, error) {
	proj, err := cs.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}

	tb, err := wsStores.getProjectTerms(ctx, ws, projectID)
	if err != nil {
		return nil, fmt.Errorf("init terms: %w", err)
	}
	if count, cerr := tb.Count(ctx); cerr != nil {
		return nil, cerr
	} else if count == 0 {
		return nil, nil
	}

	storedBlocks, err := cs.GetBlocks(ctx, store.BlockQuery{
		ProjectID: projectID,
		Stream:    stream,
		ItemName:  itemName,
	})
	if err != nil {
		return nil, err
	}

	srcLocale := proj.DefaultSourceLanguage
	tgtLocale := model.LocaleID(targetLocale)

	parts := storedBlocksToParts(storedBlocks)
	enforceTool := terms.NewTermEnforceTool(tb, terms.TermEnforceConfig{
		SourceLocale: srcLocale,
		TargetLocale: tgtLocale,
	})
	outParts, err := tool.RunOnParts(ctx, enforceTool, parts)
	if err != nil {
		return nil, fmt.Errorf("term-enforce: %w", err)
	}

	var results []TermEnforceResultResponse
	for _, block := range partsToBlocks(outParts) {
		for _, v := range terms.ViolationsFromBlock(block) {
			results = append(results, TermEnforceResultResponse{
				BlockID:      block.ID,
				SourceTerm:   v.SourceTerm,
				ConceptID:    v.ConceptID,
				Expected:     v.Expected,
				SourceText:   block.SourceText(),
				TargetText:   block.TargetText(tgtLocale),
				SourceLocale: string(srcLocale),
				TargetLocale: string(tgtLocale),
			})
		}
	}
	return results, nil
}

// editorGetWordCount computes word/char counts from stored blocks.
func editorGetWordCount(ctx context.Context, cs store.ContentStore, projectID, stream, itemName string, targetLocales []string) (*WordCountResponse, error) {
	storedBlocks, err := cs.GetBlocks(ctx, store.BlockQuery{
		ProjectID: projectID,
		Stream:    stream,
		ItemName:  itemName,
	})
	if err != nil {
		return nil, err
	}

	result := &WordCountResponse{
		TargetWords: make(map[string]int, len(targetLocales)),
		TargetChars: make(map[string]int, len(targetLocales)),
	}

	for _, sb := range storedBlocks {
		if !sb.Block.Translatable {
			continue
		}
		src := sb.Block.SourceText()
		result.SourceWords += model.CountWords(src)
		result.SourceChars += len([]rune(src))

		for _, locale := range targetLocales {
			t := sb.Block.TargetText(model.LocaleID(locale))
			if t != "" {
				result.TargetWords[locale] += model.CountWords(t)
				result.TargetChars[locale] += len([]rune(t))
			}
		}
	}

	return result, nil
}

// editorLookupMemoryForBlock looks up a block's content-memory matches, best
// score first, among the entries of the projects allow names.
func editorLookupMemoryForBlock(ctx context.Context, cs store.ContentStore, wsStores *workspaceStores, ws, projectID, stream, blockID, targetLocale string, allow *memory.ProjectAllowList) ([]MemoryMatchInfoResponse, error) {
	proj, err := cs.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	tm, err := wsStores.getMemory(ctx, ws)
	if err != nil {
		return nil, fmt.Errorf("init content memory: %w", err)
	}
	count, err := tm.Count(ctx)
	if err != nil || count == 0 {
		return nil, err
	}
	sb, err := cs.GetBlock(ctx, projectID, stream, blockID)
	if err != nil {
		return nil, err
	}

	opts := memory.DefaultLookupOptions()
	opts.MaxResults = 5
	opts.ProjectID = projectID // for scoring boost
	opts.AllowProjects = allow
	tgtLoc := model.LocaleID(targetLocale)
	matches, err := tm.Lookup(ctx, sb.Block, proj.DefaultSourceLanguage, tgtLoc, opts)
	if err != nil {
		return nil, err
	}

	result := make([]MemoryMatchInfoResponse, len(matches))
	for i, mt := range matches {
		own, _, _ := edit.WithCodesOf(sb.Block.SourceRuns(), mt.Entry.Variant(proj.DefaultSourceLanguage), mt.Entry.Variant(tgtLoc), tgtLoc)
		result[i] = MemoryMatchInfoResponse{
			Source:     mt.Entry.VariantText(proj.DefaultSourceLanguage),
			Target:     mt.Entry.VariantText(tgtLoc),
			TargetRuns: codedRuns(own),
			Score:      mt.Score,
			MatchType:  string(mt.MatchType),
			ProjectID:  mt.Entry.ProjectID,
		}
	}
	return result, nil
}

// codedRuns returns runs that hold an inline code or a plural, and nil for
// plain text, which a match's plain-text field already carries.
func codedRuns(runs []model.Run) []model.Run {
	if !model.RunsHaveInlineCodes(runs) {
		return nil
	}
	return runs
}

// editorLookupTermsForBlock looks up term matches for a block.
func editorLookupTermsForBlock(ctx context.Context, cs store.ContentStore, wsStores *workspaceStores, ws, projectID, stream, blockID, targetLocale string) ([]BlockTermMatchResponse, error) {
	proj, err := cs.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}

	tb, err := wsStores.getProjectTerms(ctx, ws, projectID)
	if err != nil {
		return nil, fmt.Errorf("init terms: %w", err)
	}
	if count, err := tb.Count(ctx); err != nil {
		return nil, err
	} else if count == 0 {
		return nil, nil
	}

	sb, err := cs.GetBlock(ctx, projectID, stream, blockID)
	if err != nil {
		return nil, err
	}

	sourceText := sb.Block.SourceText()
	if sourceText == "" {
		return nil, nil
	}

	return termMatchesIn(ctx, tb, proj, sourceText, model.LocaleID(targetLocale))
}

// termMatchesIn is where the terms of tb stand in a source text of the
// project, each with the wordings its concept has for locale.
func termMatchesIn(ctx context.Context, tb terms.Terminology, proj *store.Project, sourceText string, locale model.LocaleID) ([]BlockTermMatchResponse, error) {
	matches, err := tb.LookupAll(ctx, sourceText, terms.LookupOptions{
		SourceLocale: proj.DefaultSourceLanguage,
		TargetLocale: locale,
		ProjectID:    proj.ID,
	})
	if err != nil {
		return nil, err
	}

	result := make([]BlockTermMatchResponse, 0, len(matches))
	for _, m := range matches {
		var targetTerms []string
		for _, t := range m.Concept.UsableTerms(locale) {
			targetTerms = append(targetTerms, t.Text)
		}
		result = append(result, BlockTermMatchResponse{
			ConceptID:   m.Concept.ID,
			SourceTerm:  m.Term.Text,
			TargetTerms: targetTerms,
			Domain:      m.Concept.Domain,
			Status:      string(m.Term.Status),
			Start:       m.Position.Start,
			End:         m.Position.End,
			ProjectID:   m.Concept.ProjectID,

			DoNotTranslate: m.Concept.DoNotTranslate,
		})
	}
	return result, nil
}

// buildStreamChain resolves the parent chain for a stream by walking the
// ContentStore. Returns a slice of stream names from most specific to least
// (e.g., ["feature/rebrand", "main"]). For "main" or empty, returns ["main"].
// A stream with no row sits over main. An error says that a stream of the chain
// could not be read, so its parents are not known.
func buildStreamChain(ctx context.Context, cs store.ContentStore, projectID, stream string) ([]string, error) {
	if stream == "" || stream == "main" {
		return []string{"main"}, nil
	}

	chain := []string{stream}
	visited := map[string]bool{stream: true}

	current := stream
	for {
		st, err := cs.GetStream(ctx, projectID, current)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("read stream %s: %w", current, err)
		}
		if err != nil || st == nil || st.Parent == "" {
			// Add "main" as final fallback if not already there.
			if current != "main" {
				chain = append(chain, "main")
			}
			break
		}
		if visited[st.Parent] {
			break // avoid cycles
		}
		visited[st.Parent] = true
		chain = append(chain, st.Parent)
		current = st.Parent
	}

	return chain, nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// fileParam extracts the item/file path from the request.
// Bowrain AD-011: uses ?item= query param. Falls back to wildcard (*) for legacy routes.
func fileParam(c *echo.Context) string {
	if item := c.QueryParam("item"); item != "" {
		return item
	}
	return strings.TrimPrefix(c.Param("*"), "/")
}

// projectToInfoResponse converts a store.Project to ProjectInfoResponse.
func projectToInfoResponse(p *store.Project) *ProjectInfoResponse {
	locales := make([]string, len(p.TargetLanguages))
	for i, l := range p.TargetLanguages {
		locales[i] = string(l)
	}
	mode := p.TargetLanguageMode
	if mode == "" {
		mode = "defined"
	}
	return &ProjectInfoResponse{
		ID:                    p.ID,
		Name:                  p.Name,
		DefaultSourceLanguage: string(p.DefaultSourceLanguage),
		TargetLanguages:       locales,
		TargetLanguageMode:    mode,
		DefaultStream:         p.DefaultStream,
		DashboardVisibility:   p.DashboardVisibility,
		Properties:            p.Properties,
		Items:                 []ProjectItemResponse{},
		CreatedAt:             p.CreatedAt.Format(time.RFC3339),
		ModifiedAt:            p.UpdatedAt.Format(time.RFC3339),
		ContextKey:            p.ContextKey,
		ConvergePolicy:        store.NormalizeConvergePolicy(p.ConvergePolicy),
	}
}

// editorBuildProjectInfo builds a full ProjectInfoResponse from store data.
// editorBuildProjectItems loads a project's items with per-item block and
// word counts, plus the per-collection item tally. Shared by the single-project
// info builder and the workspace project list (the dashboard cards need the
// same counts).
func editorBuildProjectItems(ctx context.Context, cs store.ContentStore, projID, stream string) ([]ProjectItemResponse, map[string]int, error) {
	items, err := cs.ListItems(ctx, projID, stream)
	if err != nil {
		return nil, nil, fmt.Errorf("list items: %w", err)
	}

	// One aggregate answers every item's counts, so the detail view decodes
	// no block and costs the same few queries whatever the project's size.
	totals, err := cs.CountItemBlocks(ctx, projID, stream)
	if err != nil {
		return nil, nil, fmt.Errorf("count item blocks: %w", err)
	}

	itemCounts := map[string]int{}
	out := make([]ProjectItemResponse, 0, len(items))

	for _, item := range items {
		t := totals[item.Name]
		out = append(out, ProjectItemResponse{
			ID:           item.ID,
			Name:         item.Name,
			Format:       item.Format,
			SourcePath:   item.Properties[store.ItemPropSourcePath],
			Type:         item.ItemType,
			CollectionID: item.CollectionID,
			Size:         0,
			BlockCount:   t.Blocks,
			WordCount:    t.Words,
		})
		itemCounts[item.CollectionID]++
	}
	return out, itemCounts, nil
}

// projectAggregates are the per-project totals every project response carries,
// plus the per-collection item tally the collection rows are numbered from.
type projectAggregates struct {
	itemCount  int
	blockCount int
	wordCount  int
	// itemCounts maps a collection id to how many of the project's items sit
	// in it; the collection-less bucket is keyed by the empty string.
	itemCounts map[string]int
}

// editorBuildProjectSummary computes a project's aggregates without
// materializing (or shipping) the per-item array: item count, total block
// count, translatable source words, and the per-collection tally. It uses
// GetBlockStats, the same lightweight projection the translation dashboard
// uses, instead of a full GetBlocks per item, so no targets, properties, or
// overlays are deserialized.
func editorBuildProjectSummary(ctx context.Context, cs store.ContentStore, projID, stream string) (projectAggregates, error) {
	items, err := cs.ListItems(ctx, projID, stream)
	if err != nil {
		return projectAggregates{}, fmt.Errorf("list items: %w", err)
	}
	agg := projectAggregates{itemCount: len(items), itemCounts: make(map[string]int, len(items))}
	for _, item := range items {
		agg.itemCounts[item.CollectionID]++
	}

	stats, err := cs.GetBlockStats(ctx, projID, stream)
	if err != nil {
		return projectAggregates{}, fmt.Errorf("get block stats: %w", err)
	}
	for _, bs := range stats {
		agg.blockCount++
		if bs.Translatable {
			agg.wordCount += bs.SourceWords
		}
	}
	return agg, nil
}

func editorBuildProjectInfo(ctx context.Context, cs store.ContentStore, proj *store.Project, stream string) (*ProjectInfoResponse, error) {
	info := projectToInfoResponse(proj)

	items, itemCounts, err := editorBuildProjectItems(ctx, cs, proj.ID, stream)
	if err != nil {
		return nil, err
	}
	info.Items = items
	info.ItemCount = len(items)
	for _, it := range items {
		info.BlockCount += it.BlockCount
		info.WordCount += it.WordCount
	}

	editorAttachProjectShape(ctx, cs, proj.ID, stream, info, itemCounts)
	return info, nil
}

// editorBuildProjectSummaryInfo builds the project's metadata shape: the
// project's own fields, its collections and streams, and the aggregates,
// everything except the per-item array. It costs one item listing plus one
// block-stats projection, where the full builder costs a full block read per
// item, so a project's surfaces that only need its name, locales, streams or
// collections stay flat as the item count grows.
func editorBuildProjectSummaryInfo(ctx context.Context, cs store.ContentStore, proj *store.Project, stream string) (*ProjectInfoResponse, error) {
	info := projectToInfoResponse(proj)

	agg, err := editorBuildProjectSummary(ctx, cs, proj.ID, stream)
	if err != nil {
		return nil, err
	}
	info.ItemCount = agg.itemCount
	info.BlockCount = agg.blockCount
	info.WordCount = agg.wordCount

	editorAttachProjectShape(ctx, cs, proj.ID, stream, info, agg.itemCounts)
	return info, nil
}

// editorAttachProjectShape fills the parts of a project response that describe
// its shape rather than its content: the collections (each carrying the item
// tally the caller counted) and the streams. Shared by both builders so the
// summary and the full detail describe the same project.
func editorAttachProjectShape(ctx context.Context, cs store.ContentStore, projID, stream string, info *ProjectInfoResponse, itemCounts map[string]int) {
	colls, _ := cs.ListCollections(ctx, projID, stream)
	for _, coll := range colls {
		cr := collectionToResponse(coll)
		cr.ItemCount = itemCounts[coll.ID]
		info.Collections = append(info.Collections, cr)
	}

	streams, _ := cs.ListStreams(ctx, projID, false)
	if streams != nil {
		deref := make([]store.Stream, len(streams))
		for i, st := range streams {
			deref[i] = *st
		}
		info.Streams = deref
	}
	info.StreamCount = len(streams)
	info.ActiveStream = stream
}

// storedBlockToInfoResponse converts a StoredBlock to a BlockInfoResponse.
func storedBlockToInfoResponse(sb *venue.StoredBlock, targetLocales []string) BlockInfoResponse {
	targets := make(map[string]BlockTargetInfo, len(targetLocales))
	for _, locale := range targetLocales {
		loc := model.LocaleID(locale)
		text := sb.Block.TargetText(loc)
		status := ""
		if t, ok := sb.Block.TargetEdition(loc); ok {
			status = string(t.Status)
		}
		if text != "" || status != "" {
			targets[locale] = BlockTargetInfo{Text: text, Status: status}
		}
	}

	props := make(map[string]string, len(sb.Block.Properties))
	maps.Copy(props, sb.Block.Properties)

	bi := BlockInfoResponse{
		ID:           sb.Block.ID,
		SourceID:     sb.SourceID,
		Name:         sb.Block.Name,
		Source:       sb.Block.SourceText(),
		Targets:      targets,
		Translatable: sb.Block.Translatable,
		Properties:   props,

		SourceRevision: sb.SourceRevision,
	}

	if len(targetLocales) > 0 {
		bi.TargetRevisions = make(map[string]string, len(targetLocales))
		for _, locale := range targetLocales {
			bi.TargetRevisions[locale] = store.TargetRevision(sb, model.LocaleID(locale))
		}
	}

	role, level := passage.RoleOf(sb.Block)
	bi.Role, bi.Level = string(role), level
	bi.Markup = passage.MarkupOf(sb.ItemName, bi.Source)
	bi.Appearance, bi.Looks = passage.AppearanceOf(sb.Block), sb.Block.TextLooks()
	bi.CellBackground = sb.Block.Appearance().CellBackground
	bi.Repeats, bi.Outside = sb.Block.RepeatedText(), passage.Outside(sb.Block)
	bi.Hidden = sb.Block.Visibility() == model.VisibilityHidden
	if s, ok := sb.Block.Structure(); ok && s != nil && s.Cell != nil {
		bi.Others = max(s.Cell.Others, 0)
	}
	enrichBlockInfoResponse(&bi, sb.Block, targetLocales)
	enrichBlockEntities(&bi, sb.Block)
	return bi
}

func enrichBlockInfoResponse(bi *BlockInfoResponse, block *model.Block, targetLocales []string) {
	srcRuns := block.SourceRuns()
	if len(srcRuns) == 0 {
		return
	}
	if !model.RunsHaveInlineCodes(srcRuns) {
		// A plain-text source is carried by Source. One split into several
		// text runs (at a do-not-translate boundary) is served as runs too:
		// an editor anchors a mark at run positions, which the flat text
		// cannot give it.
		if len(srcRuns) > 1 {
			bi.SourceRuns = srcRuns
		}
		return
	}

	bi.HasInlineCodes = true
	bi.SourceRuns = srcRuns

	bi.TargetsRuns = make(map[string][]model.Run, len(targetLocales))
	for _, locale := range targetLocales {
		runs := block.TargetRuns(model.LocaleID(locale))
		if len(runs) == 0 {
			continue
		}
		bi.TargetsRuns[locale] = runs
	}
}

// enrichBlockEntities extracts entity annotations from a block's entity overlay
// (positional spans: span.Range is the position, span.ID the identity).
func enrichBlockEntities(bi *BlockInfoResponse, block *model.Block) {
	f := block.OverlayOf(model.OverlayEntity)
	if f == nil {
		return
	}
	src, _ := block.Edition(model.EditionKey{})
	for _, span := range f.Spans {
		a, ok := span.Value.(*model.EntityAnnotation)
		if !ok {
			continue
		}
		start, end := span.Range.ByteSpan(src.Runs)
		bi.Entities = append(bi.Entities, EntityInfoResponse{
			Key:    span.ID,
			Text:   a.Text,
			Type:   string(a.Type),
			Start:  start,
			End:    end,
			DNT:    a.DNT,
			Source: string(a.Source),
			Locale: string(a.Locale),
		})
	}
}

// storedBlocksToParts wraps stored blocks as Part objects for tool processing.
func storedBlocksToParts(storedBlocks []*venue.StoredBlock) []*model.Part {
	parts := make([]*model.Part, 0, len(storedBlocks))
	for _, sb := range storedBlocks {
		parts = append(parts, &model.Part{
			Type:     model.PartBlock,
			Resource: sb.Block,
		})
	}
	return parts
}

// partsToBlocks extracts model.Block objects from a Part slice.
func partsToBlocks(parts []*model.Part) []*model.Block {
	var blocks []*model.Block
	for _, pt := range parts {
		if pt.Type != model.PartBlock {
			continue
		}
		if block, ok := pt.Resource.(*model.Block); ok {
			blocks = append(blocks, block)
		}
	}
	return blocks
}

func editorComputeStats(parts []*model.Part, targetLocale string) *TranslationStatsResponse {
	stats := &TranslationStatsResponse{}
	for _, pt := range parts {
		if pt.Type != model.PartBlock {
			continue
		}
		block, ok := pt.Resource.(*model.Block)
		if !ok || !block.Translatable {
			continue
		}
		stats.TotalBlocks++
		stats.WordCount += model.CountWords(block.SourceText())
		if block.TargetText(model.LocaleID(targetLocale)) != "" {
			stats.TranslatedBlocks++
		}
	}
	return stats
}

func editorCreateProvider(provType, apiKey, modelName string) (aiprovider.LLMProvider, error) {
	return credentials.NewProviderFromConfig(credentials.ProviderConfig{
		ProviderType: provType,
		Model:        modelName,
	}, apiKey)
}

// platformProviderConfig returns the server's configured platform AI backend for
// the synchronous editor platform path, mirroring the worker's BOWRAIN_PLATFORM_*
// selection so interactive and async translation resolve the same upstream. The
// zero value (Provider == "") means no platform provider is configured.
//
// Values are read from the instance-wide platform_config service (ctrl-managed),
// which falls back to the BOWRAIN_PLATFORM_* env bootstrap defaults when unset,
// so an admin switching provider/model in ctrl takes effect on the next request
// without a redeploy, while an un-provisioned instance behaves exactly as before.
// The API key comes from the environment through jobs.PlatformAPIKey, the same
// resolution the worker uses, so a keyed provider (openai) works on both paths.
func (s *Server) platformProviderConfig() jobs.PlatformProviderConfig {
	provider := s.PlatformConfig.AIProvider()
	return jobs.PlatformProviderConfig{
		Provider: provider,
		APIKey:   jobs.PlatformAPIKey(provider),
		Model:    s.PlatformConfig.AIDefaultModel(),
		BaseURL:  s.PlatformConfig.AIBaseURL(),
	}
}

// platformProviderConfigForWorkspace is platformProviderConfig with the
// workspace's customer-chosen model applied when the admin has opened model
// choice to customers. The provider and base URL stay platform-owned; only the
// model may vary per workspace, and only to a model the admin has enabled. Any
// lookup failure or ineligible selection silently falls back to the platform
// default, so translation never breaks on a stale or disallowed preference.
func (s *Server) platformProviderConfigForWorkspace(ctx context.Context, wsID string) jobs.PlatformProviderConfig {
	cfg := s.platformProviderConfig()
	if wsID == "" || s.AuthStore == nil || !s.PlatformConfig.AICustomerChoice() {
		return cfg
	}
	w, err := s.AuthStore.GetWorkspace(ctx, wsID)
	if err != nil || w == nil {
		return cfg
	}
	cfg.Model = s.PlatformConfig.ResolveWorkspaceModel(w.PreferredModel)
	return cfg
}

// editorEntryToInfo projects a multilingual Entry onto a bilingual
// response view for the requested (src, tgt) locale pair. When the source
// is empty, it falls back to the entry's HintSrcLang. When the target is
// empty, it picks any other variant on the entry.
func editorEntryToInfo(e memory.Entry, sourceLocale, targetLocale string) MemoryEntryInfoResponse {
	srcLoc := model.LocaleID(sourceLocale)
	tgtLoc := model.LocaleID(targetLocale)
	if srcLoc == "" && e.HintSrcLang != "" {
		srcLoc = e.HintSrcLang
	}
	if tgtLoc == "" {
		for loc := range e.Variants {
			if loc != srcLoc {
				tgtLoc = loc
				break
			}
		}
	}
	return MemoryEntryInfoResponse{
		ID:             e.ID,
		Source:         e.VariantText(srcLoc),
		Target:         e.VariantText(tgtLoc),
		SourceLanguage: string(srcLoc),
		TargetLanguage: string(tgtLoc),
		ProjectID:      e.ProjectID,
		UpdatedAt:      e.UpdatedAt.Format(time.RFC3339),
	}
}

func editorConceptToInfo(c termtypes.Concept) ConceptInfoResponse {
	projects := termscope.Projects(c)
	projectID := c.ProjectID
	if len(projects) == 1 {
		projectID = projects[0]
	}
	return ConceptInfoResponse{
		ID:             c.ID,
		ProjectID:      projectID,
		Projects:       projects,
		Domain:         c.Domain,
		Definition:     c.Definition,
		DoNotTranslate: c.DoNotTranslate,
		Advisory:       c.Advisory,
		Source:         c.Source,
		Terms:          venue.TermInfos(c.Terms),
		Properties:     c.Properties,
		CreatedAt:      c.CreatedAt.Format(time.RFC3339),
		UpdatedAt:      c.UpdatedAt.Format(time.RFC3339),
	}
}

// ---------------------------------------------------------------------------
// Translation Dashboard Stats
// ---------------------------------------------------------------------------

const (
	dashboardCacheTTL = 30 * time.Second
	// dashboardPendingTTL is how long a result is kept while a pass still
	// judges the project's translations.
	dashboardPendingTTL = 5 * time.Second
)

// dashboardCacheEntry holds a cached dashboard stats result.
type dashboardCacheEntry struct {
	stats     *store.TranslationDashboardStats
	expiresAt time.Time
}

// dashboardKey names one stream's dashboard in the cache.
type dashboardKey struct{ workspace, project, stream string }

// dashboardCacheKey returns the cache key for a project/stream combination.
func dashboardCacheKey(workspaceID, projectID, stream string) dashboardKey {
	return dashboardKey{workspaceID, projectID, stream}
}

// invalidateDashboardCache clears the dashboard cache for a project.
func (s *Server) invalidateDashboardCache(workspaceID, projectID string) {
	s.dropDashboards(func(k dashboardKey, _ *dashboardCacheEntry) bool {
		return k.workspace == workspaceID && k.project == projectID
	})
}

// dropDashboards removes the cached dashboards drop answers true for.
func (s *Server) dropDashboards(drop func(dashboardKey, *dashboardCacheEntry) bool) {
	s.dashboardCache.Range(func(key, value any) bool {
		if drop(key.(dashboardKey), value.(*dashboardCacheEntry)) {
			s.dashboardCache.Delete(key)
		}
		return true
	})
}

// editorGetDashboardStats computes aggregated translation stats for a project.
// Uses GetBlockStats for a lightweight single-query approach that avoids full
// block deserialization (no Span objects, Properties, or Annotations).
func editorGetDashboardStats(ctx context.Context, cs store.ContentStore, proj *store.Project, stream string) (*store.TranslationDashboardStats, error) {
	items, err := cs.ListItems(ctx, proj.ID, stream)
	if err != nil {
		return nil, fmt.Errorf("list items: %w", err)
	}

	colls, _ := cs.ListCollections(ctx, proj.ID, stream)
	collMap := make(map[string]*store.Collection, len(colls)) // id → row
	for _, c := range colls {
		collMap[c.ID] = c
	}

	// Build item metadata lookup.
	type itemMeta struct {
		id           string
		format       string
		collectionID string
	}
	itemLookup := make(map[string]*itemMeta, len(items))
	for _, item := range items {
		itemLookup[item.Name] = &itemMeta{
			id:           item.ID,
			format:       item.Format,
			collectionID: item.CollectionID,
		}
	}

	targetLocales := make([]string, len(proj.TargetLanguages))
	for i, l := range proj.TargetLanguages {
		targetLocales[i] = string(l)
	}
	targetLocaleSet := make(map[string]bool, len(targetLocales))
	for _, l := range targetLocales {
		targetLocaleSet[l] = true
	}

	// Single lightweight query, no full block deserialization.
	blockStats, err := cs.GetBlockStats(ctx, proj.ID, stream)
	if err != nil {
		return nil, fmt.Errorf("get block stats: %w", err)
	}

	// Aggregators
	totalBlocks := len(blockStats)
	translatableBlocks := 0
	totalSourceWords := 0

	type localeAgg struct {
		translatedBlocks int
		totalBlocks      int
		translatedWords  int
		totalWords       int
		approvedBlocks   int
	}
	newLocaleAggs := func() map[string]*localeAgg {
		m := make(map[string]*localeAgg, len(targetLocales))
		for _, l := range targetLocales {
			m[l] = &localeAgg{}
		}
		return m
	}

	globalLocaleAggs := newLocaleAggs()

	// Per-item aggregation
	type itemAgg struct {
		blockCount int
		wordCount  int
		locales    map[string]*localeAgg
	}
	itemAggs := make(map[string]*itemAgg, len(items))

	// Per-collection aggregation
	type collAgg struct {
		itemSet    map[string]bool
		blockCount int
		wordCount  int
		locales    map[string]*localeAgg
	}
	collAggs := map[string]*collAgg{}

	for _, bs := range blockStats {
		if !bs.Translatable {
			continue
		}
		// A source-only collection's content has no target language, so it
		// owes no translation and counts toward no coverage.
		if im := itemLookup[bs.ItemName]; im != nil && collMap[im.collectionID].SourceOnly() {
			continue
		}
		translatableBlocks++
		wc := bs.SourceWords
		totalSourceWords += wc

		// Per-item accumulation
		ia, ok := itemAggs[bs.ItemName]
		if !ok {
			ia = &itemAgg{locales: newLocaleAggs()}
			itemAggs[bs.ItemName] = ia
		}
		ia.blockCount++
		ia.wordCount += wc

		// Build sets of translated / review-approved locales for this block
		translatedSet := make(map[string]bool, len(bs.TargetLocales))
		for _, l := range bs.TargetLocales {
			translatedSet[l] = true
		}
		approvedSet := make(map[string]bool, len(bs.ApprovedLocales))
		for _, l := range bs.ApprovedLocales {
			approvedSet[l] = true
		}

		for _, locale := range targetLocales {
			gla := globalLocaleAggs[locale]
			ila := ia.locales[locale]
			gla.totalBlocks++
			gla.totalWords += wc
			ila.totalBlocks++
			ila.totalWords += wc

			if translatedSet[locale] {
				gla.translatedBlocks++
				gla.translatedWords += wc
				ila.translatedBlocks++
				ila.translatedWords += wc
			}
			if approvedSet[locale] {
				gla.approvedBlocks++
				ila.approvedBlocks++
			}
		}

		// Per-collection accumulation
		meta := itemLookup[bs.ItemName]
		if meta == nil {
			continue
		}
		cid := meta.collectionID
		ca, ok := collAggs[cid]
		if !ok {
			ca = &collAgg{itemSet: map[string]bool{}, locales: newLocaleAggs()}
			collAggs[cid] = ca
		}
		ca.itemSet[bs.ItemName] = true
		ca.blockCount++
		ca.wordCount += wc
		for _, locale := range targetLocales {
			cla := ca.locales[locale]
			cla.totalBlocks++
			cla.totalWords += wc
			if translatedSet[locale] {
				cla.translatedBlocks++
				cla.translatedWords += wc
			}
			if approvedSet[locale] {
				cla.approvedBlocks++
			}
		}
	}

	// Build per-item stats (preserve item order from ListItems).
	itemStats := make([]store.ItemTranslationStats, 0, len(items))
	for _, item := range items {
		ia := itemAggs[item.Name]
		itemLocales := make([]store.LocaleTranslationStats, 0, len(targetLocales))
		for _, l := range targetLocales {
			var ila *localeAgg
			if ia != nil {
				ila = ia.locales[l]
			}
			if ila == nil {
				ila = &localeAgg{}
			}
			pct := 0.0
			if ila.totalWords > 0 {
				pct = float64(ila.translatedWords) / float64(ila.totalWords) * 100
			}
			itemLocales = append(itemLocales, store.LocaleTranslationStats{
				Locale:           l,
				DisplayName:      locale.DisplayName(model.LocaleID(l)),
				TranslatedBlocks: ila.translatedBlocks,
				TotalBlocks:      ila.totalBlocks,
				TranslatedWords:  ila.translatedWords,
				TotalWords:       ila.totalWords,
				Percentage:       pct,
				ApprovedBlocks:   ila.approvedBlocks,
			})
		}
		bc, wc := 0, 0
		if ia != nil {
			bc, wc = ia.blockCount, ia.wordCount
		}
		collName := ""
		if c := collMap[item.CollectionID]; c != nil {
			collName = c.Name
		}
		itemStats = append(itemStats, store.ItemTranslationStats{
			ItemName:       item.Name,
			ItemID:         item.ID,
			Format:         item.Format,
			SourcePath:     item.Properties[store.ItemPropSourcePath],
			CollectionID:   item.CollectionID,
			CollectionName: collName,
			BlockCount:     bc,
			WordCount:      wc,
			Locales:        itemLocales,
		})
	}

	// Build global locale stats.
	localeStats := make([]store.LocaleTranslationStats, 0, len(targetLocales))
	for _, l := range targetLocales {
		la := globalLocaleAggs[l]
		pct := 0.0
		if la.totalWords > 0 {
			pct = float64(la.translatedWords) / float64(la.totalWords) * 100
		}
		localeStats = append(localeStats, store.LocaleTranslationStats{
			Locale:           l,
			DisplayName:      locale.DisplayName(model.LocaleID(l)),
			TranslatedBlocks: la.translatedBlocks,
			TotalBlocks:      la.totalBlocks,
			TranslatedWords:  la.translatedWords,
			TotalWords:       la.totalWords,
			Percentage:       pct,
			ApprovedBlocks:   la.approvedBlocks,
		})
	}

	// Build collection stats.
	collStats := make([]store.CollectionTranslationStats, 0, len(collAggs))
	for cid, ca := range collAggs {
		cls := make([]store.LocaleTranslationStats, 0, len(targetLocales))
		for _, l := range targetLocales {
			cla := ca.locales[l]
			pct := 0.0
			if cla.totalWords > 0 {
				pct = float64(cla.translatedWords) / float64(cla.totalWords) * 100
			}
			cls = append(cls, store.LocaleTranslationStats{
				Locale:           l,
				DisplayName:      locale.DisplayName(model.LocaleID(l)),
				TranslatedBlocks: cla.translatedBlocks,
				TotalBlocks:      cla.totalBlocks,
				TranslatedWords:  cla.translatedWords,
				TotalWords:       cla.totalWords,
				Percentage:       pct,
				ApprovedBlocks:   cla.approvedBlocks,
			})
		}
		stat := store.CollectionTranslationStats{
			CollectionID: cid,
			ItemCount:    len(ca.itemSet),
			BlockCount:   ca.blockCount,
			WordCount:    ca.wordCount,
			Locales:      cls,
		}
		// Items belonging to no collection aggregate under the ungrouped
		// bucket: the empty collection id, flagged so a consumer can label and
		// place it deliberately rather than inferring it from an empty string.
		if cid == "" {
			stat.Ungrouped = true
		}
		// Channel and coordinates are projected from the collection row the
		// context push wrote. A bucket whose id names no row (an item pointing
		// at a deleted collection) carries neither.
		if c := collMap[cid]; c != nil {
			stat.CollectionName = c.Name
			stat.Channel = c.ConnectorConfig[coreprofile.PropertyChannel]
			stat.Coordinates = maps.Clone(c.Context)
			stat.PreviewKind = c.PreviewKind
			stat.PreviewURL = c.PreviewURL
		}
		collStats = append(collStats, stat)
	}
	// collAggs is a map, so order it before it reaches the wire: by collection
	// name, falling back to the id for a bucket whose collection row is gone,
	// with the ungrouped bucket last.
	collSortKey := func(c store.CollectionTranslationStats) string {
		if c.CollectionName == "" {
			return strings.ToLower(c.CollectionID)
		}
		return strings.ToLower(c.CollectionName)
	}
	sort.SliceStable(collStats, func(i, j int) bool {
		a, b := collStats[i], collStats[j]
		if a.Ungrouped != b.Ungrouped {
			return b.Ungrouped
		}
		if ka, kb := collSortKey(a), collSortKey(b); ka != kb {
			return ka < kb
		}
		return a.CollectionID < b.CollectionID
	})

	return &store.TranslationDashboardStats{
		LocaleStats:        localeStats,
		ItemStats:          itemStats,
		ItemTotal:          len(itemStats),
		CollectionStats:    collStats,
		TotalBlocks:        totalBlocks,
		TranslatableBlocks: translatableBlocks,
		TotalSourceWords:   totalSourceWords,
	}, nil
}

// dashboardItemSortKey returns the sortable value(s) for one item under the
// given column: name (case-insensitive), words (word_count), or completion
// (average percentage across the project's target locales, the same average
// the file-progress table displays).
func dashboardItemCompletion(it store.ItemTranslationStats) float64 {
	if len(it.Locales) == 0 {
		return 0
	}
	sum := 0.0
	for _, l := range it.Locales {
		sum += l.Percentage
	}
	return sum / float64(len(it.Locales))
}

// sortDashboardItems sorts a copy-safe slice of item stats by the requested
// column and direction. Ties fall back to the item name so paging is stable.
func sortDashboardItems(items []store.ItemTranslationStats, field, dir string) {
	desc := dir == "desc"
	less := func(a, b store.ItemTranslationStats) bool {
		switch field {
		case "words":
			if a.WordCount != b.WordCount {
				return a.WordCount < b.WordCount
			}
		case "completion":
			ca, cb := dashboardItemCompletion(a), dashboardItemCompletion(b)
			if ca != cb {
				return ca < cb
			}
		}
		return strings.ToLower(a.ItemName) < strings.ToLower(b.ItemName)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if desc {
			return less(items[j], items[i])
		}
		return less(items[i], items[j])
	})
}

// dashboardItemWindow is the item-list request a dashboard read carries: which
// collection's items are wanted, then how that list is ordered and sliced. The
// zero value asks for every item in ListItems order, the legacy response.
type dashboardItemWindow struct {
	// collectionID scopes the list to one collection. Empty means every item;
	// the items belonging to no collection are asked for with ungrouped.
	collectionID string
	// ungrouped scopes the list to the items belonging to no collection, the
	// same bucket CollectionStats marks with Ungrouped. A collection id can
	// never select it, because that bucket's id is the empty string.
	ungrouped bool
	limit     int
	offset    int
	sortField string
	dir       string
}

// scoped reports whether the window narrows the item list to one collection.
func (w dashboardItemWindow) scoped() bool { return w.collectionID != "" || w.ungrouped }

// itemInScope reports whether one item belongs to the collection the window
// names.
func (w dashboardItemWindow) itemInScope(it store.ItemTranslationStats) bool {
	if w.ungrouped {
		return it.CollectionID == ""
	}
	return it.CollectionID == w.collectionID
}

// itemDisplayPath is the path an item READS as: the file it was extracted from
// when it is a generated catalog, otherwise the item itself.
//
// Mirrors itemDisplayPath in the UI's collections/itemBase.ts. Both surfaces
// show the same path, so both must trim the same one, a base computed over
// item names prefixes none of the source paths shown beside them, and every row
// would read whole.
func itemDisplayPath(it store.ItemTranslationStats) string {
	if it.SourcePath != "" {
		return it.SourcePath
	}
	return it.ItemName
}

// commonItemBase returns the directory prefix every item's displayed path
// shares, with a trailing slash, or "" when they share none.
//
// Whole segments only: "docs/api" and "docs/apps" share "docs/", not "docs/ap".
// A single item contributes its own directory, which is what makes a one-file
// collection read as the file rather than as the path to it.
func commonItemBase(items []store.ItemTranslationStats) string {
	if len(items) == 0 {
		return ""
	}
	dirOf := func(name string) []string {
		name = strings.TrimPrefix(filepath.ToSlash(name), "/")
		segs := strings.Split(name, "/")
		return segs[:len(segs)-1] // drop the file's own name
	}
	shared := dirOf(itemDisplayPath(items[0]))
	for _, it := range items[1:] {
		if len(shared) == 0 {
			return ""
		}
		segs := dirOf(itemDisplayPath(it))
		if len(segs) < len(shared) {
			shared = shared[:len(segs)]
		}
		for i := range shared {
			if segs[i] != shared[i] {
				shared = shared[:i]
				break
			}
		}
	}
	if len(shared) == 0 {
		return ""
	}
	return strings.Join(shared, "/") + "/"
}

// pageDashboardStats returns a shallow copy of stats with ItemStats filtered to
// the window's collection, sorted, and sliced to the requested page. The input
// (typically the cached full result) is never mutated. An unscoped window with
// no limit and no sort keeps the legacy full, ListItems-ordered response.
//
// ItemTotal follows the filter: a scoped read reports how many items the
// collection holds, so a paged consumer's "N of M" counts the list it is
// actually paging. An unscoped read leaves the project-wide total alone.
func pageDashboardStats(stats *store.TranslationDashboardStats, w dashboardItemWindow) *store.TranslationDashboardStats {
	if w.limit <= 0 && w.sortField == "" && !w.scoped() {
		resp := *stats
		resp.ItemBase = commonItemBase(stats.ItemStats)
		return &resp
	}
	resp := *stats
	items := make([]store.ItemTranslationStats, 0, len(stats.ItemStats))
	for _, it := range stats.ItemStats {
		if w.scoped() && !w.itemInScope(it) {
			continue
		}
		items = append(items, it)
	}
	if w.scoped() {
		resp.ItemTotal = len(items)
	}
	// Over the filtered list, before it is sliced: the base names the scope, so
	// it must not change when the reader asks for the next page of that scope.
	resp.ItemBase = commonItemBase(items)
	limit, offset, sortField, dir := w.limit, w.offset, w.sortField, w.dir
	if sortField == "" {
		sortField = "name"
	}
	sortDashboardItems(items, sortField, dir)
	if offset < 0 {
		offset = 0
	}
	if offset > len(items) {
		offset = len(items)
	}
	items = items[offset:]
	if limit > 0 && limit < len(items) {
		items = items[:limit]
	}
	resp.ItemStats = items
	return &resp
}
