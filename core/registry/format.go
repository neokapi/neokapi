package registry

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/neokapi/neokapi/core/config"
	"github.com/neokapi/neokapi/core/format"
	"github.com/neokapi/neokapi/core/format/schema"
)

// ErrUnknownFormat reports that no reader or writer is registered under a name.
//
// It is a sentinel because the answer is not always "the recipe is wrong". A
// format can be supplied by a plugin, so the same recipe reads on a machine
// that has the plugin and does not on one that doesn't. A project-wide
// walk should then say which collection it could not open rather than abort over
// a missing optional dependency. Callers that need to tell "unknown format" from
// "the file is broken" match this with errors.Is; nothing should match the
// message text.
var ErrUnknownFormat = errors.New("unknown format")

// FormatFamily classifies a format by the shape of the content it carries.
//
// The eight classes are the ones core/formats/constructs.yaml already scores
// the Vocabulary maturity axis against, and per-format vocabulary.yaml files
// declare their own `family:` against the same list. This type is the runtime
// half of that taxonomy: a surface asks the registry what shape a format has
// instead of keeping its own list of format ids, which is how a preview pane
// came to carry a hand-maintained set of "formats that look like a catalog".
//
// The list is change-controlled. Adding a class here means adding it to
// constructs.yaml's `families` and to every construct's
// `default_expressibility` map in the same, separate commit.
type FormatFamily string

const (
	// FamilyRichMarkup is marked-up text with native inline styling and block
	// structure (HTML, Markdown, MDX, EPUB, KBF).
	FamilyRichMarkup FormatFamily = "rich-markup"
	// FamilyOfficeDoc is a word-processor or DTP document with styled runs,
	// structural styles and review features (OOXML, ODF).
	FamilyOfficeDoc FormatFamily = "office-doc"
	// FamilyBilingualInterchange is a translation-interchange format built
	// around source/target pairs and typed inline codes (XLIFF, TMX, Qt TS).
	FamilyBilingualInterchange FormatFamily = "bilingual-interchange"
	// FamilyCatalogKeyValue is a string-resource catalog keyed by identifier:
	// values are messages, possibly with placeholders and plural machinery
	// (JSON, YAML, properties, PO, ARB, …). A reading surface can show one as a
	// key table because every unit has a key path.
	FamilyCatalogKeyValue FormatFamily = "catalog-keyvalue"
	// FamilySubtitleTimedText is timed text: cues with timing and limited
	// inline styling (SRT, WebVTT).
	FamilySubtitleTimedText FormatFamily = "subtitle-timedtext"
	// FamilyPlainText is unmarked text whose structure is lines and paragraphs.
	FamilyPlainText FormatFamily = "plain-text"
	// FamilyDataConfig is a structured data or configuration carrier whose
	// translatable strings sit in cells and fields, with the semantics in the
	// surrounding structure (CSV, TSV, XML).
	FamilyDataConfig FormatFamily = "data-config"
	// FamilyBinaryReadOnly is a binary or render-oriented carrier: media assets
	// and containers, whose bytes travel through kapi rather than their text.
	FamilyBinaryReadOnly FormatFamily = "binary-readonly"
)

// FormatFamilies lists every family, in the order core/formats/constructs.yaml
// declares them.
var FormatFamilies = []FormatFamily{
	FamilyRichMarkup,
	FamilyOfficeDoc,
	FamilyBilingualInterchange,
	FamilyCatalogKeyValue,
	FamilySubtitleTimedText,
	FamilyPlainText,
	FamilyDataConfig,
	FamilyBinaryReadOnly,
}

// ValidFormatFamily reports whether f is one of the eight declared families.
func ValidFormatFamily(f FormatFamily) bool {
	return slices.Contains(FormatFamilies, f)
}

// FormatReaderFactory creates a new DataFormatReader instance.
type FormatReaderFactory func() format.DataFormatReader

// FormatWriterFactory creates a new DataFormatWriter instance.
type FormatWriterFactory func() format.DataFormatWriter

// FormatInfo describes a registered format with its metadata.
type FormatInfo struct {
	Name        FormatID `json:"name"`
	DisplayName string   `json:"display_name"`
	MimeTypes   []string `json:"mime_types,omitempty"`
	Extensions  []string `json:"extensions,omitempty"`
	HasReader   bool     `json:"has_reader"`
	HasWriter   bool     `json:"has_writer"`
	// Family is the content shape this format carries (see FormatFamily).
	// Built-ins declare it in core/formats/families.go; plugin formats declare
	// it in their manifest. A surface reads it to choose how to render a
	// document without knowing any format ids.
	Family FormatFamily `json:"family,omitempty"`
	// Generative reports that the writer can serialize a complete document from
	// the content model alone (no source skeleton), so the format is a valid
	// cross-format conversion target. Declarative: for built-ins it is probed
	// once from the writer's GenerativeWriter capability at registration; for
	// plugin formats it comes from the cached manifest ("generative" capability),
	// never by loading the plugin. Meaningful only when HasWriter is true.
	Generative bool `json:"generative,omitempty"`
	// Interchange reports a bilingual translation-interchange format (XLIFF, PO,
	// TMX, …). These belong to the extract→translate→merge loop and are excluded
	// as `convert` targets. Declarative, like Generative.
	Interchange bool `json:"interchange,omitempty"`
	// Multilingual reports that one file of the format holds a text in every
	// language (TMX, an Xcode string catalog), and that its writer adds a
	// language beside the others. Declarative, like Generative.
	Multilingual bool `json:"multilingual,omitempty"`
	// Editable reports that kapi can faithfully write this format back after an
	// edit: it has both a reader and a writer and is not a bilingual interchange
	// format. This is the set of formats a caller-supplied content edit
	// (`kapi apply` / `kapi rewrite --edits`) can target, INCLUDING binary
	// (DOCX/PPTX/…) whose round-trip is what makes editing them safe. Derived from
	// HasReader/HasWriter/Interchange when infos are read.
	Editable bool `json:"editable"`
	// RoundTrip reports that the writer reconstructs the document from a skeleton,
	// so an edit changes only the edited text and everything else is reproduced
	// byte-for-byte. Probed once from the built-in writer's SkeletonStoreConsumer
	// capability at registration (declarative, like Generative/Interchange).
	RoundTrip bool `json:"round_trip,omitempty"`
	// InlineAnnotations names the annotation types this writer draws into the
	// document as inline marks (a term as an XLIFF <mrk>, an HTML <span>).
	// Empty means the format carries none and every annotation stays stand-off.
	// Declarative, like Generative: probed once from the writer's
	// InlineAnnotationWriter capability at registration for built-ins, and from
	// the cached manifest for plugin formats. It is the ceiling a recipe
	// narrows, never the floor it raises.
	InlineAnnotations []string `json:"inline_annotations,omitempty"`
	// EditCapabilities is what the registered writer can write beyond
	// replaying what its reader read: the attributes of a code set_attribute
	// may change, the vocabulary types mark may create, and its structural and
	// native operations. Declarative, like Generative: probed once from a
	// built-in writer's AttrWriter, CodeSynthesizer, StructureEditor and
	// NativeEditor capabilities when it is registered, and set from the cached
	// manifest by SetEditCapabilities when a plugin's writer is. The change
	// service applies those operations only where this declares them.
	EditCapabilities format.EditCapabilities `json:"edit_capabilities,omitzero"`
	Source           string                  `json:"source"`   // SourceBuiltIn or plugin name
	Priority         int                     `json:"priority"` // higher = preferred when multiple formats match
}

// computeEditable derives the Editable flag from the format's capabilities: a
// readable, writable, non-interchange format is one kapi can edit in place.
func (f *FormatInfo) computeEditable() {
	f.Editable = f.HasReader && f.HasWriter && !f.Interchange
}

// HoldsTranslations reports whether a file of the format holds translations
// beside its text: into one language, or into every language.
func (f *FormatInfo) HoldsTranslations() bool { return f.Interchange || f.Multilingual }

// FormatRegistry manages available DataFormats and their configurations.
type FormatRegistry struct {
	mu       sync.RWMutex
	readers  map[FormatID]FormatReaderFactory
	writers  map[FormatID]FormatWriterFactory
	infos    map[FormatID]*FormatInfo
	aliases  map[FormatID]FormatID // alias id → canonical id
	detector *format.Detector

	// onMiss is called at most once per registered callback when
	// NewReader/NewWriter fails to find a format. It allows lazy-loading of
	// plugin formats (e.g., starting bridge processes) only when a non-built-in
	// format is actually needed.
	//
	// onMissMu serializes triggerOnMiss so that concurrent callers block until
	// the in-flight callback completes (the callback typically registers
	// formats, so it must run without holding mu to avoid self-deadlock). The
	// onMiss func itself is read under mu. onMissLoaded, guarded by onMissMu,
	// records whether the current callback has already fired. SetOnMiss resets
	// it under both locks so a freshly registered callback may fire once.
	onMiss       func()
	onMissMu     sync.Mutex
	onMissLoaded bool

	// onUse is called with the id of a format that is read or written (SetOnUse).
	onUse func(name FormatID, write bool)

	// engineOverride is the engine the host forces for every detection (the
	// --engine flag) and defaultEngine the one it configured as the default
	// (formats.engine), both as registry sources. See Resolve for where each
	// ranks.
	engineOverride string
	defaultEngine  string
}

// NewFormatRegistry creates a new FormatRegistry.
func NewFormatRegistry() *FormatRegistry {
	return &FormatRegistry{
		readers:  make(map[FormatID]FormatReaderFactory),
		writers:  make(map[FormatID]FormatWriterFactory),
		infos:    make(map[FormatID]*FormatInfo),
		aliases:  make(map[FormatID]FormatID),
		detector: format.NewDetector(),
	}
}

// SetOnMiss registers a callback invoked once when NewReader or NewWriter
// cannot find a format among currently registered factories. This is used
// to lazily load bridge plugins only when a non-built-in format is needed.
func (r *FormatRegistry) SetOnMiss(fn func()) {
	// Take onMissMu before mu to match triggerOnMiss's lock order and avoid a
	// deadlock with an in-flight callback.
	r.onMissMu.Lock()
	defer r.onMissMu.Unlock()
	r.mu.Lock()
	r.onMiss = fn
	r.mu.Unlock()
	r.onMissLoaded = false
}

// SetOnUse registers a callback that gets the canonical id of each format that
// is read or written: when NewReader returns a reader, and when a writer from
// NewWriter gets its output (format.OutputObservable). It covers the formats
// inside a container too. It may be called from several goroutines at once.
func (r *FormatRegistry) SetOnUse(fn func(name FormatID, write bool)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onUse = fn
}

// used calls the onUse callback, if there is one.
func (r *FormatRegistry) used(name FormatID, write bool) {
	r.mu.RLock()
	fn := r.onUse
	r.mu.RUnlock()
	if fn != nil {
		fn(r.resolveAlias(name), write)
	}
}

// observed reports the use of w once it gets an output.
func (r *FormatRegistry) observed(name FormatID, w format.DataFormatWriter) format.DataFormatWriter {
	if o, ok := w.(format.OutputObservable); ok {
		o.OnOutput(func() { r.used(name, true) })
	}
	return w
}

// triggerOnMiss calls the onMiss callback if one is set and has not yet fired
// for the current registration. It returns true when a callback is registered
// (whether or not it fired this call), so callers know a lazy-load path exists
// and a retry is worthwhile.
//
// onMissMu serializes the whole operation, so concurrent callers block until
// any in-flight callback completes. Lazy-loaded formats are then available
// before a caller retries the lookup, and each registered callback fires at
// most once. The callback itself runs without holding
// mu, because it typically calls back into RegisterReader/RegisterWriter (which
// take mu) to register the newly loaded formats.
func (r *FormatRegistry) triggerOnMiss() bool {
	r.onMissMu.Lock()
	defer r.onMissMu.Unlock()

	r.mu.RLock()
	fn := r.onMiss
	r.mu.RUnlock()

	if fn == nil {
		return false
	}
	if !r.onMissLoaded {
		r.onMissLoaded = true
		fn()
	}
	return true
}

// RegisterReader registers a DataFormatReader factory with static metadata.
// The signature and display name are provided directly. No reader instance
// is created during registration, which keeps startup fast.
func (r *FormatRegistry) RegisterReader(name FormatID, factory FormatReaderFactory, sig format.FormatSignature, displayName string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.readers[name] = factory

	r.detector.Register(string(name), sig)

	info := r.getOrCreateInfo(name)
	info.HasReader = true
	info.DisplayName = displayName
	if len(sig.MIMETypes) > 0 {
		info.MimeTypes = sig.MIMETypes
	}
	if len(sig.Extensions) > 0 {
		info.Extensions = sig.Extensions
	}
	if info.Priority != 0 {
		r.detector.SetPriority(string(name), info.Priority)
	} else {
		info.Priority = format.DefaultBuiltInPriority
	}
}

// RegisterWriter registers a DataFormatWriter factory.
func (r *FormatRegistry) RegisterWriter(name FormatID, factory FormatWriterFactory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writers[name] = factory

	info := r.getOrCreateInfo(name)
	info.HasWriter = true

	// Probe the capabilities the writer declares, for a built-in format only.
	// Its writer is cheap to construct and has no side effects. A plugin
	// format's factory dispatches to a daemon, and its capabilities come from
	// the cached manifest (RegisterFormatInfo), so no plugin is loaded here.
	if info.Source == "" || info.Source == SourceBuiltIn {
		w := factory()
		if gw, ok := w.(format.GenerativeWriter); ok {
			info.Generative = gw.Generative()
		}
		if iw, ok := w.(format.InterchangeWriter); ok {
			info.Interchange = iw.IsInterchange()
		}
		if mw, ok := w.(format.MultilingualWriter); ok {
			info.Multilingual = mw.IsMultilingual()
		}
		// A writer that consumes a skeleton store reconstructs the document
		// byte-for-byte around the edited text, which makes it safe to edit a
		// binary format (DOCX, PPTX).
		if _, ok := w.(format.SkeletonStoreConsumer); ok {
			info.RoundTrip = true
		}
		// What the writer can draw inline. A format that declares nothing keeps
		// its annotations stand-off.
		if aw, ok := w.(format.InlineAnnotationWriter); ok {
			info.InlineAnnotations = aw.InlineAnnotations()
		}
		// What the writer can write beyond its skeleton: attributes, new
		// codes, structural and native operations.
		info.EditCapabilities = format.ProbeEditCapabilities(w)
		return
	}
	// A plugin's writer replaces whatever writer the format had, so a
	// built-in's declaration no longer describes it. The plugin's own
	// declaration follows from its manifest (SetEditCapabilities).
	info.EditCapabilities = format.EditCapabilities{}
}

// SetEditCapabilities records what the format's registered writer can write
// beyond its skeleton, replacing any earlier declaration, an empty one
// included. The plugin host calls it with a plugin format's manifest
// declaration once it registers the plugin's writer; a built-in writer's
// declaration is probed by RegisterWriter.
func (r *FormatRegistry) SetEditCapabilities(name FormatID, caps format.EditCapabilities) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.getOrCreateInfo(name).EditCapabilities = caps.Clone()
}

// SetFormatFamily records the content shape a format carries. Built-ins call it
// from core/formats.RegisterFamilies once every reader and writer is in place;
// plugin formats carry their family on the cached manifest and arrive through
// RegisterFormatInfo.
func (r *FormatRegistry) SetFormatFamily(name FormatID, family FormatFamily) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.getOrCreateInfo(name).Family = family
}

// RegisterAlias registers a name-only alias that resolves to a
// canonical format id. Looking up a reader or writer by the alias
// (NewReader / NewWriter / ResolveReader / ResolveWriter / HasReader /
// HasWriter) transparently resolves to the canonical id's factory.
//
// An alias is deliberately *not* a detection signature and gets *no*
// FormatInfo entry: auto-detection (by extension, MIME, or content)
// and `kapi formats` always surface the canonical id, never the alias.
// This is how a renamed format keeps its old `--format <old>` id
// working without polluting the format listing or creating a
// detection conflict between two ids claiming the same extension.
//
// Registering an alias whose name equals the canonical id is a no-op.
func (r *FormatRegistry) RegisterAlias(alias, canonical FormatID) {
	if alias == canonical || alias == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.aliases[alias] = canonical
}

// AliasTarget returns the canonical id an alias resolves to, and
// whether the name is a registered alias.
func (r *FormatRegistry) AliasTarget(alias FormatID) (FormatID, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	canonical, ok := r.aliases[alias]
	return canonical, ok
}

// resolveAlias returns the canonical id for a name. If the name is a
// registered alias it returns the alias target; otherwise it returns
// the name unchanged. Caller must NOT hold the lock.
func (r *FormatRegistry) resolveAlias(name FormatID) FormatID {
	r.mu.RLock()
	canonical, ok := r.aliases[name]
	r.mu.RUnlock()
	if ok {
		return canonical
	}
	return name
}

// RegisterFormatInfo registers format metadata without a reader/writer factory.
// This is used during plugin metadata scanning so that "formats list" can show
// bridge-provided formats before the bridge process is started.
// When the bridge is later loaded, RegisterReader/RegisterWriter will update
// the existing info entry with HasReader/HasWriter = true.
func (r *FormatRegistry) RegisterFormatInfo(name FormatID, info FormatInfo) {
	r.mu.Lock()
	defer r.mu.Unlock()
	existing := r.getOrCreateInfo(name)
	if info.DisplayName != "" {
		existing.DisplayName = info.DisplayName
	}
	if len(info.MimeTypes) > 0 {
		existing.MimeTypes = info.MimeTypes
	}
	if len(info.Extensions) > 0 {
		existing.Extensions = info.Extensions
	}
	if info.Source != "" {
		existing.Source = info.Source
	}
	if info.Priority != 0 {
		existing.Priority = info.Priority
	}
	if info.HasReader {
		existing.HasReader = true
	}
	if info.HasWriter {
		existing.HasWriter = true
	}
	// Generative / Interchange / Multilingual are declared by plugins in the cached manifest;
	// carry them onto the seeded info so the conversion-target query needs no
	// plugin load.
	if info.Generative {
		existing.Generative = true
	}
	if info.Interchange {
		existing.Interchange = true
	}
	if info.Multilingual {
		existing.Multilingual = true
	}
	if info.Family != "" {
		existing.Family = info.Family
	}
	// EditCapabilities describe the registered writer, so they are set with
	// it (RegisterWriter, SetEditCapabilities), never from metadata alone.

	// Register detection signature so bridge/plugin formats participate in
	// DetectByExtension and DetectByMIME from metadata scan time, before
	// the bridge process or plugin is actually loaded.
	if len(existing.Extensions) > 0 || len(existing.MimeTypes) > 0 {
		r.detector.Register(string(name), format.FormatSignature{
			Extensions: existing.Extensions,
			MIMETypes:  existing.MimeTypes,
		})
		// Apply priority: use existing priority if set, otherwise default plugin priority.
		pri := existing.Priority
		if pri == 0 {
			pri = format.DefaultPluginPriority
			existing.Priority = pri
		}
		r.detector.SetPriority(string(name), pri)
	}
}

// SetFormatSource sets the source (provider) for a format. Use "built-in" for
// built-in formats or the plugin name for plugin-provided formats.
// Plugin formats automatically receive DefaultPluginPriority unless a priority
// has already been explicitly set.
func (r *FormatRegistry) SetFormatSource(name FormatID, source string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	info := r.getOrCreateInfo(name)
	info.Source = source

	// Assign default plugin priority if the source is not built-in and no
	// explicit priority has been set (priority is still at default built-in).
	if source != "" && source != SourceBuiltIn && info.Priority == format.DefaultBuiltInPriority {
		info.Priority = format.DefaultPluginPriority
		r.detector.SetPriority(string(name), format.DefaultPluginPriority)
	}
}

// SetFormatPriority sets an explicit priority for the named format. Higher
// values are preferred when multiple formats match the same MIME type or
// extension during detection.
func (r *FormatRegistry) SetFormatPriority(name FormatID, priority int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	info := r.getOrCreateInfo(name)
	info.Priority = priority
	r.detector.SetPriority(string(name), priority)
}

// ResolveFormat finds the best format name for a given MIME type by consulting
// the detector (which considers priorities). Returns an empty string if no
// format matches.
func (r *FormatRegistry) ResolveFormat(mimeType string) FormatID {
	r.mu.RLock()
	defer r.mu.RUnlock()
	name, err := r.detector.DetectByMIME(mimeType)
	if err != nil {
		return ""
	}
	return FormatID(name)
}

// FormatInfos returns metadata for all registered formats, sorted by name.
func (r *FormatRegistry) FormatInfos() []FormatInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]FormatInfo, 0, len(r.infos))
	for _, info := range r.infos {
		cp := *info
		if cp.Source == "" {
			cp.Source = SourceBuiltIn
		}
		cp.computeEditable()
		cp.EditCapabilities = info.EditCapabilities.Clone()
		result = append(result, cp)
	}

	slices.SortFunc(result, func(a, b FormatInfo) int {
		return cmp.Compare(string(a.Name), string(b.Name))
	})
	return result
}

// FormatInfo returns metadata for a specific format, or nil if not found.
func (r *FormatRegistry) FormatInfo(name FormatID) *FormatInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	info, ok := r.infos[name]
	if !ok {
		return nil
	}
	cp := *info
	if cp.Source == "" {
		cp.Source = SourceBuiltIn
	}
	cp.computeEditable()
	cp.EditCapabilities = info.EditCapabilities.Clone()
	return &cp
}

// NamesBlocksByKey reports whether a format names each block by a key of its
// file, as a catalog of strings does (FamilyCatalogKeyValue).
func (r *FormatRegistry) NamesBlocksByKey(name FormatID) bool {
	name = r.resolveAlias(name)
	r.mu.RLock()
	defer r.mu.RUnlock()
	info, ok := r.infos[name]
	return ok && info.Family == FamilyCatalogKeyValue
}

// HoldsEveryLanguage reports whether one file of a format holds a text in every
// language (FormatInfo.Multilingual).
func (r *FormatRegistry) HoldsEveryLanguage(name FormatID) bool {
	name = r.resolveAlias(name)
	r.mu.RLock()
	defer r.mu.RUnlock()
	info, ok := r.infos[name]
	return ok && info.Multilingual
}

// getOrCreateInfo returns the FormatInfo for the given name, creating it if needed.
// Caller must hold the write lock.
func (r *FormatRegistry) getOrCreateInfo(name FormatID) *FormatInfo {
	info, ok := r.infos[name]
	if !ok {
		info = &FormatInfo{Name: name}
		r.infos[name] = info
	}
	return info
}

// DetectOptions parameterizes [FormatRegistry.Detect] and
// [FormatRegistry.Resolve]. The zero value asks for the default behavior:
// all sources allowed, the native-first engine order, registry priorities,
// content sniffing when several of the chosen engine's formats claim the
// extension.
type DetectOptions struct {
	// AllowedSources restricts detection to formats whose Source matches one
	// of these entries; nil or empty allows all sources. This enables
	// project-scoped format detection: a project that doesn't declare a
	// plugin should not auto-detect plugin-provided formats. Pass
	// []string{"built-in"} to restrict to built-in formats only, or
	// []string{"built-in", "okapi-bridge"} to also include that plugin's
	// formats.
	AllowedSources []string

	// PriorityOverrides maps a format name to a priority that takes
	// precedence over the registry's stored priority for this detection only.
	// A recipe's `defaults.formats[name].priority` picks the preferred format
	// this way for an extension that several formats of one engine claim (e.g.
	// okf_vtt over okf_regex for .srt). The registry's own state, which every
	// open project shares, stays as it is. A priority never moves a format across
	// engines: the engine order decides the engine first.
	PriorityOverrides map[string]int

	// Engine is the engine this detection prefers: "native" or a plugin
	// name. A recipe's defaults.engine fills it. The host's override
	// (SetEngineOverride) ranks above it and the host's default
	// (SetDefaultEngine) below it.
	Engine string

	// EngineOrder ranks the engines consulted after the preferred ones and
	// the built-in formats: a project ranks its declared plugins by
	// plugins.<name>.format_priority. Sources it leaves out follow in name
	// order.
	EngineOrder []string

	// FormatEngines pins an engine for an extension (".html") or for a format
	// name: a file whose extension that format claims resolves to the pinned
	// engine's format for it. A pin ranks above every other engine
	// preference. A recipe's defaults.formats.<name>.engine fills it.
	FormatEngines map[string]string

	// Writer resolves the format that writes the path rather than the one
	// that reads it: only formats with a writer are candidates.
	Writer bool

	// ExtensionOnly skips content sniffing: detection resolves purely on the
	// path's extension (plus the engine and priority options). Use it when
	// the path does not name a readable file: an output path that doesn't
	// exist yet, or a bare extension like ".json" passed as the path.
	ExtensionOnly bool

	// Content, when set, supplies the file's content to sniff in place of the
	// file at path, for a file held somewhere other than the disk, such as a git
	// object. It is called only when several of the chosen engine's formats
	// claim the extension. Content it cannot supply falls back to the
	// extension pick, as an unreadable file does.
	Content func() (io.ReadSeeker, error)
}

// Detect resolves the format for path. By default it detects by extension
// AND, when that extension is claimed by more than one format of the chosen
// engine, by content: an ".xliff" can be XLIFF 1.x or 2.x, and ".xml" is
// claimed by many formats; the file head decides which. Only the file head
// is read; on any read error (or opts.ExtensionOnly) it falls back to the
// deterministic extension/priority pick. See [DetectOptions] for source
// restriction, engine preference and per-call priority overrides, and
// [FormatRegistry.Resolve] for the decision trace.
//
// Detect replaces the older DetectByExtension / DetectByExtensionForSources /
// DetectByExtensionForSourcesWithPriorities / DetectFile /
// DetectFileWithPriorities ladder, which remains as deprecated wrappers.
func (r *FormatRegistry) Detect(path string, opts DetectOptions) (FormatID, error) {
	res, err := r.Resolve(path, opts)
	if err != nil {
		return "", err
	}
	return res.Format, nil
}

// WriterFormatFor returns the format that writes outputPath for content read
// from inputPath as readerFormat. The writer defaults to the reader's format
// (same-in / same-out round-trip), but a different output extension selects a
// different writer: the output path is the caller's intent declaration, and it
// is how a recipe target whose extension differs from its source projects
// cross-format without a dedicated writer flag. An extension several formats
// share (.xlf, .xml) says nothing against the format the input was read in. The writer comes from the reader's engine
// when that engine writes the extension, so a format named with --format pins
// the reader and the writer to one engine. Shared by the host flow runner and
// the bowrain pull so both venues project cross-format targets identically.
func (r *FormatRegistry) WriterFormatFor(readerFormat FormatID, inputPath, outputPath string) FormatID {
	if ext := format.Ext(outputPath); ext != "" && ext != format.Ext(inputPath) {
		opts := DetectOptions{
			ExtensionOnly: true,
			Writer:        true,
			FormatEngines: map[string]string{ext: r.FormatSource(readerFormat)},
		}
		if det, err := r.Detect(outputPath, opts); err == nil && det != "" {
			return det
		}
	}
	return readerFormat
}

// DetectByExtension maps a file extension to a registered format name.
// If detection fails and an onMiss callback is set, it triggers lazy loading
// (e.g., starting bridge processes) and retries once.
//
// Deprecated: use [FormatRegistry.Detect] with DetectOptions{ExtensionOnly: true}.
func (r *FormatRegistry) DetectByExtension(ext string) (FormatID, error) {
	return r.Detect(ext, DetectOptions{ExtensionOnly: true})
}

// DetectByExtensionForSources detects a format by extension, restricted to
// formats whose Source matches one of the allowed sources. Pass nil or empty
// to allow all sources (equivalent to DetectByExtension).
//
// Deprecated: use [FormatRegistry.Detect] with DetectOptions{ExtensionOnly:
// true, AllowedSources: allowedSources}.
func (r *FormatRegistry) DetectByExtensionForSources(ext string, allowedSources []string) (FormatID, error) {
	return r.Detect(ext, DetectOptions{ExtensionOnly: true, AllowedSources: allowedSources})
}

// DetectByExtensionForSourcesWithPriorities is DetectByExtensionForSources with
// per-call priority overrides (see DetectOptions.PriorityOverrides).
//
// Deprecated: use [FormatRegistry.Detect] with DetectOptions{ExtensionOnly:
// true, AllowedSources: allowedSources, PriorityOverrides: overrides}.
func (r *FormatRegistry) DetectByExtensionForSourcesWithPriorities(ext string, allowedSources []string, overrides map[string]int) (FormatID, error) {
	return r.Detect(ext, DetectOptions{ExtensionOnly: true, AllowedSources: allowedSources, PriorityOverrides: overrides})
}

// DetectFile detects a format for a file by extension and, when that extension
// is claimed by more than one format, by content.
//
// Deprecated: use [FormatRegistry.Detect] with DetectOptions{AllowedSources:
// allowedSources}.
func (r *FormatRegistry) DetectFile(path string, allowedSources []string) (FormatID, error) {
	return r.Detect(path, DetectOptions{AllowedSources: allowedSources})
}

// DetectFileWithPriorities is DetectFile with per-call priority overrides.
//
// Deprecated: use [FormatRegistry.Detect] with DetectOptions{AllowedSources:
// allowedSources, PriorityOverrides: overrides}.
func (r *FormatRegistry) DetectFileWithPriorities(path string, allowedSources []string, overrides map[string]int) (FormatID, error) {
	return r.Detect(path, DetectOptions{AllowedSources: allowedSources, PriorityOverrides: overrides})
}

// openFile opens the file at path for a content sniff.
func openFile(path string) (io.ReadSeeker, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// NewReader creates a new reader instance for the given format name.
// If the name contains "@", it looks up the exact versioned name.
// If the bare name is not found, it scans for versioned entries and
// returns the latest version as a fallback.
// If no reader is found and an onMiss callback is set, it triggers
// lazy loading (e.g., starting bridge processes) and retries once.
func (r *FormatRegistry) NewReader(name FormatID) (format.DataFormatReader, error) {
	reader, err := r.InspectReader(name)
	if err == nil {
		r.used(name, false)
	}
	return reader, err
}

// InspectReader returns a reader as NewReader does, for a caller that reads its
// metadata and gives it no document. It does not call the SetOnUse callback.
func (r *FormatRegistry) InspectReader(name FormatID) (format.DataFormatReader, error) {
	if f := r.findReader(name); f != nil {
		return withResolver(r, f()), nil
	}
	// Trigger lazy loading and retry once.
	if r.triggerOnMiss() {
		if f := r.findReader(name); f != nil {
			return withResolver(r, f()), nil
		}
	}
	return nil, fmt.Errorf("%w: %s", ErrUnknownFormat, name)
}

// withResolver gives container formats access to the readers and writers for
// their embedded content. Nested formats resolve through the same registry.
func withResolver[T any](r *FormatRegistry, v T) T {
	if sa, ok := any(v).(format.SubfilterAware); ok {
		sa.SetSubfilterResolver(r)
	}
	return v
}

// NewWriter creates a new writer instance for the given format name.
// If the name contains "@", it looks up the exact versioned name.
// If the bare name is not found, it scans for versioned entries and
// returns the latest version as a fallback.
// If no writer is found and an onMiss callback is set, it triggers
// lazy loading (e.g., starting bridge processes) and retries once.
func (r *FormatRegistry) NewWriter(name FormatID) (format.DataFormatWriter, error) {
	if f := r.findWriter(name); f != nil {
		return r.observed(name, withResolver(r, f())), nil
	}
	// Trigger lazy loading and retry once.
	if r.triggerOnMiss() {
		if f := r.findWriter(name); f != nil {
			return r.observed(name, withResolver(r, f())), nil
		}
	}
	return nil, fmt.Errorf("%w writer: %s", ErrUnknownFormat, name)
}

// findReader looks up a reader factory by exact name or latest versioned entry.
// A registered alias resolves to its canonical id first.
func (r *FormatRegistry) findReader(name FormatID) FormatReaderFactory {
	name = r.resolveAlias(name)
	r.mu.RLock()
	defer r.mu.RUnlock()
	if factory, ok := r.readers[name]; ok {
		return factory
	}
	if !strings.Contains(string(name), "@") {
		if f, ok := findLatest(r.readers, name); ok {
			return f
		}
	}
	return nil
}

// findWriter looks up a writer factory by exact name or latest versioned entry.
// A registered alias resolves to its canonical id first.
func (r *FormatRegistry) findWriter(name FormatID) FormatWriterFactory {
	name = r.resolveAlias(name)
	r.mu.RLock()
	defer r.mu.RUnlock()
	if factory, ok := r.writers[name]; ok {
		return factory
	}
	if !strings.Contains(string(name), "@") {
		if f, ok := findLatest(r.writers, name); ok {
			return f
		}
	}
	return nil
}

// findLatest scans a map for entries matching "prefix@version" and returns the
// value for the highest semantic version. One generic helper serves both the
// reader and the writer maps.
func findLatest[F any](m map[FormatID]F, name FormatID) (F, bool) {
	prefix := string(name) + "@"
	var bestVersion string
	var bestFactory F
	var found bool
	for key, factory := range m {
		if !strings.HasPrefix(string(key), prefix) {
			continue
		}
		version := string(key)[len(prefix):]
		if !found || compareSemver(version, bestVersion) > 0 {
			bestVersion = version
			bestFactory = factory
			found = true
		}
	}
	return bestFactory, found
}

// compareSemver compares two semantic version strings (major.minor.patch).
func compareSemver(a, b string) int {
	ap := parseSemverParts(a)
	bp := parseSemverParts(b)
	for i := range 3 {
		if ap[i] < bp[i] {
			return -1
		}
		if ap[i] > bp[i] {
			return 1
		}
	}
	return 0
}

func parseSemverParts(s string) [3]int {
	var parts [3]int
	fields := strings.SplitN(s, ".", 3)
	for i := range 3 {
		if i < len(fields) {
			n, err := strconv.Atoi(fields[i])
			if err != nil {
				parts[i] = -1
			} else {
				parts[i] = n
			}
		} else {
			parts[i] = -1
		}
	}
	return parts
}

// CollectNativeSchemas iterates over registered format readers and collects
// schemas from any whose Config implements format.SchemaProvider.
func (r *FormatRegistry) CollectNativeSchemas(schemaReg *schema.SchemaRegistry) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for name, factory := range r.readers {
		// Skip versioned entries: only collect from bare names.
		if strings.Contains(string(name), "@") {
			continue
		}
		reader := factory()
		cfg := reader.Config()
		if cfg == nil {
			continue
		}
		if sp, ok := cfg.(format.SchemaProvider); ok {
			schemaReg.RegisterSchema(string(name), sp.Schema())
		}
	}
}

// CollectNativeDecoders registers SpecDecoders for all native format configs
// into the given config.Registry. For formats implementing ConfigKindProvider,
// their declared kind is used. For others, FormatConfigKind(name) is used.
func (r *FormatRegistry) CollectNativeDecoders(configReg *config.Registry) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for name, factory := range r.readers {
		if strings.Contains(string(name), "@") {
			continue
		}
		reader := factory()
		cfg := reader.Config()
		if cfg == nil {
			continue
		}

		kind := config.FormatConfigKind(string(name))
		if ckp, ok := cfg.(format.ConfigKindProvider); ok {
			kind = ckp.ConfigKind()
		}

		// Capture name for closure
		formatName := name
		configReg.Register(kind, config.SpecDecoderFunc(func(spec map[string]any) (any, error) {
			r.mu.RLock()
			f, ok := r.readers[formatName]
			r.mu.RUnlock()
			if !ok {
				return nil, fmt.Errorf("format %q not found", formatName)
			}
			rdr := f()
			c := rdr.Config()
			if c == nil {
				return spec, nil
			}
			c.Reset()
			if err := c.ApplyMap(spec); err != nil {
				return nil, err
			}
			return c, nil
		}))
	}
}

// Ensure FormatRegistry implements SubfilterResolver.
var _ format.SubfilterResolver = (*FormatRegistry)(nil)

// ResolveReader creates a new reader for the named format. Implements SubfilterResolver.
func (r *FormatRegistry) ResolveReader(name string) (format.DataFormatReader, error) {
	return r.NewReader(FormatID(name))
}

// ResolveWriter creates a new writer for the named format. Implements SubfilterResolver.
func (r *FormatRegistry) ResolveWriter(name string) (format.DataFormatWriter, error) {
	return r.NewWriter(FormatID(name))
}

// Detector returns the format Detector backed by this registry.
func (r *FormatRegistry) Detector() *format.Detector {
	return r.detector
}

// ReaderNames returns the names of all registered readers.
func (r *FormatRegistry) ReaderNames() []FormatID {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]FormatID, 0, len(r.readers))
	for name := range r.readers {
		names = append(names, name)
	}
	return names
}

// WriterNames returns the names of all registered writers.
func (r *FormatRegistry) WriterNames() []FormatID {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]FormatID, 0, len(r.writers))
	for name := range r.writers {
		names = append(names, name)
	}
	return names
}

// HasReader returns true if a reader is registered for the given format
// name. A registered alias resolves to its canonical id first.
func (r *FormatRegistry) HasReader(name FormatID) bool {
	name = r.resolveAlias(name)
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.readers[name]
	return ok
}

// HasWriter returns true if a writer is registered for the given format
// name. A registered alias resolves to its canonical id first.
func (r *FormatRegistry) HasWriter(name FormatID) bool {
	name = r.resolveAlias(name)
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.writers[name]
	return ok
}

// ReaderFactory returns the reader factory for the given format name, or nil.
// Use this to build alias factories without triggering lock re-entry.
func (r *FormatRegistry) ReaderFactory(name FormatID) FormatReaderFactory {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.readers[name]
}

// WriterFactory returns the writer factory for the given format name, or nil.
// Use this to build alias factories without triggering lock re-entry.
func (r *FormatRegistry) WriterFactory(name FormatID) FormatWriterFactory {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.writers[name]
}
