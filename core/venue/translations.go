package venue

import (
	"fmt"

	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
)

// Translations the project's files hold and the venue lacks.
//
// Most formats keep each language in a file of its own, and a push reads the
// source files. The translations in the other files are read and sent apart
// from the texts, for the texts the venue says it has no translation of
// (TreeItem.Lacks). The venue takes one only where it still has none, so it
// never replaces wording somebody wrote or approved there.

// TranslationsChunk is the content type of a push's chunk of FileTranslations.
const TranslationsChunk = "translations"

// FileTranslation is one translation a file of the project holds of a text of
// Item.
type FileTranslation struct {
	Item string
	// Unit is the durable key of the text (convergence.BlockKey).
	Unit string
	// Key is the language of the translation, as the project names it.
	Key model.EditionKey
	// Edition is the wording. Its derivation names the source text the file
	// holds beside it.
	Edition model.Edition
}

// TranslationToProto encodes t for the wire.
func TranslationToProto(t FileTranslation) (*pb.SyncTranslation, error) {
	variant, err := t.Key.MarshalText()
	if err != nil {
		return nil, fmt.Errorf("encode the language of a translation in %s: %w", t.Item, err)
	}
	return &pb.SyncTranslation{ItemName: t.Item, Unit: t.Unit, Variant: string(variant), Content: editionToSegments(t.Edition)}, nil
}

// ProtoToTranslation decodes a translation. It refuses one that names no text
// or no language, since it would land nowhere or beside the source.
func ProtoToTranslation(p *pb.SyncTranslation) (FileTranslation, error) {
	t := FileTranslation{Item: p.GetItemName(), Unit: p.GetUnit()}
	if err := t.Key.UnmarshalText([]byte(p.GetVariant())); err != nil {
		return t, fmt.Errorf("decode the language of a translation in %s: %w", t.Item, err)
	}
	if t.Item == "" || t.Unit == "" || t.Key.Locale == "" {
		return t, fmt.Errorf("a translation in %q names no text or no language", t.Item)
	}
	t.Edition = segmentsToEdition(p.GetContent())
	return t, nil
}

// PushTranslations is what a venue did with the translations a push sent from
// the project's files. It holds counts and languages, never words.
type PushTranslations struct {
	// Taken counts the translations the venue stored, by language.
	Taken map[string]int `json:"taken,omitempty"`
	// Refused counts, by language, those the pusher may not write. The texts
	// they translate were stored.
	Refused map[string]int `json:"refused,omitempty"`
}

// CountTranslations adds up a count by language.
func CountTranslations(byLanguage map[string]int) int {
	n := 0
	for _, c := range byLanguage {
		n += c
	}
	return n
}

// Empty reports whether the push brought none that the venue took or refused.
func (p *PushTranslations) Empty() bool {
	return p == nil || len(p.Taken) == 0 && len(p.Refused) == 0
}
