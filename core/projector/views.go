package projector

import (
	"context"
	"errors"

	"github.com/neokapi/neokapi/terms/termtypes"

	"github.com/neokapi/neokapi/core/model"
	coreprofile "github.com/neokapi/neokapi/core/profile"
	"github.com/neokapi/neokapi/core/projectdb"
	"github.com/neokapi/neokapi/core/surface"
	"github.com/neokapi/neokapi/memory"
	"github.com/neokapi/neokapi/terms"
)

// ErrReadOnlyView reports a write through a view that only reads.
var ErrReadOnlyView = errors.New("projector: this view of the store only reads; write through the projector")

// TermsView reads the shared terms store through the projector, even
// without an open checkout. The workspace owns the handle.
func (p *Projector) TermsView() terms.Store {
	if p.st.Terms == nil {
		return nil
	}
	return termsView{p.st.Terms}
}

// MemoryView reads the shared content memory through the projector, even
// without an open checkout. The workspace owns the handle.
func (p *Projector) MemoryView() memory.Store {
	if p.st.Memory == nil {
		return nil
	}
	return memoryView{p.st.Memory}
}

// A view hands a projection to code written against a subsystem interface
// when the caller only reads: a lookup, a check, an export. Every write method
// answers ErrReadOnlyView, so a callee that writes after all is refused rather
// than writing past the log. Each view answers a nil interface for a build
// whose store lacks the subsystem.

// TermsView returns a read-only view of the project's terms. Closing the
// view leaves the project's store open.
func TermsView(db *projectdb.DB) terms.Store {
	if db == nil || db.Terms() == nil {
		return nil
	}
	return termsView{db.Terms()}
}

// MemoryView returns a read-only view of the project's content memory.
// Closing the view leaves the project's store open.
func MemoryView(db *projectdb.DB) memory.Store {
	if db == nil || db.Memory() == nil {
		return nil
	}
	return memoryView{db.Memory()}
}

// VoiceView returns a read-only view of the project's voice profiles.
// Closing the view leaves the project's store open.
func VoiceView(db *projectdb.DB) coreprofile.Store {
	if db == nil || db.Voice() == nil {
		return nil
	}
	return voiceView{db.Voice()}
}

// Embed the store contract and its optional reads. Embedding the concrete
// backend would let callers recover a database handle or a writer by type
// assertion. Each view borrows the handle for the lifetime of the project.
type termsBackend interface {
	terms.Store
	Fingerprint(context.Context) (string, error)
	LocaleStats(context.Context) ([]terms.LocaleStat, error)
	ActivityStats(context.Context) ([]terms.ActivityStat, error)
}

type termsView struct{ termsBackend }

func (termsView) Close() error { return nil }

func (termsView) AddConcept(context.Context, termtypes.Concept) error { return ErrReadOnlyView }
func (termsView) AddConceptWithStream(context.Context, termtypes.Concept, string) error {
	return ErrReadOnlyView
}
func (termsView) DeleteConcept(context.Context, string) error { return ErrReadOnlyView }
func (termsView) AddRelation(context.Context, termtypes.ConceptRelation) error {
	return ErrReadOnlyView
}
func (termsView) DeleteRelation(context.Context, string) error { return ErrReadOnlyView }
func (termsView) AddRelationWithStream(context.Context, termtypes.ConceptRelation, string) error {
	return ErrReadOnlyView
}

type memoryBackend interface {
	memory.Store
	memory.VersionReader
	FullScoreEntries(context.Context, []model.Run, model.LocaleID) ([]memory.Entry, error)
}

type memoryView struct{ memoryBackend }

func (memoryView) Close() error { return nil }

func (memoryView) Add(context.Context, memory.Entry) error                   { return ErrReadOnlyView }
func (memoryView) AddWithStream(context.Context, memory.Entry, string) error { return ErrReadOnlyView }
func (memoryView) BulkAddWithStream(context.Context, []memory.Entry, string) error {
	return ErrReadOnlyView
}
func (memoryView) Delete(context.Context, string) error { return ErrReadOnlyView }
func (memoryView) CreateImportSession(context.Context, memory.ImportSession) error {
	return ErrReadOnlyView
}
func (memoryView) UpdateImportSessionCount(context.Context, string, int) error {
	return ErrReadOnlyView
}
func (memoryView) DeleteImportSession(context.Context, string) error { return ErrReadOnlyView }

type voiceBackend interface {
	coreprofile.Store
	coreprofile.BlockScoreReader
	GetSurface(context.Context, string) (*surface.Profile, error)
	ListSurfaces(context.Context) (map[string]*surface.Profile, error)
	Allowance(context.Context) (map[string]float64, error)
}

type voiceView struct{ voiceBackend }

func (voiceView) Close() error { return nil }

func (voiceView) CreateProfile(context.Context, *coreprofile.VoiceProfile) error {
	return ErrReadOnlyView
}
func (voiceView) UpdateProfile(context.Context, *coreprofile.VoiceProfile) error {
	return ErrReadOnlyView
}
func (voiceView) DeleteProfile(context.Context, string) error { return ErrReadOnlyView }
func (voiceView) CreateProfileTag(context.Context, *coreprofile.ProfileTag) error {
	return ErrReadOnlyView
}
func (voiceView) DeleteProfileTag(context.Context, string, string) error {
	return ErrReadOnlyView
}
func (voiceView) StoreScore(context.Context, *coreprofile.StoredScore) error {
	return ErrReadOnlyView
}
func (voiceView) StoreCorrection(context.Context, *coreprofile.Correction) error {
	return ErrReadOnlyView
}
func (voiceView) RecordRuleDecision(context.Context, *coreprofile.RuleDecision) error {
	return ErrReadOnlyView
}
