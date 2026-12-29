package venue

import (
	"fmt"
	"strings"

	"github.com/neokapi/neokapi/core/model"
	pb "github.com/neokapi/neokapi/core/proto/sync/v1"
)

// Translations that a push sends from the project's files.
//
// Most formats keep each language in a file of its own, and a push reads the
// source files. The translations in the other files are read and sent apart
// from the texts, for the texts the venue has no translation of (TreeItem.Lacks).
// The venue takes one only where it still has none.
//
// A person can also correct a translation in its file. A push sends such a
// correction (FileTranslation.Corrects) when the venue never had the wording for
// that text. The venue puts it in the place of the translation it has, unless
// somebody changed or approved that one there and the correction was not made
// from it.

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
	// Edition is the wording. Its derivation names the source text it was
	// written beside, which is EarlierSource where only the hash of that text
	// is on record.
	Edition model.Edition
	// Corrects is set for wording that somebody wrote in place of a translation
	// the venue has.
	Corrects bool
	// Replaces are the revisions of the translations it took the place of in the
	// file, as far as the checkout has them on record. When the venue has one of
	// them, the person who wrote the correction had seen its translation.
	Replaces []string
}

// earlierSource starts a basis that names a source by the hash of its text.
const earlierSource = "text:"

// EarlierSource is the basis of a translation that was written beside another
// source than its text has now, where only the hash of that source is on record.
// It is the revision of no source, so the translation counts as made from one that
// has changed.
func EarlierSource(contentHash string) string {
	if contentHash == "" {
		return ""
	}
	return earlierSource + contentHash
}

// IsEarlierSource reports whether basis is an EarlierSource.
func IsEarlierSource(basis string) bool { return strings.HasPrefix(basis, earlierSource) }

// TranslationToProto encodes t for the wire.
func TranslationToProto(t FileTranslation) (*pb.SyncTranslation, error) {
	variant, err := t.Key.MarshalText()
	if err != nil {
		return nil, fmt.Errorf("encode the language of a translation in %s: %w", t.Item, err)
	}
	return &pb.SyncTranslation{
		ItemName: t.Item, Unit: t.Unit, Variant: string(variant), Content: editionToSegments(t.Edition),
		Corrects: t.Corrects, Replaces: t.Replaces,
	}, nil
}

// ProtoToTranslation decodes a translation. It refuses one that names no text
// or no language, since it would land nowhere or beside the source.
func ProtoToTranslation(p *pb.SyncTranslation) (FileTranslation, error) {
	t := FileTranslation{Item: p.GetItemName(), Unit: p.GetUnit(), Corrects: p.GetCorrects(), Replaces: p.GetReplaces()}
	if err := t.Key.UnmarshalText([]byte(p.GetVariant())); err != nil {
		return t, fmt.Errorf("decode the language of a translation in %s: %w", t.Item, err)
	}
	if t.Item == "" || t.Unit == "" || t.Key.Locale == "" {
		return t, fmt.Errorf("a translation in %q has no text or no language", t.Item)
	}
	t.Edition = segmentsToEdition(p.GetContent())
	return t, nil
}

// PushTranslations is what a venue did with the translations a push sent from
// the project's files. It holds counts and languages, never words.
type PushTranslations struct {
	// Taken counts the translations the venue stored for texts it had none
	// for, by language.
	Taken map[string]int `json:"taken,omitempty"`
	// Corrected counts the corrections it stored in place of the translation
	// it had, by language.
	Corrected map[string]int `json:"corrected,omitempty"`
	// Kept counts the corrections it did not store, by language, because
	// somebody had changed or approved the translation there.
	Kept map[string]int `json:"kept,omitempty"`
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

// Empty reports whether the push brought none that the venue has an answer about.
func (p *PushTranslations) Empty() bool {
	return p == nil || len(p.Taken) == 0 && len(p.Refused) == 0 && len(p.Corrected) == 0 && len(p.Kept) == 0
}
