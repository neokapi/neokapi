package project

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/core/constraint"
	"gopkg.in/yaml.v3"
)

// Context files.
//
// The recipe addresses folders and files. What is true of one part of a
// file (a slot kind, an exact limit, a note for the translator, text that
// stays as written) is stated beside the content, in a context file:
//
//   - `.kapictx.yaml` in a folder applies to every file in the folder and
//     below it;
//   - `<file>.kapictx.yaml` beside one file applies to that file, and its
//     `blocks:` entries apply to the blocks of the file they match.
//
// A context file may also place its content at coordinates and a channel the
// recipe declares. It binds no governance: a voice or a terms store is bound
// at a point in the recipe.
//
// The context files are read when the recipe is loaded (LoadContextFiles) and
// travel with it in the governance document, so a venue resolves the same
// facts a checkout does.

// ContextFileName is the name of a folder's context file.
const ContextFileName = ".kapictx.yaml"

// ContextFileSuffix ends the name of a file's context file:
// `en.json.kapictx.yaml` describes `en.json`.
const ContextFileSuffix = ".kapictx.yaml"

// ContextFile is one context file as written.
type ContextFile struct {
	// Coordinates place the content at a point on the axes the recipe
	// declares.
	Coordinates map[string]string `yaml:"coordinates,omitempty" json:"coordinates,omitempty"`
	// Channel places the content at a channel the recipe declares, in the
	// qualified `profile/channel` form.
	Channel string `yaml:"channel,omitempty" json:"channel,omitempty"`
	// Slot holds the slot facts: kind, max_chars, max_lines, note and
	// translate.
	constraint.Slot `yaml:",inline"`
	// Blocks are the entries that state facts for some blocks of the file. A
	// folder's context file holds none.
	Blocks []ContextBlockEntry `yaml:"blocks,omitempty" json:"blocks,omitempty"`
}

// ContextBlockEntry states facts for the blocks of one file that match it:
// its key globs and its signals, as a constraint.BlockRule matches them.
type ContextBlockEntry struct {
	// Keys are globs over a block's key, its name in the file: `*` matches
	// any run of characters, dots included, and `?` one character.
	Keys []string `yaml:"keys,omitempty" json:"keys,omitempty"`
	// Signals are globs over the properties a reader records on a block,
	// keyed by property name, such as `androidxml.product: tablet`.
	Signals map[string]string `yaml:"signals,omitempty" json:"signals,omitempty"`
	// Channel places the matching blocks at a channel of their own.
	Channel string `yaml:"channel,omitempty" json:"channel,omitempty"`
	// Coordinates place the matching blocks at coordinates of their own.
	Coordinates map[string]string `yaml:"coordinates,omitempty" json:"coordinates,omitempty"`
	// Slot holds the slot facts of the matching blocks.
	constraint.Slot `yaml:",inline"`
}

// rule is the entry as the constraint layer matches and applies it.
func (e ContextBlockEntry) rule() constraint.BlockRule {
	return constraint.BlockRule{Keys: e.Keys, Signals: e.Signals, Constraints: e.Slot}
}

// Matches reports whether the entry matches the block.
func (e ContextBlockEntry) Matches(b constraint.BlockRef) bool { return e.rule().Matches(b) }

// contextFileKeys and contextEntryKeys are the keys a context file and a
// block entry may hold.
var (
	contextSlotKeys  = []string{"kind", "max_chars", "max_lines", "note", "translate"}
	contextFileKeys  = append([]string{"coordinates", "channel", "blocks"}, contextSlotKeys...)
	contextEntryKeys = append([]string{"keys", "signals", "channel", "coordinates"}, contextSlotKeys...)
)

// governanceKeys are recipe keys that bind governance, which a context file
// cannot hold.
var governanceKeys = map[string]bool{
	"voice": true, "termstore": true, "terms": true, "profiles": true, "surface": true,
	"allowance": true, "channels": true, "redaction": true,
}

// ParseContextFile reads a context file. name is its project-relative path,
// which errors name. A folder's context file holds no `blocks:`.
func ParseContextFile(name string, data []byte) (*ContextFile, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	cf := &ContextFile{}
	if len(root.Content) == 0 {
		return cf, nil
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s: want a mapping of facts, such as `kind: label`", name)
	}
	folder := path.Base(name) == ContextFileName
	if err := checkContextKeys(name, "", doc, contextFileKeys); err != nil {
		return nil, err
	}
	for i := 0; i+1 < len(doc.Content); i += 2 {
		if doc.Content[i].Value != "blocks" {
			continue
		}
		v := doc.Content[i+1]
		if folder {
			return nil, fmt.Errorf("%s: line %d: blocks: a folder's context file applies to whole files; state facts for blocks in `<file>%s` beside the file", name, doc.Content[i].Line, ContextFileSuffix)
		}
		if v.Kind != yaml.SequenceNode {
			return nil, fmt.Errorf("%s: line %d: blocks: want a list of entries, each with `keys:` or `signals:`", name, v.Line)
		}
		for j, e := range v.Content {
			if e.Kind != yaml.MappingNode {
				return nil, fmt.Errorf("%s: line %d: blocks[%d]: want a mapping", name, e.Line, j)
			}
			if err := checkContextKeys(name, fmt.Sprintf("blocks[%d].", j), e, contextEntryKeys); err != nil {
				return nil, err
			}
		}
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(cf); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return cf, nil
}

// checkContextKeys rejects a key a context file or a block entry does not
// hold, and says where a governance key belongs.
func checkContextKeys(name, at string, node *yaml.Node, allowed []string) error {
	for i := 0; i+1 < len(node.Content); i += 2 {
		key := node.Content[i].Value
		if slices.Contains(allowed, key) {
			continue
		}
		line := node.Content[i].Line
		switch {
		case key == "channels":
			return fmt.Errorf("%s: line %d: %schannels: a context file names one point with `channel: profile/channel`; add an entry for each further channel", name, line, at)
		case key == "constraints":
			return fmt.Errorf("%s: line %d: %sconstraints: write the facts directly, such as `kind: label` and `max_chars: 24`", name, line, at)
		case governanceKeys[key]:
			return fmt.Errorf("%s: line %d: %s%s: a context file binds no governance; bind it at a point in %s and place the content there with `channel:` or `coordinates:`", name, line, at, key, RecipeFileName)
		}
		return fmt.Errorf("%s: line %d: %s%s: unknown key (want one of %s)", name, line, at, key, strings.Join(allowed, ", "))
	}
	return nil
}

// IsContextFileName reports whether a file's base name is a context file's.
func IsContextFileName(base string) bool {
	return base == ContextFileName || strings.HasSuffix(base, ContextFileSuffix)
}

// ContextFileFor returns the project-relative path of the context file that
// describes the file at rel.
func ContextFileFor(rel string) string { return rel + ContextFileSuffix }

// FolderContextFile returns the project-relative path of the context file of
// the folder dir, "" or "." for the project root.
func FolderContextFile(dir string) string {
	if dir == "" || dir == "." {
		return ContextFileName
	}
	return strings.TrimSuffix(dir, "/") + "/" + ContextFileName
}

// skipContextDir reports a directory no context file is read from: a hidden
// one (.git, .kapi) and installed dependencies.
func skipContextDir(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules"
}

// LoadContextFiles reads the context files that can apply to the project's
// content from fsys, the project directory: the folder context files of the
// folders on the way to each content item's files, and every context file
// beneath the fixed directory of an item's pattern. Hidden directories and
// node_modules are not read. The files are held on the project
// (ContextFiles) and checked against the recipe (validateContextFiles).
//
// The same fsys walk serves a checkout's working tree and the tree of a git
// commit, so both compute the same governance document.
func (p *KapiProject) LoadContextFiles(fsys fs.FS) error {
	if p == nil {
		return nil
	}
	found := map[string][]byte{}
	read := func(name string) {
		if _, ok := found[name]; ok {
			return
		}
		data, err := fs.ReadFile(fsys, name)
		if err == nil {
			found[name] = data
		}
	}
	walked := map[string]bool{}
	for _, dir := range p.contentDirs() {
		// The folders on the way to the item's directory.
		for d := dir.prefix; ; d = path.Dir(d) {
			read(FolderContextFile(d))
			if d == "." || d == "" || d == "/" {
				break
			}
		}
		if dir.literal != "" {
			read(ContextFileFor(dir.literal))
			continue
		}
		if walked[dir.prefix] {
			continue
		}
		walked[dir.prefix] = true
		_ = fs.WalkDir(fsys, dir.prefix, func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil //nolint:nilerr // an unreadable entry holds no context file
			}
			if d.IsDir() {
				if name != dir.prefix && skipContextDir(d.Name()) {
					return fs.SkipDir
				}
				return nil
			}
			if IsContextFileName(d.Name()) {
				read(name)
			}
			return nil
		})
	}
	files := make(map[string]*ContextFile, len(found))
	for _, name := range slices.Sorted(maps.Keys(found)) {
		cf, err := ParseContextFile(name, found[name])
		if err != nil {
			return err
		}
		files[name] = cf
	}
	if len(files) == 0 {
		files = nil
	}
	p.ContextFiles = files
	return p.validateContextFiles()
}

// cleanRel cleans a project-relative path to slash form with no leading
// slash, "" for the root.
func cleanRel(p string) string {
	return strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(p, "\\", "/")), "/")
}

// LoadContextFilesAt is LoadContextFiles over the directory dir, read
// through a root on it so a link cannot lead the read out of the project.
func (p *KapiProject) LoadContextFilesAt(dir string) error {
	if p == nil {
		return nil
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		p.ContextFiles = nil
		return nil //nolint:nilerr // a project directory that cannot be read holds no context file
	}
	defer r.Close()
	return p.LoadContextFiles(r.FS())
}

// contentDir is where one content item's files are: the fixed directory of
// its pattern, and the file itself when the pattern names one file.
type contentDir struct {
	prefix  string
	literal string
}

// contentDirs returns the directories the recipe's content items read files
// from, in recipe order.
func (p *KapiProject) contentDirs() []contentDir {
	var out []contentDir
	for i := range p.Collections {
		c := &p.Collections[i]
		for j := range c.effectiveLen() {
			raw := c.effectivePath(j)
			if raw == "" || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "..") {
				continue
			}
			pattern := cleanRel(raw)
			var d contentDir
			switch fixed := GlobFixedPrefix(pattern); {
			case !strings.ContainsAny(pattern, "*?[{"):
				// A pattern with no wildcard names one file.
				d = contentDir{prefix: path.Dir(pattern), literal: pattern}
			case strings.HasSuffix(fixed, "/") || fixed == "":
				d.prefix = cleanRel(fixed)
			default:
				// The wildcard sits inside the last fixed segment (`ui/en*.json`).
				d.prefix = path.Dir(cleanRel(fixed))
			}
			if d.prefix == "" {
				d.prefix = "."
			}
			out = append(out, d)
		}
	}
	return out
}

// validateContextFiles checks each context file against the recipe: a
// channel resolves to a channel the recipe declares, each coordinate names an
// axis the recipe declares and is legal for it, a slot fact is well formed,
// and each block entry names the blocks it matches and states something.
func (p *KapiProject) validateContextFiles() error {
	if len(p.ContextFiles) == 0 {
		return nil
	}
	declared := p.DeclaredAxisNames()
	space := p.AxisSpace()
	checkPoint := func(at, channel string, coords map[string]string) error {
		if channel != "" {
			ref, err := p.ResolveChannel(channel)
			if err != nil {
				return fmt.Errorf("%schannel: %w", at, err)
			}
			if ref.Channel == "" {
				return fmt.Errorf("%schannel: %q names no channel (want `profile/channel`)", at, channel)
			}
		}
		for _, name := range slices.Sorted(maps.Keys(coords)) {
			if name == ProductAxis || name == ChannelAxis {
				return fmt.Errorf("%scoordinates.%s: %q is derived from the channel; write `channel: profile/channel`", at, name, name)
			}
			if !slices.Contains(declared, name) {
				return fmt.Errorf("%scoordinates.%s: %s declares no axis %q; declare it under `axes:` or a collection's `coordinates:` first", at, name, RecipeFileName, name)
			}
			if err := validateCoordinate(space, name, coords[name]); err != nil {
				return fmt.Errorf("%scoordinates.%s: %w", at, name, err)
			}
		}
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(p.ContextFiles)) {
		cf := p.ContextFiles[name]
		if err := checkPoint(name+": ", cf.Channel, cf.Coordinates); err != nil {
			return err
		}
		if err := cf.Slot.Validate(name); err != nil {
			return err
		}
		for i, e := range cf.Blocks {
			at := fmt.Sprintf("%s: blocks[%d]", name, i)
			if len(e.Keys) == 0 && len(e.Signals) == 0 {
				return fmt.Errorf("%s: name the blocks the entry describes, by `keys:` such as `nav.*` or by `signals:` such as `androidxml.product: tablet`", at)
			}
			for k, g := range e.Keys {
				if strings.TrimSpace(g) == "" {
					return fmt.Errorf("%s.keys[%d]: an empty glob matches no key", at, k)
				}
			}
			for _, sig := range slices.Sorted(maps.Keys(e.Signals)) {
				if strings.TrimSpace(sig) == "" {
					return fmt.Errorf("%s.signals: a signal needs the name of the property it reads", at)
				}
				if strings.TrimSpace(e.Signals[sig]) == "" {
					return fmt.Errorf("%s.signals.%s: an empty glob matches no value", at, sig)
				}
			}
			if e.Channel == "" && len(e.Coordinates) == 0 && e.Slot.IsZero() {
				return fmt.Errorf("%s: state a fact for the matching blocks (kind, max_chars, max_lines, note or translate), or place them with `channel:` or `coordinates:`", at)
			}
			if err := checkPoint(at+".", e.Channel, e.Coordinates); err != nil {
				return err
			}
			if err := e.Slot.Validate(at); err != nil {
				return err
			}
		}
	}
	return nil
}

// contextLayer is one context file that applies to a file: its
// project-relative path and what it states.
type contextLayer struct {
	name string
	file *ContextFile
}

// contextChain returns the context files that apply to the file at rel,
// outermost first: each folder's from the project root down to the file's
// folder, then the file's own.
func (p *KapiProject) contextChain(rel string) []contextLayer {
	if p == nil || len(p.ContextFiles) == 0 || rel == "" {
		return nil
	}
	rel = cleanRel(rel)
	var dirs []string
	for d := path.Dir(rel); ; d = path.Dir(d) {
		dirs = append(dirs, d)
		if d == "." || d == "/" {
			break
		}
	}
	var out []contextLayer
	for _, d := range slices.Backward(dirs) {
		name := FolderContextFile(d)
		if cf, ok := p.ContextFiles[name]; ok {
			out = append(out, contextLayer{name: name, file: cf})
		}
	}
	if cf, ok := p.ContextFiles[ContextFileFor(rel)]; ok {
		out = append(out, contextLayer{name: ContextFileFor(rel), file: cf})
	}
	return out
}

// contextChainAt is the context chain of a point for a file's own content.
// A point for its comments, a point with no file, and a file no content item
// claims have none.
func (p *KapiProject) contextChainAt(pt GovernancePoint) []contextLayer {
	if pt.Comments || pt.Path == "" || pt.Profile != "" {
		return nil
	}
	if item, _ := p.pointAt(pt); item == nil {
		return nil
	}
	return p.contextChain(pt.Path)
}

// ContextFileFacts is what the context files state for one file, resolved
// through its chain: the context files that apply, outermost first, and the
// facts each fact came from.
type ContextFileFacts struct {
	// Files are the context files that apply, outermost first.
	Files []string `json:"files,omitempty"`
	// Slot is the file's slot facts: the narrowest kind, note and translate,
	// and the strictest limits.
	Slot constraint.Slot `json:"slot,omitzero"`
	// Coordinates and Channel are where the context files place the file.
	Coordinates map[string]string `json:"coordinates,omitempty"`
	Channel     string            `json:"channel,omitempty"`
	// Blocks are the block entries of the file's own context file.
	Blocks []ContextBlockEntry `json:"blocks,omitempty"`
}

// ContextFactsFor resolves what the context files state for the file at rel,
// a project-relative path.
func (p *KapiProject) ContextFactsFor(rel string) ContextFileFacts {
	var out ContextFileFacts
	c := constraint.Constraint{}
	for _, l := range p.contextChain(rel) {
		out.Files = append(out.Files, l.name)
		c = l.file.Slot.Over(c)
		out.Coordinates = MergeCoordinates(out.Coordinates, l.file.Coordinates, nil)
		if l.file.Channel != "" {
			out.Channel = l.file.Channel
		}
		if path.Base(l.name) != ContextFileName {
			out.Blocks = l.file.Blocks
		}
	}
	out.Slot = constraint.Slot{Kind: c.Kind, MaxChars: c.MaxChars, MaxLines: c.MaxLines, Note: c.Note, Translate: c.Translate}
	return out
}

// ContextFilesDigest is a digest of the context files the project holds, for
// a cache whose results they decide. Empty when there are none.
func (p *KapiProject) ContextFilesDigest() string {
	if p == nil || len(p.ContextFiles) == 0 {
		return ""
	}
	data, err := json.Marshal(p.ContextFiles)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// UnusedContextFiles returns the context files that describe nothing: a
// folder's whose folder holds no file of any content item, and a file's whose
// file no content item claims. files are the project's content files,
// project-relative. A context file that does not apply is most often left
// behind by a move.
func (p *KapiProject) UnusedContextFiles(files []string) []string {
	if p == nil || len(p.ContextFiles) == 0 {
		return nil
	}
	used := map[string]bool{}
	for _, f := range files {
		for _, l := range p.contextChain(f) {
			used[l.name] = true
		}
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(p.ContextFiles)) {
		if !used[name] {
			out = append(out, name)
		}
	}
	return out
}

// retiredSlotKey is the error for a content item's `constraints:` or
// `blocks:`, which a context file beside the content now holds.
func retiredSlotKey(field string, node *yaml.Node, item string) error {
	where := ContextFileFor(item)
	if strings.ContainsAny(item, "*?[{") {
		where = FolderContextFile(cleanRel(GlobFixedPrefix(item)))
		if strings.HasSuffix(field, ".blocks") {
			where = "`<file>" + ContextFileSuffix + "` beside each file"
		}
	}
	return fmt.Errorf("line %d: %s: %s addresses folders and files, never blocks or slots. Move the facts to %s (see the context files reference)",
		node.Line, field, RecipeFileName, where)
}
