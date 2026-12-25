package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/neokapi/neokapi/bowrain/core/store"
	"github.com/neokapi/neokapi/bowrain/core/voicescope"
	"github.com/neokapi/neokapi/bowrain/jobs"
	"github.com/neokapi/neokapi/core/locale"
	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
)

// gateVoices are the voices a ship gate holds a stream's translations to, read
// once when the gate is resolved. A collection may bind a voice of its own, so
// the voice of a translation is the one in force where its item sits, the same
// one the point checks and the drafts resolve (voicescope.ResolveRows).
type gateVoices struct {
	at map[voicePlace]gateVoice
	// bound are the collections that bind a voice, a channel or a persona of
	// their own, and byItem the collection of each item that sits in one. The
	// content of every other collection is held to the stream's voice, whose
	// collection is "" here.
	bound  map[string]bool
	byItem map[string]string
	// scope is each bound collection's channel and persona bindings, "" the
	// stream's: they select the overrides a voice is resolved with.
	scope map[string]string
}

// voicePlace is one place a voice is resolved at.
type voicePlace struct {
	collection string
	locale     model.LocaleID
}

// gateVoice is the voice in force at one place.
type gateVoice struct {
	// profile is the voice, or nil where none can judge.
	profile *coreprofile.VoiceProfile
	// unusable marks a place that binds a voice nothing can be held to: the
	// workspace does not hold it, or its own constraints are invalid. It
	// governs the place, so nothing there reads as passing. why says which.
	unusable bool
	why      string
	scorer   *jobs.VoiceScorer
}

func (v gateVoice) governs() bool { return v.unusable || v.profile != nil }

// collection is the collection whose voice governs an item, or "".
func (v *gateVoices) collection(item string) string {
	if v == nil {
		return ""
	}
	return v.byItem[item]
}

// in is the voice in force for a collection's content in one language. A
// language the gate was not resolved for has a voice nobody read, so nothing
// there reads as passing.
func (v *gateVoices) in(collection string, loc model.LocaleID) gateVoice {
	if v == nil {
		return gateVoice{}
	}
	if !v.bound[collection] {
		collection = ""
	}
	got, ok := v.at[voicePlace{collection, locale.Normalize(loc)}]
	if !ok {
		return gateVoice{unusable: true, why: "it was not read for " + string(loc)}
	}
	return got
}

// fingerprint writes what names the voices of a collection's content.
func (v *gateVoices) fingerprint(w io.Writer, collection string, locales []string) {
	for _, l := range locales {
		at := v.in(collection, model.LocaleID(l))
		switch p := at.profile; {
		case at.unusable:
			fmt.Fprintf(w, "loc=%s profile=!\n", l)
		case p == nil:
			fmt.Fprintf(w, "loc=%s profile=-\n", l)
		default:
			fmt.Fprintf(w, "loc=%s profile=%s v=%d bar=%d at=%d\n",
				l, p.ID, p.Version, p.ComplianceBar(), p.UpdatedAt.UnixNano())
		}
	}
	// Written only where a channel or a persona is bound, so a project without
	// them keeps the verdicts it has stored.
	if v == nil {
		return
	}
	if !v.bound[collection] {
		collection = ""
	}
	if scope := v.scope[collection]; scope != "" {
		fmt.Fprintf(w, "scope=%s\n", scope)
	}
}

// voiceBindings are the keys of a row's properties that take part in resolving
// a voice.
var voiceBindings = []string{coreprofile.PropertyProfileID, coreprofile.PropertyChannel, coreprofile.PropertyPersona}

func bindsVoice(properties map[string]string) bool {
	return slices.ContainsFunc(voiceBindings, func(k string) bool { return properties[k] != "" })
}

// voiceScopeOf spells the channel and persona bindings of the rows, or "" when
// they bind neither.
func voiceScopeOf(rows voicescope.Rows) string {
	var p, s, c map[string]string
	if rows.Project != nil {
		p = rows.Project.Properties
	}
	if rows.Stream != nil {
		s = rows.Stream.Properties
	}
	if rows.Collection != nil {
		c = rows.Collection.ConnectorConfig
	}
	var out strings.Builder
	bound := false
	for _, tier := range []map[string]string{c, s, p} {
		for _, k := range []string{coreprofile.PropertyChannel, coreprofile.PropertyPersona} {
			bound = bound || tier[k] != ""
			fmt.Fprintf(&out, "%q", tier[k])
		}
	}
	if !bound {
		return ""
	}
	return out.String()
}

// readGateVoices reads the voices in force on a stream for the given
// languages: the stream's own, and that of each collection that binds one.
// words are the workspace's word rules in a language, which a voice is scored
// with. A row or a profile that cannot be read is an error, so a caller judges
// nothing rather than judging with a voice of a wider scope, or with none.
func (s *Server) readGateVoices(ctx context.Context, proj *store.Project, stream, wsID string, locales []model.LocaleID, words func(model.LocaleID) []coreprofile.TermRule) (*gateVoices, error) {
	rows := voicescope.Rows{Project: proj}
	st, err := s.ContentStore.GetStream(ctx, proj.ID, runStream(stream))
	switch {
	case err == nil:
		rows.Stream = st
	case !errors.Is(err, sql.ErrNoRows):
		// A stream with no row of its own binds nothing.
		return nil, fmt.Errorf("%w: %w", errStreamUnread, err)
	}
	if s.AuthStore != nil {
		wd := &mcpWorkspaceDefaultAdapter{auth: s.AuthStore}
		if rows.WorkspaceProfileID, err = wd.WorkspaceVoiceProfileID(ctx, wsID); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("read the workspace: %w", err)
		}
	}
	collections, err := s.ContentStore.ListCollections(ctx, proj.ID, runStream(stream))
	if err != nil {
		return nil, fmt.Errorf("read the collections: %w", err)
	}

	out := &gateVoices{
		at:     map[voicePlace]gateVoice{},
		bound:  map[string]bool{},
		byItem: map[string]string{},
		scope:  map[string]string{"": voiceScopeOf(rows)},
	}
	bs := &voicesReadOnce{Store: voicescope.InWorkspace(s.VoiceStore, wsID), got: map[string]readVoice{}}
	resolve := func(collection, name string, rows voicescope.Rows) error {
		for i, loc := range locales {
			loc = locale.Normalize(loc)
			p, err := voicescope.ResolveRows(ctx, bs, rows, voicescope.Scope{WorkspaceID: wsID, Locale: loc})
			at := gateVoice{profile: p}
			if err != nil {
				why := voicescope.LeftOut(err, name)
				if why == "" {
					return fmt.Errorf("read the voice: %w", err)
				}
				if i == 0 {
					slog.WarnContext(ctx, "ship gate: the voice bound here cannot be used, so its content is not checked against it",
						"project", proj.ID, "stream", stream, "collection", collection, "error", err)
				}
				at = gateVoice{unusable: true, why: why}
			} else if p != nil {
				at.scorer = jobs.NewVoiceScorer(p, words(loc))
			}
			out.at[voicePlace{collection, loc}] = at
		}
		return nil
	}
	if err := resolve("", "", rows); err != nil {
		return nil, err
	}
	for _, col := range collections {
		if col == nil || !bindsVoice(col.ConnectorConfig) {
			continue
		}
		rows.Collection = col
		if err := resolve(col.ID, col.Name, rows); err != nil {
			return nil, err
		}
		out.bound[col.ID] = true
		out.scope[col.ID] = voiceScopeOf(rows)
	}
	if len(out.bound) == 0 {
		return out, nil
	}
	if vs, ok := store.ShipVerdicts(s.ContentStore); ok {
		if out.byItem, err = vs.ItemCollections(ctx, proj.ID, runStream(stream), slices.Collect(maps.Keys(out.bound))); err != nil {
			return nil, fmt.Errorf("read the items: %w", err)
		}
		return out, nil
	}
	items, err := s.ContentStore.ListItems(ctx, proj.ID, runStream(stream))
	if err != nil {
		return nil, fmt.Errorf("read the items: %w", err)
	}
	for _, it := range items {
		if it != nil && out.bound[it.CollectionID] {
			out.byItem[it.Name] = it.CollectionID
		}
	}
	return out, nil
}

// voicesReadOnce reads each voice profile once, however many collections and
// languages it governs.
type voicesReadOnce struct {
	coreprofile.Store
	got map[string]readVoice
}

type readVoice struct {
	profile *coreprofile.VoiceProfile
	err     error
}

func (v *voicesReadOnce) GetProfile(ctx context.Context, id string) (*coreprofile.VoiceProfile, error) {
	if r, ok := v.got[id]; ok {
		return r.profile, r.err
	}
	p, err := v.Store.GetProfile(ctx, id)
	v.got[id] = readVoice{p, err}
	return p, err
}
