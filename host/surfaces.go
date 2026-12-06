package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/neokapi/neokapi/core/constraint"
	"github.com/neokapi/neokapi/core/project"
	"github.com/neokapi/neokapi/core/projector"
	"github.com/neokapi/neokapi/core/surface"
)

// Surface profiles and the allowance per language live in the project's
// context store, written through the projector (core/projector.KindSurface).
// A recipe names a surface on a channel; AttachContextAssets hands the store's
// side to the recipe before it resolves a point.

// AttachContextAssets reads the context store's surface profiles and
// allowance for the project at root and attaches them to proj
// (project.KapiProject.UseContextAssets). It does nothing for a nil project,
// a project already attached, or an empty root. A store this build cannot
// open leaves the project unattached, so a surface resolves as a coordinate
// with no guidance rather than failing the run.
func (a *App) AttachContextAssets(ctx context.Context, root string, proj *project.KapiProject) {
	if proj == nil || proj.ContextAssetsAttached() || root == "" {
		return
	}
	assets, err := a.contextAssets(ctx, root)
	if err != nil {
		return
	}
	proj.UseContextAssets(assets)
}

// contextAssets reads the surface profiles and allowance the store holds.
func (a *App) contextAssets(ctx context.Context, root string) (project.ContextAssets, error) {
	s, err := a.surfaceWriter(ctx, root)
	if err != nil {
		return project.ContextAssets{}, err
	}
	profiles, err := s.List(ctx)
	if err != nil {
		return project.ContextAssets{}, err
	}
	raw, err := s.Allowance(ctx)
	if err != nil {
		return project.ContextAssets{}, err
	}
	allowance := make(map[string]constraint.Percent, len(raw))
	for lang, p := range raw {
		allowance[lang] = constraint.Percent(p)
	}
	return project.ContextAssets{Surfaces: profiles, Allowance: allowance}, nil
}

// attachRecipeAssets attaches the context assets of the project proj was
// loaded from, found from its recipe file.
func (a *App) attachRecipeAssets(ctx context.Context, proj *project.KapiProject) {
	if proj == nil || proj.RecipeFile() == "" {
		return
	}
	a.AttachContextAssets(ctx, filepath.Dir(proj.RecipeFile()), proj)
}

// surfaceWriter returns the writer of the surface profiles of the project at
// root.
func (a *App) surfaceWriter(ctx context.Context, root string) (*projector.Surfaces, error) {
	if root == "" {
		return nil, errors.New("surface profiles live in a project's context store: run inside a project or pass -p")
	}
	w, err := a.Projector(ctx, root)
	if err != nil {
		return nil, err
	}
	s := w.Surfaces()
	if s == nil {
		return nil, errors.New("this project's store holds no surface profiles")
	}
	return s, nil
}

// surfaceRoot resolves the project a `kapi context surface` command works on.
func (a *App) surfaceRoot(cmd Command) (string, error) {
	root, err := a.projectRootFor(cmd)
	if err != nil {
		return "", err
	}
	if root == "" {
		return "", errors.New("surface profiles live in a project's context store: run inside a project or pass -p")
	}
	return root, nil
}

// SurfaceList is the answer of `kapi context surface list`: the surface profiles and
// the allowance per language the project's context store holds.
type SurfaceList struct {
	Surfaces  []SurfaceSummary   `json:"surfaces"`
	Allowance map[string]float64 `json:"allowance"`
}

// SurfaceSummary is one surface profile in a list.
type SurfaceSummary struct {
	ID         string   `json:"id"`
	Name       string   `json:"name,omitempty"`
	FormFactor string   `json:"form_factor,omitempty"`
	Modality   string   `json:"modality,omitempty"`
	Kinds      []string `json:"kinds"`
}

// FormatText prints one line per surface profile, then the allowance.
func (l SurfaceList) FormatText(w io.Writer) error {
	if len(l.Surfaces) == 0 {
		fmt.Fprintln(w, "No surface profiles. Add one with `kapi context surface new -o phone.yaml` and `kapi context surface import phone.yaml`.")
	}
	for _, s := range l.Surfaces {
		desc := strings.Join(presentStrings(s.FormFactor, s.Modality), ", ")
		if desc != "" {
			desc = " (" + desc + ")"
		}
		fmt.Fprintf(w, "%s%s: %s\n", s.ID, desc, strings.Join(s.Kinds, ", "))
	}
	if len(l.Allowance) == 0 {
		fmt.Fprintln(w, "Allowance: none")
		return nil
	}
	var parts []string
	for _, lang := range slices.Sorted(maps.Keys(l.Allowance)) {
		parts = append(parts, lang+" "+constraint.Percent(l.Allowance[lang]).String())
	}
	_, err := fmt.Fprintln(w, "Allowance: "+strings.Join(parts, ", "))
	return err
}

func presentStrings(vals ...string) []string {
	var out []string
	for _, v := range vals {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

// ListSurfaces answers `kapi context surface list`.
func (a *App) ListSurfaces(cmd Command) (SurfaceList, error) {
	ctx := CmdContext(cmd)
	root, err := a.surfaceRoot(cmd)
	if err != nil {
		return SurfaceList{}, err
	}
	s, err := a.surfaceWriter(ctx, root)
	if err != nil {
		return SurfaceList{}, err
	}
	profiles, err := s.List(ctx)
	if err != nil {
		return SurfaceList{}, err
	}
	allowance, err := s.Allowance(ctx)
	if err != nil {
		return SurfaceList{}, err
	}
	out := SurfaceList{Surfaces: []SurfaceSummary{}, Allowance: allowance}
	for _, id := range slices.Sorted(maps.Keys(profiles)) {
		p := profiles[id]
		out.Surfaces = append(out.Surfaces, SurfaceSummary{ID: id, Name: p.Name, FormFactor: p.FormFactor, Modality: p.Modality, Kinds: p.Kinds()})
	}
	return out, nil
}

// SurfaceDocument is one surface profile as `kapi context surface show` prints it and
// `kapi context surface import` reads it: YAML with its `id`.
type SurfaceDocument struct {
	Profile *surface.Profile `json:"profile"`
}

// FormatText prints the profile as the YAML document import reads.
func (d SurfaceDocument) FormatText(w io.Writer) error {
	data, err := EncodeSurface(d.Profile)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// surfaceFile is a surface profile as a file writes it: the profile's fields
// with its id.
type surfaceFile struct {
	ID              string `yaml:"id"`
	surface.Profile `yaml:",inline"`
}

// EncodeSurface writes a surface profile as the YAML document `kapi context surface
// import` reads.
func EncodeSurface(p *surface.Profile) ([]byte, error) {
	if p == nil {
		return nil, errors.New("no surface profile")
	}
	var b strings.Builder
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(surfaceFile{ID: p.ID, Profile: *p}); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}

// DecodeSurface reads a surface profile document. A document with no `id`
// takes fallbackID, the file's base name.
func DecodeSurface(data []byte, fallbackID string) (*surface.Profile, error) {
	var f surfaceFile
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("read surface profile: %w", err)
	}
	p := f.Profile
	p.ID = f.ID
	if p.ID == "" {
		p.ID = fallbackID
	}
	if !surface.IsSlug(p.ID) {
		return nil, fmt.Errorf("surface profile id %q is not a slug (lowercase letters, digits and hyphens, starting with a letter)", p.ID)
	}
	if err := p.Validate("surface " + p.ID); err != nil {
		return nil, err
	}
	return &p, nil
}

// ShowSurface answers `kapi context surface show <id>`.
func (a *App) ShowSurface(cmd Command, id string) (SurfaceDocument, error) {
	ctx := CmdContext(cmd)
	root, err := a.surfaceRoot(cmd)
	if err != nil {
		return SurfaceDocument{}, err
	}
	s, err := a.surfaceWriter(ctx, root)
	if err != nil {
		return SurfaceDocument{}, err
	}
	p, err := s.Get(ctx, id)
	if err != nil {
		return SurfaceDocument{}, err
	}
	return SurfaceDocument{Profile: p}, nil
}

// SurfaceChange is the answer of a `kapi context surface` command that writes.
type SurfaceChange struct {
	Action string `json:"action"`
	ID     string `json:"id,omitempty"`
	// Language and Allowance are set for an allowance change.
	Language  string   `json:"language,omitempty"`
	Allowance *float64 `json:"allowance,omitempty"`
}

// FormatText prints one line saying what changed.
func (c SurfaceChange) FormatText(w io.Writer) error {
	var err error
	switch c.Action {
	case "put":
		_, err = fmt.Fprintf(w, "Stored surface profile %s.\n", c.ID)
	case "remove":
		_, err = fmt.Fprintf(w, "Removed surface profile %s.\n", c.ID)
	case "allowance":
		_, err = fmt.Fprintf(w, "Allowance for %s: %s.\n", c.Language, constraint.Percent(*c.Allowance))
	case "allowance-remove":
		_, err = fmt.Fprintf(w, "Removed the allowance for %s.\n", c.Language)
	}
	return err
}

// PutSurface answers `kapi context surface import`: it stores p in the project's
// context store, replacing a profile held under its id.
func (a *App) PutSurface(cmd Command, p *surface.Profile) (SurfaceChange, error) {
	ctx := CmdContext(cmd)
	root, err := a.surfaceRoot(cmd)
	if err != nil {
		return SurfaceChange{}, err
	}
	s, err := a.surfaceWriter(ctx, root)
	if err != nil {
		return SurfaceChange{}, err
	}
	if err := s.Put(ctx, p); err != nil {
		return SurfaceChange{}, err
	}
	return SurfaceChange{Action: "put", ID: p.ID}, nil
}

// RemoveSurface answers `kapi context surface remove <id>`.
func (a *App) RemoveSurface(cmd Command, id string) (SurfaceChange, error) {
	ctx := CmdContext(cmd)
	root, err := a.surfaceRoot(cmd)
	if err != nil {
		return SurfaceChange{}, err
	}
	s, err := a.surfaceWriter(ctx, root)
	if err != nil {
		return SurfaceChange{}, err
	}
	if _, err := s.Get(ctx, id); err != nil {
		return SurfaceChange{}, err
	}
	if err := s.Delete(ctx, id); err != nil {
		return SurfaceChange{}, err
	}
	return SurfaceChange{Action: "remove", ID: id}, nil
}

// SetAllowance answers `kapi context surface allowance <lang> <percent>`: how much
// longer a translation into lang may run. remove clears the language's entry.
func (a *App) SetAllowance(cmd Command, lang, percent string, remove bool) (SurfaceChange, error) {
	ctx := CmdContext(cmd)
	root, err := a.surfaceRoot(cmd)
	if err != nil {
		return SurfaceChange{}, err
	}
	s, err := a.surfaceWriter(ctx, root)
	if err != nil {
		return SurfaceChange{}, err
	}
	if remove {
		if err := s.DeleteAllowance(ctx, lang); err != nil {
			return SurfaceChange{}, err
		}
		return SurfaceChange{Action: "allowance-remove", Language: lang}, nil
	}
	p, err := constraint.ParsePercent(percent)
	if err != nil {
		return SurfaceChange{}, err
	}
	if err := (constraint.Constraint{Allowance: map[string]constraint.Percent{lang: p}}).ValidateAllowance("allowance"); err != nil {
		return SurfaceChange{}, err
	}
	v := float64(p)
	if err := s.SetAllowance(ctx, lang, v); err != nil {
		return SurfaceChange{}, err
	}
	return SurfaceChange{Action: "allowance", Language: lang, Allowance: &v}, nil
}

// EditInEditor writes data to a temporary file named by pattern, opens the
// person's editor on it ($VISUAL, then $EDITOR), and returns what they saved.
// The temporary file is removed.
func EditInEditor(cmd Command, pattern string, data []byte) ([]byte, error) {
	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return nil, err
	}
	path := f.Name()
	defer func() { _ = os.Remove(path) }()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	if err := openInEditor(CmdContext(cmd), cmd, path); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
}

// SurfaceTemplate is the commented document `kapi context surface new` writes. It
// holds no numbers: a project writes the numbers its own design holds.
const SurfaceTemplate = `# A surface profile: one rendering environment and the typical length of
# each slot kind on it. Fill in the numbers your design holds, then
# ` + "`kapi context surface import <this file>`" + `. A channel names the profile by id with
# ` + "`surface: <id>`" + `.
id: phone
name: Phone app
form_factor: phone        # phone, tablet, desktop, watch, tv, or another slug
modality: screen          # screen, notification or speech
slots:
  button:
    max_chars: 0          # typical most characters; a text over it is reported
    max_lines: 0
  # heading: {max_chars: 0, fails: true}   # fails: true makes an overrun fail
# words_per_minute: 0     # a speech surface's speaking rate, for max_seconds
# measure: {width_px: 0, font_family: "", font_size: 0}
`
